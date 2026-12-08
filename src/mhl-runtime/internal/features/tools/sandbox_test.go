package tools

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSandboxContainerRun(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name       string
		sandbox    Sandbox
		ids        [2]int
		env        Env
		wantFlags  []string // in order, somewhere in argv before the image
		notFlags   []string
		wantClient map[string]string
	}{
		{
			name:      "defaults: no network, caller's ids, HOME=/tmp, rw mount",
			sandbox:   Sandbox{Runtime: "/usr/bin/docker", Image: "alpine:3"},
			ids:       [2]int{501, 20},
			wantFlags: []string{"run", "--rm", "-i", "--init", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--network", "none", "--user", "501:20", "-v", dir + ":/work", "-w", "/work", "-e", "HOME=/tmp"},
		},
		{
			name:      "network and read_only",
			sandbox:   Sandbox{Runtime: "docker", Image: "alpine:3", Network: true, ReadOnly: true},
			ids:       [2]int{1000, 1000},
			wantFlags: []string{"-v", dir + ":/work:ro"},
			notFlags:  []string{"--network"},
		},
		{
			name:      "podman maps the caller in with keep-id",
			sandbox:   Sandbox{Runtime: "/opt/bin/podman", Image: "alpine:3"},
			ids:       [2]int{1000, 1000},
			wantFlags: []string{"--userns=keep-id"},
			notFlags:  []string{"--user"},
		},
		{
			name:     "no uid (Windows): the image's user",
			sandbox:  Sandbox{Runtime: "docker", Image: "alpine:3"},
			ids:      [2]int{-1, -1},
			notFlags: []string{"--user", "--userns=keep-id"},
		},
		{
			name:    "env: a value by name only, the client's own variables inline",
			sandbox: Sandbox{Runtime: "docker", Image: "alpine:3"},
			ids:     [2]int{1, 1},
			env: Env{Clear: true, Remove: []string{"X"}, Set: map[string]string{
				"TOKEN": "s3cr3t", "PATH": "/opt/bin", "DOCKER_HOST": "tcp://x", "HOME": "/home/me",
			}},
			wantFlags:  []string{"-e", "DOCKER_HOST=tcp://x", "-e", "HOME=/home/me", "-e", "PATH=/opt/bin", "-e", "TOKEN"},
			notFlags:   []string{"HOME=/tmp"},
			wantClient: map[string]string{"TOKEN": "s3cr3t"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			old := sandboxIDs
			sandboxIDs = func() (int, int) { return tt.ids[0], tt.ids[1] }
			defer func() { sandboxIDs = old }()

			name, argv, client, container, err := tt.sandbox.containerRun(dir, tt.env, "sh", []string{"-c", "echo hi"})
			if err != nil {
				t.Fatal(err)
			}
			if name != tt.sandbox.Runtime {
				t.Errorf("runs %q, want the runtime %q", name, tt.sandbox.Runtime)
			}
			if !strings.HasPrefix(container, "mhl-") || len(container) != len("mhl-")+12 {
				t.Errorf("container name %q", container)
			}
			img := indexOf(argv, "alpine:3")
			if img < 0 || !reflect.DeepEqual(argv[img+1:], []string{"sh", "-c", "echo hi"}) {
				t.Fatalf("argv does not end with the image and the command: %q", argv)
			}
			flags := argv[:img]
			if !containsInOrder(flags, tt.wantFlags) {
				t.Errorf("flags %q lack %q in order", flags, tt.wantFlags)
			}
			for _, f := range tt.notFlags {
				if indexOf(flags, f) >= 0 {
					t.Errorf("flags %q carry %q", flags, f)
				}
			}
			if !containsInOrder(flags, []string{"--name", container, "--label", "mhl.sandbox=1"}) {
				t.Errorf("flags %q lack the container's name and label", flags)
			}
			if strings.Contains(strings.Join(argv, " "), "s3cr3t") {
				t.Errorf("a value set by env is on the command line: %q", argv)
			}
			if !reflect.DeepEqual(client.Set, tt.wantClient) || client.Clear || len(client.Remove) > 0 {
				t.Errorf("client env = %+v, want only Set %v (the host's own environment otherwise)", client, tt.wantClient)
			}
		})
	}
}

func TestSandboxContainerRunMountsCredentials(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	s := &Sandbox{Runtime: "docker", Image: "alpine:3", Credentials: []string{".codex", ".config/gh"}}

	_, argv, _, _, err := s.containerRun(dir, Env{}, "true", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-v", filepath.Join(home, ".codex") + ":/tmp/.codex", "-v", filepath.Join(home, ".config", "gh") + ":/tmp/.config/gh", "-e", "HOME=/tmp"}
	if !containsInOrder(argv, want) {
		t.Errorf("argv %q lacks %q", argv, want)
	}

	// The container's home follows a HOME env sets.
	_, argv, _, _, err = s.containerRun(dir, Env{Set: map[string]string{"HOME": "/home/agent/"}}, "true", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !containsInOrder(argv, []string{"-v", filepath.Join(home, ".codex") + ":/home/agent/.codex"}) {
		t.Errorf("argv %q does not mount under env's HOME", argv)
	}
}

func TestSandboxCredential(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{"~/.codex": ".codex", "~/.codex/": ".codex", "~/.claude.json": ".claude.json"} {
		if got, err := SandboxCredential(p); err != nil || got != want {
			t.Errorf("SandboxCredential(%q) = %q, %v; want %q", p, got, err, want)
		}
	}
	if _, err := SandboxCredential("~/.missing"); err == nil || !strings.Contains(err.Error(), `credentials "~/.missing": not found in your home`) {
		t.Errorf("a missing path: err = %v", err)
	}
}

func TestSandboxContainerRunMountsTheWorkingDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	wd, _ := filepath.Abs(".")
	_, argv, _, _, err := (&Sandbox{Runtime: "docker", Image: "alpine:3"}).containerRun("", Env{}, "true", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !containsInOrder(argv, []string{"-v", wd + ":/work"}) {
		t.Errorf("no Dir mounts mhl's working directory: %q", argv)
	}
}

func TestFindSandboxRuntime(t *testing.T) {
	t.Setenv(SandboxRuntimeEnv, "mhl-no-such-runtime")
	if _, err := FindSandboxRuntime(); err == nil || !strings.Contains(err.Error(), `MHL_SANDBOX_RUNTIME="mhl-no-such-runtime"`) {
		t.Errorf("an unknown MHL_SANDBOX_RUNTIME: err = %v", err)
	}
	t.Setenv(SandboxRuntimeEnv, "")
	t.Setenv("PATH", t.TempDir())
	if _, err := FindSandboxRuntime(); err != ErrNoSandboxRuntime {
		t.Errorf("no docker or podman on PATH: err = %v, want ErrNoSandboxRuntime", err)
	}
}

func indexOf(xs []string, x string) int {
	for i, v := range xs {
		if v == x {
			return i
		}
	}
	return -1
}

// containsInOrder reports whether want appears in xs as a contiguous run
// of pairs or singles, each in order: every element of want is found after
// the previous one.
func containsInOrder(xs, want []string) bool {
	i := 0
	for _, w := range want {
		found := false
		for ; i < len(xs); i++ {
			if xs[i] == w {
				found = true
				i++
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

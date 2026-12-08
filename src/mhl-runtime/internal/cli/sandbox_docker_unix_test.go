//go:build !windows

package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// TestSandboxDocker checks each limit of a sandbox against a real container
// runtime. CI runs no Docker, so it runs only with MHL_TEST_DOCKER=1
// (`make sandbox-test`); MHL_SANDBOX_RUNTIME picks podman instead.
func TestSandboxDocker(t *testing.T) {
	if os.Getenv("MHL_TEST_DOCKER") != "1" {
		t.Skip("set MHL_TEST_DOCKER=1 to run against a real container runtime")
	}
	runtime := os.Getenv("MHL_SANDBOX_RUNTIME")
	if runtime == "" {
		runtime = "docker"
	}
	if out, err := exec.Command(runtime, "pull", "-q", "alpine:3").CombinedOutput(); err != nil {
		t.Fatalf("%s pull alpine:3: %v\n%s", runtime, err, out)
	}
	leftovers := func() string {
		out, _ := exec.Command(runtime, "ps", "-aq", "--filter", "label=mhl.sandbox").Output()
		return strings.TrimSpace(string(out))
	}
	if left := leftovers(); left != "" {
		t.Fatalf("sandbox containers already exist, remove them first: %s", left)
	}

	// A CLI's login under the home, which the container reads and rewrites.
	// The runtime's client keeps its own config (its context) from the real home.
	if os.Getenv("DOCKER_CONFIG") == "" {
		if real, err := os.UserHomeDir(); err == nil {
			t.Setenv("DOCKER_CONFIG", filepath.Join(real, ".docker"))
		}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".fakecli"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".fakecli", "auth.json"), []byte("token-v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, dir, err := runGuardSource(t, `
agent Boxed {
    command: "sh"
    args: ["-c", "echo uid=$(id -u) home=$HOME pwd=$(pwd) token=$TOKEN; echo hi > out.txt; wget -q -T 2 -O- http://example.com >/dev/null 2>&1 && echo net=yes || echo net=no"]
    cwd: "$DIR"
    env: { TOKEN: "s3cr3t" }
    sandbox: { image: "alpine:3" }
}
agent Slow {
    command: "sh"
    args: ["-c", "trap 'echo got-term; exit 3' TERM; sleep 60 & wait"]
    timeout: 2s
    kill_grace: 2s
    sandbox: { image: "alpine:3" }
}
agent Login {
    command: "sh"
    args: ["-c", "echo login=$(cat $HOME/.fakecli/auth.json); echo token-v2 > $HOME/.fakecli/auth.json"]
    sandbox: { image: "alpine:3", credentials: ["~/.fakecli"] }
}
tool Box {
    readonly(): string -> cmd.exec(["sh", "-c", "touch x 2>/dev/null && echo rw || echo ro"], cwd: "$DIR", sandbox: { image: "alpine:3", read_only: true }).stdout
    slow(): bool -> cmd.exec(["sleep", "60"], timeout: 2s, on_timeout: "result", sandbox: { image: "alpine:3" }).timed_out
}
workflow W {
    step S {
        log.info("boxed: " + Boxed.run(prompt: "x"))
        log.info(Login.run(prompt: "x"))
        log.info("readonly: " + Box.readonly())
        log.info("slow cmd timed out: ${Box.slow()}")
        try { Slow.run(prompt: "x") } catch (e) { log.info("slow agent: ${e}") }
    }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	uid := strconv.Itoa(os.Getuid())
	for _, want := range []string{
		"uid=" + uid + " home=/tmp pwd=/work token=s3cr3t", "net=no",
		"readonly: ro", "slow cmd timed out: true", "got-term", "login=token-v1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	info, err := os.Stat(filepath.Join(dir, "out.txt"))
	if err != nil {
		t.Fatalf("the agent's file is not in its cwd: %v", err)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && strconv.Itoa(int(st.Uid)) != uid {
		t.Errorf("out.txt belongs to uid %d, want the caller's %s", st.Uid, uid)
	}
	if b, err := os.ReadFile(filepath.Join(home, ".fakecli", "auth.json")); err != nil || string(b) != "token-v2\n" {
		t.Errorf("the refreshed login did not reach the host: %q, %v", b, err)
	}
	if left := leftovers(); left != "" {
		t.Errorf("containers left behind: %s", left)
	}
}

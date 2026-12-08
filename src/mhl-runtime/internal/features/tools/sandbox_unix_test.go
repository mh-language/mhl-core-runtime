//go:build !windows && !js

package tools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeRuntime writes a container runtime stand-in that logs each invocation
// as one line to the returned file; `run` prints "ran" (or sleeps, with
// FAKE_SLEEP set) and `rm` just exits.
func fakeRuntime(t *testing.T) (runtime, calls string) {
	t.Helper()
	dir := t.TempDir()
	calls = filepath.Join(dir, "calls")
	runtime = filepath.Join(dir, "docker")
	script := "#!/bin/sh\necho \"$*\" >> '" + calls + "'\n" +
		"if [ \"$1\" = run ]; then\n" +
		"  if [ -n \"$FAKE_SLEEP\" ]; then exec sleep 30; fi\n" +
		"  echo \"ran TOKEN=$TOKEN\"\n" +
		"fi\n"
	if err := os.WriteFile(runtime, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	// The first exec of a new file can be slow (macOS scans it), long
	// enough for a short deadline to kill the client before it logs.
	if err := exec.Command(runtime, "version").Run(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(calls); err != nil {
		t.Fatal(err)
	}
	return runtime, calls
}

func readCalls(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// containerOf returns the --name a logged `run` invocation gave.
func containerOf(t *testing.T, run string) string {
	t.Helper()
	fields := strings.Fields(run)
	if i := indexOf(fields, "--name"); i >= 0 && i+1 < len(fields) {
		return fields[i+1]
	}
	t.Fatalf("no --name in %q", run)
	return ""
}

func TestSandboxExecRunsThroughTheRuntime(t *testing.T) {
	runtime, calls := fakeRuntime(t)
	cmd := Cmd{Dir: t.TempDir(), Sandbox: &Sandbox{Runtime: runtime, Image: "alpine:3"},
		Env: Env{Set: map[string]string{"TOKEN": "s3cr3t"}}}
	res, err := cmd.Exec(context.Background(), "sh", "-c", "echo hi")
	if err != nil {
		t.Fatal(err)
	}
	// The value reaches the runtime's client by name, through its environment.
	if strings.TrimSpace(res.Stdout) != "ran TOKEN=s3cr3t" {
		t.Errorf("stdout = %q", res.Stdout)
	}
	got := readCalls(t, calls)
	if len(got) != 1 || !strings.HasPrefix(got[0], "run ") || !strings.HasSuffix(got[0], "alpine:3 sh -c echo hi") {
		t.Fatalf("runtime calls = %q, want one run ending with the image and the command", got)
	}
	if strings.Contains(got[0], "s3cr3t") {
		t.Errorf("the value is on the runtime's command line: %q", got[0])
	}
}

func TestSandboxExecRemovesTheContainerWhenStopped(t *testing.T) {
	t.Setenv("FAKE_SLEEP", "1")
	stops := map[string]func(*Cmd) (context.Context, context.CancelFunc){
		"timeout": func(c *Cmd) (context.Context, context.CancelFunc) {
			c.Timeout = 300 * time.Millisecond
			return context.WithCancel(context.Background())
		},
		"cancel": func(c *Cmd) (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 300*time.Millisecond)
		},
	}
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			runtime, calls := fakeRuntime(t)
			cmd := Cmd{Sandbox: &Sandbox{Runtime: runtime, Image: "alpine:3"}}
			ctx, cancel := stop(&cmd)
			defer cancel()
			start := time.Now()
			_, err := cmd.Exec(ctx, "sleep", "60")
			if err == nil {
				t.Fatal("a stopped command returned no error")
			}
			if name == "timeout" && !errors.Is(err, ErrTimeout) {
				t.Errorf("err = %v, want ErrTimeout", err)
			}
			if !strings.Contains(err.Error(), `"sleep"`) {
				t.Errorf("err = %v, want it to name the command, not the runtime", err)
			}
			if time.Since(start) > 10*time.Second {
				t.Errorf("took %s", time.Since(start))
			}
			got := readCalls(t, calls)
			if len(got) != 2 || got[1] != "rm -f "+containerOf(t, got[0]) {
				t.Errorf("runtime calls = %q, want the run then rm -f of its container", got)
			}
		})
	}
}

//go:build !windows

package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry/telemetrytest"
)

// useFakeSandboxRuntime points MHL_SANDBOX_RUNTIME at a stand-in that
// answers a `run` with its own argument list, so a test sees exactly how
// mhl invoked the container runtime without Docker.
func useFakeSandboxRuntime(t *testing.T) {
	t.Helper()
	runtime := filepath.Join(t.TempDir(), "docker")
	script := "#!/bin/sh\nif [ \"$1\" = run ]; then echo \"$* TOKEN=$TOKEN\"; fi\n"
	if err := os.WriteFile(runtime, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command(runtime).Run(); err != nil { // warm up: macOS scans a new file on first exec
		t.Fatal(err)
	}
	t.Setenv("MHL_SANDBOX_RUNTIME", runtime)
}

func TestSandboxAgentRunsInAContainer(t *testing.T) {
	useFakeSandboxRuntime(t)
	rec := telemetrytest.Record(t)
	out, dir, err := runGuardSource(t, `
agent Coder {
    command: "./bin/coder"
    args: ["--flag"]
    cwd: "$DIR"
    env: { TOKEN: "s3cr3t" }
    sandbox: { image: "node:22" }
}
workflow W {
    step S { log.info("got: " + Coder.run(prompt: "hello")) }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	line := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "got: ") {
			line = l
		}
	}
	for _, want := range []string{
		"run --rm -i --init", "--network none", "-v " + dir + ":/work -w /work", "-e TOKEN ", "-e HOME=/tmp ",
		// The trace context reaches the process in the container too.
		"-e TRACEPARENT ",
		// A relative command is found under the mounted cwd, not made absolute.
		"node:22 ./bin/coder --flag hello",
		// The value reaches the client through its environment, not argv.
		"TOKEN=s3cr3t",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("runtime invocation lacks %q:\n%s", want, line)
		}
	}
	if strings.Count(line, "s3cr3t") != 1 {
		t.Errorf("the value appears on the command line:\n%s", line)
	}
	images := 0
	for _, s := range rec.Spans() {
		if s.Name == "mhl.agent.attempt" && s.Attributes["mhl.sandbox.image"] == "node:22" {
			images++
		}
	}
	if images != 1 {
		t.Errorf("attempt spans carrying mhl.sandbox.image = %d, want 1", images)
	}
}

func TestSandboxCmdExec(t *testing.T) {
	useFakeSandboxRuntime(t)
	rec := telemetrytest.Record(t)
	out, _, err := runGuardSource(t, `
tool Box {
    one(): string -> cmd.exec(["ls", "-la"], sandbox: { image: "alpine:3", network: true, read_only: true }).stdout
    all(): any -> cmd.exec_all(["true", ["echo", "a b"]], sandbox: { image: "alpine:3" })
}
workflow W {
    step S {
        log.info("one: " + Box.one())
        for (var r in Box.all()) { log.info("all: " + r.stdout) }
    }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	for _, want := range []string{":/work:ro -w /work", "alpine:3 ls -la", "alpine:3 true", "alpine:3 echo a b"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if one := out[strings.Index(out, "one: "):]; strings.Contains(strings.SplitN(one, "\n", 2)[0], "--network") {
		t.Errorf("network: true still passed --network none:\n%s", out)
	}
	ops := map[string]int{}
	for _, s := range rec.Spans() {
		if s.Attributes["mhl.sandbox.image"] == "alpine:3" {
			ops[s.Name]++
		}
	}
	if ops["mhl.op cmd.exec"] != 1 || ops["mhl.op cmd.exec_all"] != 1 {
		t.Errorf("op spans carrying mhl.sandbox.image = %v, want one cmd.exec and one cmd.exec_all", ops)
	}
}

func TestSandboxCredentials(t *testing.T) {
	useFakeSandboxRuntime(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, _, err := runGuardSource(t, `
agent Codex {
    command: "codex"
    sandbox: { image: "agents:1", network: true, credentials: ["~/.codex"] }
}
workflow W { step S { log.info("got: " + Codex.run(prompt: "hi")) } }
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if want := "-v " + filepath.Join(home, ".codex") + ":/tmp/.codex "; !strings.Contains(out, want) {
		t.Errorf("runtime invocation lacks %q:\n%s", want, out)
	}

	// A login that is not there fails the call, before anything runs.
	out, _, err = runGuardSource(t, `
agent Codex {
    command: "codex"
    sandbox: { image: "agents:1", credentials: ["~/.claude"] }
}
workflow W { step S { log.info("got: " + Codex.run(prompt: "hi")) } }
`)
	if want := `agent "Codex": sandbox: credentials "~/.claude": not found in your home`; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q\n%s", err, want, out)
	}
}

func TestSandboxRefusals(t *testing.T) {
	tests := []struct {
		name, runtime, src, want string
	}{
		{
			name:    "no container runtime: fails before anything runs, never on the host",
			runtime: "mhl-no-such-runtime",
			src: `
agent A {
    command: "sh"
    args: ["-c", "echo ran-on-host"]
    retry: { max_attempts: 3 }
    sandbox: { image: "alpine:3" }
}
workflow W { step S { log.info(A.run(prompt: "x")) } }
`,
			want: `agent "A": sandbox: MHL_SANDBOX_RUNTIME="mhl-no-such-runtime"`,
		},
		{
			name: "a computed sandbox is checked at run time",
			src: `
tool Images { pick(): object -> { image: 22 } }
agent A {
    command: "sh"
    sandbox: Images.pick()
}
workflow W { step S { A.run(prompt: "x") } }
`,
			want: `agent "A": sandbox: image must be a string, got number`,
		},
		{
			name: "cmd.exec: a computed sandbox that is not an object",
			src: `
tool Images { pick(): any -> "alpine:3" }
workflow W { step S { cmd.exec("ls", sandbox: Images.pick()) } }
`,
			want: `cmd.exec: sandbox must be an object {image, network?, read_only?, credentials?}, got string`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.runtime != "" {
				t.Setenv("MHL_SANDBOX_RUNTIME", tt.runtime)
			} else {
				useFakeSandboxRuntime(t)
			}
			out, _, err := runGuardSource(t, tt.src)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q\n%s", err, tt.want, out)
			}
			if strings.Contains(out, "ran-on-host") {
				t.Errorf("the command ran on the host:\n%s", out)
			}
		})
	}
}

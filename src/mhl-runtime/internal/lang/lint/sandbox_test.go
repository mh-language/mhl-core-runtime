package lint_test

import (
	"path/filepath"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

func TestSandbox(t *testing.T) {
	cases := []struct{ name, agent, tool, want string }{
		{name: "valid", agent: `sandbox: { image: "node:22", network: true, read_only: false }`},
		{name: "computed", agent: `sandbox: { image: env("IMAGE", "node:22"), network: input_net }`},
		{name: "computed whole", agent: `sandbox: Images.pick()`},
		{name: "null network keeps the default", agent: `sandbox: { image: "node:22", network: null }`},
		{name: "no image", agent: `sandbox: { network: true }`, want: `agent "A": sandbox needs an image`},
		{name: "empty image", agent: `sandbox: { image: " " }`, want: `agent "A": sandbox: image is empty`},
		{name: "image not a string", agent: `sandbox: { image: 22 }`, want: `sandbox: image must be a string, got number`},
		{name: "network not a bool", agent: `sandbox: { image: "x", network: "none" }`, want: `sandbox: network must be a bool, got string`},
		{name: "unknown field", agent: `sandbox: { image: "x", memory: "1g" }`, want: `sandbox: unknown field "memory" — a sandbox reads only image, network, read_only`},
		{name: "unknown computed field", agent: `sandbox: { image: "x", memory: Images.pick() }`, want: `sandbox: unknown field "memory"`},
		{name: "not an object", agent: `sandbox: "node:22"`, want: `agent "A": sandbox must be an object {image, network?, read_only?, credentials?}, got string`},
		{name: "cmd.exec", tool: `cmd.exec("ls", sandbox: { image: "x", read_only: 1 })`, want: `cmd.exec: sandbox: read_only must be a bool, got number`},
		{name: "cmd.exec_all", tool: `cmd.exec_all(["ls"], sandbox: { network: false })`, want: `cmd.exec_all: sandbox needs an image`},
		{name: "cmd.exec valid", tool: `cmd.exec(["ls"], sandbox: { image: "alpine:3" })`},
		{name: "credentials", agent: `sandbox: { image: "x", network: true, credentials: ["~/.codex", "~/.claude.json", "~/.config/gh/"] }`},
		{name: "credentials not an array", agent: `sandbox: { image: "x", credentials: "~/.codex" }`, want: `sandbox: credentials must be an array of paths under your home, e.g. ["~/.codex"], got string`},
		{name: "credentials not under home", agent: `sandbox: { image: "x", credentials: ["/etc/passwd"] }`, want: `sandbox: credentials[0]: "/etc/passwd" must start with ~/ (a path under your home)`},
		{name: "credentials the whole home", agent: `sandbox: { image: "x", credentials: ["~/"] }`, want: `sandbox: credentials[0]: "~/" is your whole home`},
		{name: "credentials escaping the home", agent: `sandbox: { image: "x", credentials: ["~/../root"] }`, want: `must be a plain path under your home, without empty, . or .. segments`},
		{name: "credentials element not a string", agent: `sandbox: { image: "x", credentials: ["~/.codex", 1] }`, want: `sandbox: credentials[1] must be a string, got number`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool := tc.tool
			if tool == "" {
				tool = `"x"`
			}
			main := filepath.Join(t.TempDir(), "main.mh")
			write(t, main, `
agent A {
    input input_net: bool = false
    command: "sh"
    `+tc.agent+`
}
tool Images {
    pick(): object -> { image: "node:22" }
}
tool T {
    go(): any -> `+tool+`
}
workflow W { step S { A.run(prompt: "x") } }
`)
			assertFindings(t, lint.File(main), tc.want)
		})
	}
}

func TestSandboxOnAnOllamaAgent(t *testing.T) {
	main := filepath.Join(t.TempDir(), "main.mh")
	write(t, main, `
agent A {
    engine: "ollama/qwen2.5-coder"
    sandbox: { image: "x" }
}
workflow W { step S { A.run(prompt: "x") } }
`)
	assertFindings(t, lint.File(main), `agent "A": sandbox applies only to a subprocess (cli/*) agent, not to ollama/qwen2.5-coder`)
}

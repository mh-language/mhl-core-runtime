package lint_test

import (
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

// An agent whose engine names a model extension is checked like the runtime
// resolves it: the engine must be a declared extension model, its tools
// declared tool methods (or tools) a model may call, and a property only a
// subprocess reads is refused. tools: on any other agent is an error.
func TestAgentModelEngine(t *testing.T) {
	cases := []struct{ name, agent, want string }{
		{"methods and whole tools", "engine: Claude\n    tools: [Repo.read_file, Search]", ""},
		{"no tools", "engine: Claude", ""},
		{"with retry, timeout and a guard", "engine: Claude\n    timeout: 30s\n    retry: { max_attempts: 2 }\n    guard: { output: [(t) -> true] }", ""},
		{"undeclared engine", "engine: Nope", `engine Nope is not a declared extension: declare extension model Nope from`},
		{"engine of another kind", "engine: Cache", `engine Cache is an extension state, not an extension model`},
		{"subprocess property", "engine: Claude\n    command: \"claude\"", `command does not apply to a model engine (engine: Claude)`},
		{"temperature", "engine: Claude\n    temperature: 0.2", `temperature does not apply to a model engine`},
		{"tools not an array", "engine: Claude\n    tools: Repo", `tools must be an array of tool methods or tools`},
		{"tools entry not a reference", "engine: Claude\n    tools: [\"Repo\"]", `tools[0] must be a tool method (Tool.method) or a tool (Tool)`},
		{"tools spread", "engine: Claude\n    tools: [...xs]", `tools[0]: a spread is not allowed`},
		{"undeclared tool", "engine: Claude\n    tools: [Nope.read]", `tools: Nope is not a declared tool`},
		{"undeclared method", "engine: Claude\n    tools: [Repo.nope]", `tools: tool Repo has no method nope`},
		{"internal method", "engine: Claude\n    tools: [Repo.hidden]", `tools: Repo.hidden is internal to its tool`},
		{"tools without a model engine", "command: \"echo\"\n    tools: [Repo.read_file]", `tools needs a model engine`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			findings := lintSource(t, `
extension model Claude from "mhl.model.anthropic" {
    model: "claude-sonnet-5-5"
}

extension state Cache from "mhl.state.redis" {
    url: "redis://localhost"
}

/// Read a file of the repository.
tool Repo {
    read_file(path: string): string -> fs.read(path)
    internal hidden(): string -> ""
}

tool Search {
    find(q: string): string[] -> []
}

agent Coder {
    `+tc.agent+`
}

pipeline P {
    step S {
        Coder.run(prompt: "x")
    }
}
`)
			// The packages are not installed here: lint warns that each
			// declaration is unserved, which is not what is under test.
			var kept []lint.Finding
			for _, f := range findings {
				if !strings.Contains(f.Message, "no installed extension") && !strings.Contains(f.Message, "mhl extension install") {
					kept = append(kept, f)
				}
			}
			assertFindings(t, kept, tc.want)
		})
	}
}

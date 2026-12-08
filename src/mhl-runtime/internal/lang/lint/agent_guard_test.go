package lint_test

import "testing"

// An agent's guard the runtime would refuse is a finding: its shape, and a
// Tool.method check that names no declared method, an internal one, or one
// that cannot take the text as its only argument. Names a lambda check reads
// are checked like a hook's: strictly in an agent with inputs.
func TestAgentGuard(t *testing.T) {
	cases := []struct{ name, guard, want string }{
		{"lambdas and tool methods", `{ input: [(text) -> !text.contains("x")], output: [Policy.check, Policy.loose] }`, ""},
		{"empty", `{ }`, ""},
		{"not an object", `[Policy.check]`, `guard must be an object`},
		{"unknown list", `{ inputs: [] }`, `guard has no "inputs": its lists are input and output`},
		{"not a list", `{ output: Policy.check }`, `guard.output must be a list of checks`},
		{"lambda with two params", `{ output: [(a, b) -> true] }`, `guard.output[0] takes the text as its one parameter`},
		{"neither lambda nor method", `{ output: ["no"] }`, `guard.output[0] must be a one-parameter lambda`},
		{"method call, not reference", `{ output: [Policy.check("x")] }`, `guard.output[0] must be a one-parameter lambda`},
		{"undeclared tool", `{ output: [Nope.check] }`, `output guard Nope.check: Nope is not a declared tool`},
		{"undeclared method", `{ input: [Policy.nope] }`, `input guard Policy.nope: tool Policy has no method "nope"`},
		{"internal method", `{ output: [Policy.hidden] }`, `output guard Policy.hidden is internal to tool Policy`},
		{"two required params", `{ output: [Policy.pair] }`, `output guard Policy.pair is called with the text as its only argument, but it requires 2 argument(s)`},
		{"no params", `{ output: [Policy.none] }`, `output guard Policy.none is called with the text as its only argument, but it requires 0 argument(s)`},
		{"undefined name in a lambda", `{ output: [(text) -> text != missing] }`, `undefined name "missing"`},
		{"inputs and params in scope", `{ output: [(text) -> text != tone] }`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertFindings(t, lintSource(t, `
tool Policy {
    check(text: string): bool -> true
    loose(text: string, strict: bool = false): bool -> true
    internal hidden(text: string): bool -> true
    pair(a: string, b: string): bool -> true
    none(): bool -> true
}

agent Coder {
    input tone: string = ""
    command: "echo"
    guard: `+tc.guard+`
}

pipeline P {
    step S {
        Coder.run(prompt: "x")
    }
}
`), tc.want)
		})
	}
}

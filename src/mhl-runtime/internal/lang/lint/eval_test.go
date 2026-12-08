package lint_test

import (
	"path/filepath"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

// An eval `mhl eval` would refuse is a finding: its shape, its workflow, its
// cases file and each Tool.method scorer; names a scorer lambda reads must
// be declared, or be its own parameters.
func TestEval(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"valid", `workflow: W
    cases: "cases.jsonl"
    repeat: 3
    concurrency: 2
    score: { exact: (c, run) -> run.output.x == c.expected, short: Rubric.short, loose: Rubric.loose }
    threshold: { exact: 0.9 }`, ""},
		{"inline cases", `workflow: W
    cases: [{ input: {} }]
    score: { ok: (c, run) -> run.ok }`, ""},
		{"unknown property", `workflow: W
    cases: []
    score: { ok: (c, run) -> run.ok }
    retries: 2`, `unknown property "retries" — an eval reads only workflow, cases, repeat, concurrency, score, threshold`},
		{"declared twice", `workflow: W
    workflow: W
    cases: []
    score: { ok: (c, run) -> run.ok }`, `workflow is declared twice`},
		{"no workflow", `cases: []
    score: { ok: (c, run) -> run.ok }`, `has no workflow`},
		{"no cases", `workflow: W
    score: { ok: (c, run) -> run.ok }`, `has no cases`},
		{"no scorers", `workflow: W
    cases: []`, `has no scorers`},
		{"workflow not a name", `workflow: "W"
    cases: []
    score: { ok: (c, run) -> run.ok }`, `workflow must name a declared pipeline or workflow`},
		{"undeclared workflow", `workflow: Nope
    cases: []
    score: { ok: (c, run) -> run.ok }`, `workflow Nope is not a declared pipeline or workflow`},
		{"loop workflow", `workflow: L
    cases: []
    score: { ok: (c, run) -> run.ok }`, `L is a loop workflow, which an eval cannot run yet`},
		{"repeat not positive", `workflow: W
    cases: []
    repeat: 0
    score: { ok: (c, run) -> run.ok }`, `repeat must be a positive integer`},
		{"missing cases file", `workflow: W
    cases: "nope.jsonl"
    score: { ok: (c, run) -> run.ok }`, `cases file nope.jsonl not found`},
		{"one-parameter scorer", `workflow: W
    cases: []
    score: { ok: (run) -> run.ok }`, `scorer ok takes the case and the run: (case, run) -> ..., not 1 parameter(s)`},
		{"scorer neither lambda nor method", `workflow: W
    cases: []
    score: { ok: 1 }`, `scorer ok must be a lambda, (case, run) -> ..., or a tool method, Tool.method`},
		{"undeclared method", `workflow: W
    cases: []
    score: { ok: Rubric.nope }`, `scorer ok: tool Rubric has no method "nope"`},
		{"internal method", `workflow: W
    cases: []
    score: { ok: Rubric.hidden }`, `scorer ok: Rubric.hidden is internal to tool Rubric`},
		{"method of one param", `workflow: W
    cases: []
    score: { ok: Rubric.one }`, `scorer ok: Rubric.one is called with the case and the run, but it requires 1 argument(s)`},
		{"threshold of no scorer", `workflow: W
    cases: []
    score: { ok: (c, run) -> run.ok }
    threshold: { nope: 0.5 }`, `threshold.nope names no scorer of score`},
		{"threshold out of range", `workflow: W
    cases: []
    score: { ok: (c, run) -> run.ok }
    threshold: { ok: 2 }`, `threshold.ok must be a number from 0 to 1`},
		{"undefined name in a scorer", `workflow: W
    cases: []
    score: { ok: (c, run) -> run.ok == missing }`, `undefined name "missing" (not a scorer parameter`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, filepath.Join(dir, "cases.jsonl"), "{\"input\": {}}\n")
			main := filepath.Join(dir, "main.mh")
			write(t, main, `
workflow W { step S { } }
loop workflow L max 2 { step S { } }
tool Rubric {
    short(c: object, run: object): number -> 1
    loose(c: object, run: object, weight: number = 1): number -> 1
    internal hidden(c: object, run: object): number -> 1
    one(c: object): number -> 1
}
eval Quality {
    `+tc.body+`
}
`)
			assertFindings(t, lint.File(main), tc.want)
		})
	}
}

package lint_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

// The habits of other languages that used to show only at run time:
// `continue`, a `break` meant to leave a loop, a tool method called with
// named arguments out of order, and a response refused in `after`.
func TestLanguageTraps(t *testing.T) {
	cases := []struct {
		name, agent, step string
		want              []string // each in one finding, in order; none = clean
		warning           bool
	}{
		{"continue", "", `for (var x in [1, 2]) { if (x == 1) { continue } log(x) }`,
			[]string{"`continue` does not exist in mhl"}, false},
		{"continue, unbraced", "", `for (var x in [1, 2]) { if (x == 1) continue
            log(x) }`, []string{"`continue` does not exist in mhl"}, false},
		{"break in for", "", `for (var x in [1, 2]) { if (x == 2) { break } log(x) }`,
			[]string{"`break` inside a loop does not leave the loop: it ends the whole run"}, true},
		{"break in while, under try", "", `var n = 0
        while (n < 3) { try { break "done" } catch (e) { log(e) } }`,
			[]string{"`break` inside a loop does not leave the loop"}, true},
		{"break in nested loops is reported once", "", `for (var x in [1]) { for (var y in [2]) { break } }`,
			[]string{"`break` inside a loop does not leave the loop"}, true},
		{"break outside a loop", "", `if (true) { break "done" }`, nil, false},
		{"named arguments out of order", "", `log(T.sub(b: 1, a: 10))`,
			[]string{`T.sub: argument 1 is named "b", but tool methods bind by position and parameter 1 is "a" — pass the arguments in the declared order: sub(a, b)`,
				`T.sub: argument 2 is named "a"`}, false},
		{"named arguments in order", "", `log(T.sub(a: 10, b: 1))`, nil, false},
		{"positional arguments", "", `log(T.sub(10, 1))`, nil, false},
		{"fail in after", `on after(result) { if (result.contains("x")) { fail("no") } }`, `log(A.run(prompt: "p"))`,
			[]string{"agent \"A\": `after` refuses the response with fail(...)"}, true},
		{"fs.list", "", `log(fs.list("."))`, []string{"`fs.list(...)` is deprecated — it is `dir.list(...)` under a second name"}, true},
		{"dir.list", "", `log(dir.list("."))`, nil, false},
		{"after that rewrites", `on after(result) { return result.trim() }`, `log(A.run(prompt: "p"))`, nil, false},
		{"fail in before", `on before { if (env("X", "") == "") { fail("no X") } }`, `log(A.run(prompt: "p"))`, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main := filepath.Join(t.TempDir(), "main.mh")
			write(t, main, `
tool T {
    sub(a: number, b: number): number -> a - b
}

agent A {
    command: "echo"
    args: ["${prompt}"]
    `+tc.agent+`
}

workflow W {
    step S {
        `+tc.step+`
    }
}
`)
			findings := lint.File(main)
			if len(findings) != len(tc.want) {
				t.Fatalf("expected %d finding(s), got %+v", len(tc.want), findings)
			}
			for i, want := range tc.want {
				if !strings.Contains(findings[i].Message, want) {
					t.Errorf("finding %d: want it to contain %q, got %q", i, want, findings[i].Message)
				}
				if (findings[i].Severity == lint.SeverityWarning) != tc.warning {
					t.Errorf("finding %d: severity = %q", i, findings[i].Severity)
				}
			}
		})
	}
}

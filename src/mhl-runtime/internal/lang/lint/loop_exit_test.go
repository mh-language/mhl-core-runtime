package lint_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

// A loop needs a way to stop: `max N`, a `break` in a step, or (deprecated)
// a repeat ceiling / stop_when. `complete()` only ends one iteration.
func TestLoopWithoutExitIsWarned(t *testing.T) {
	const noExit = "has no way to stop"
	cases := []struct {
		name, src string
		warn      bool
	}{
		{"no exit", `loop workflow W {
    step S { log("x") }
}`, true},
		{"complete only ends an iteration", `loop workflow W {
    step S { complete() }
}`, true},
		{"max", `loop workflow W max 3 {
    step S { log("x") }
}`, false},
		{"break nested in if", `loop workflow W {
    mem n = 0
    step S {
        self.n = n + 1
        if (n >= 2) { break "done" }
    }
}`, false},
		{"deprecated stop_when still counts", `loop workflow W {
    mem n = 0
    repeat: { stop_when: n >= 2 }
    step S { self.n = n + 1 }
}`, false},
		{"deprecated literal ceiling still counts", `loop workflow W {
    repeat: { max_iterations: 3 }
    step S { log("x") }
}`, false},
		// The runtime cannot read a computed ceiling, so it is no way out.
		{"computed repeat ceiling does not count", `loop workflow W {
    repeat: { max_iterations: json.parse(env("N", "3")) }
    step S { log("x") }
}`, true},
		{"not a loop", `workflow W {
    step S { log("x") }
}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main := filepath.Join(t.TempDir(), "main.mh")
			write(t, main, tc.src+"\n")
			var got []lint.Finding
			for _, f := range lint.File(main) {
				if strings.Contains(f.Message, noExit) {
					got = append(got, f)
				}
			}
			if tc.warn && (len(got) != 1 || got[0].Severity != lint.SeverityWarning) {
				t.Fatalf("want one %q warning, got %+v", noExit, lint.File(main))
			}
			if !tc.warn && len(got) != 0 {
				t.Fatalf("want no %q warning, got %+v", noExit, got)
			}
		})
	}
}

// `repeat: { ... }` is deprecated; the warning names the replacement for
// each field the block sets.
func TestRepeatBlockIsDeprecated(t *testing.T) {
	cases := []struct {
		block string
		want  []string
		not   []string
	}{
		{`repeat: { max_iterations: 3 }`, []string{"`loop workflow X max N`"}, []string{"break"}},
		{`repeat: { stop_when: n >= 2 }`, []string{"`break`"}, []string{"max N"}},
		{`repeat: { stop_when: n >= 2, max_iterations: 3 }`, []string{"max N", "`break`"}, nil},
	}
	for _, tc := range cases {
		main := filepath.Join(t.TempDir(), "main.mh")
		write(t, main, "loop workflow W {\n    mem n = 0\n    "+tc.block+"\n    step S { self.n = n + 1 }\n}\n")
		var dep []lint.Finding
		for _, f := range lint.File(main) {
			if strings.Contains(f.Message, "`repeat: { ... }` is deprecated") {
				dep = append(dep, f)
			}
		}
		if len(dep) != 1 || dep[0].Severity != lint.SeverityWarning {
			t.Fatalf("%s: want one deprecation warning, got %+v", tc.block, lint.File(main))
		}
		for _, w := range tc.want {
			if !strings.Contains(dep[0].Message, w) {
				t.Errorf("%s: message %q lacks %q", tc.block, dep[0].Message, w)
			}
		}
		for _, w := range tc.not {
			if strings.Contains(dep[0].Message, w) {
				t.Errorf("%s: message %q should not mention %q", tc.block, dep[0].Message, w)
			}
		}
	}
}

// A deprecated `repeat:` / `spawn:` limit is read before the run starts, so
// only a positive integer literal is honoured: anything else is an error
// (it used to be dropped silently — a loop with no ceiling).
func TestBlockLimitsMustBePositiveIntegerLiterals(t *testing.T) {
	cases := []struct {
		name, block, want string
	}{
		{"computed ceiling", `repeat: { max_iterations: json.parse(env("N", "3")) }`, "`repeat: { max_iterations }` must be a positive integer literal"},
		{"zero ceiling", `repeat: { max_iterations: 0 }`, "`repeat: { max_iterations }` must be a positive integer literal"},
		{"negative ceiling", `repeat: { max_iterations: -2 }`, "`repeat: { max_iterations }` must be a positive integer literal"},
		{"fractional ceiling", `repeat: { max_iterations: 2.5 }`, "`repeat: { max_iterations }` must be a positive integer literal"},
		{"computed block", `repeat: cfg`, "`repeat: { ... }` must be an object literal"},
		{"computed concurrency", `spawn: { max_concurrency: json.parse(env("N", "2")) }`, "`spawn: { max_concurrency }` must be a positive integer literal"},
		{"computed spawn block", `spawn: cfg`, "`spawn: { ... }` must be an object literal"},
		{"literal ceiling", `repeat: { max_iterations: 3 }`, ""},
		{"literal concurrency", `spawn: { max_concurrency: 2 }`, ""},
		{"stop_when alone", `repeat: { stop_when: true }`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main := filepath.Join(t.TempDir(), "main.mh")
			write(t, main, "loop workflow W {\n    const cfg = {}\n    "+tc.block+"\n    step S { break \"done\" }\n}\n")
			var got []lint.Finding
			for _, f := range lint.File(main) {
				if strings.Contains(f.Message, "must be a positive integer literal") || strings.Contains(f.Message, "must be an object literal") {
					got = append(got, f)
				}
			}
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("want no limit finding, got %+v", got)
				}
				return
			}
			if len(got) != 1 || got[0].Severity == lint.SeverityWarning || got[0].Line != 3 {
				t.Fatalf("want one error on line 3, got %+v", lint.File(main))
			}
			if !strings.Contains(got[0].Message, tc.want) || !strings.Contains(got[0].Message, `workflow "W"`) {
				t.Fatalf("message %q lacks %q", got[0].Message, tc.want)
			}
		})
	}
}

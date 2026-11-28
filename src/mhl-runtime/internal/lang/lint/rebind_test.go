package lint_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

// TestRebindings: a pipeline-level input/const/var/mem name declared a
// second time is an error at the second declaration, naming the first.
func TestRebindings(t *testing.T) {
	cases := []struct {
		name    string
		members string
		want    string // the only finding's message; "" = no finding
		line    int
	}{
		{"var twice", "var v = 1\n    var v = 2", `workflow "W": var "v" is declared twice (first at main.mh:3)`, 4},
		{"var and input", "input n: number = 1\n    var n = 5", `workflow "W": var "n" has the name of input "n" (main.mh:3)`, 4},
		{"var and const", "const k = 1\n    var k = 2", `workflow "W": var "k" has the name of const "k" (main.mh:3)`, 4},
		{"mem and var", "var m = 1\n    mem m = 2", `workflow "W": mem "m" has the name of var "m" (main.mh:3)`, 4},
		{"distinct names", "var a = 1\n    var b = 2", "", 0},
		{"a step var may shadow", "var a = 1", "", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			main := filepath.Join(t.TempDir(), "main.mh")
			write(t, main, `
workflow W {
    `+c.members+`
    step S {
        var a = 2
        log(a)
    }
}
`)
			findings := lint.File(main)
			if c.want == "" {
				if len(findings) != 0 {
					t.Fatalf("expected no findings, got %+v", findings)
				}
				return
			}
			if len(findings) != 1 || !strings.Contains(findings[0].Message, c.want) || findings[0].Line != c.line {
				t.Fatalf("expected one finding on line %d containing %q, got %+v", c.line, c.want, findings)
			}
		})
	}
}

// TestRebindingsAcrossFragments: two fragments of one partial workflow
// declaring the same var — the case that used to resolve silently by import
// order — is reported in the later fragment's file, naming the first.
func TestRebindingsAcrossFragments(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "main.mh")
	write(t, main, `
import "stages/gen.mh"

partial workflow W {
    var status = "running"
    entry step Load {
        goto Generate
    }
}
`)
	gen := filepath.Join(dir, "stages", "gen.mh")
	write(t, gen, `
partial workflow W stage Generation {
    var gen = {pool: []}
    var status = "dup"
    step Generate {
        complete()
    }
}
`)
	findings := lint.File(main)
	if len(findings) != 1 {
		t.Fatalf("expected one finding, got %+v", findings)
	}
	f := findings[0]
	if f.File != gen || f.Line != 4 || !strings.Contains(f.Message, `var "status" is declared twice (first at main.mh:5)`) {
		t.Fatalf("unexpected finding: %+v", f)
	}
}

// TestRebindingsLeaveTwoInputsToTheStageCheck: an input declared twice is
// reported once, by the older stage-input check.
func TestRebindingsLeaveTwoInputsToTheStageCheck(t *testing.T) {
	main := filepath.Join(t.TempDir(), "main.mh")
	write(t, main, `
workflow W {
    input n: number = 1
    input n: number = 2
    step S {
        log(n)
    }
}
`)
	findings := lint.File(main)
	if len(findings) != 1 || !strings.Contains(findings[0].Message, `declares input "n" more than once`) {
		t.Fatalf("expected only the stage-input finding, got %+v", findings)
	}
}

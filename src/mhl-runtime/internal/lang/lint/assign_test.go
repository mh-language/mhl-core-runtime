package lint_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

// TestAssignTargets pins which assignment targets lint accepts — a variable,
// `self.name` or `base.name`, each with any `.field`/`[i]` chain, as the
// interpreter does (ast.AssignTarget) — and the read-only and undeclared
// names it still refuses through a field.
func TestAssignTargets(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string // a substring of the only finding; "" = no finding
	}{
		{"field", `var obj = {a: 1}
        obj.a = 2`, ""},
		{"nested field and index", `var cfg = {models: [{name: "a"}]}
        cfg.models[0].name = "b"`, ""},
		{"add-assign a field", `var spec = {attempts: 0}
        spec.attempts += 1`, ""},
		{"self field", `self.state.round = 1`, ""},
		{"self field index", `self.state.items[0] = 1`, ""},
		{"append through a field", `self.state.items.append(2)`, ""},
		{"optional access", `var obj = {a: 1}
        obj?.a = 2`, ast.NotAssignable},
		{"slice", `var arr = [1, 2, 3]
        arr[0..1] = [9]`, ast.NotAssignable},
		{"call in the chain", `var obj = {a: {b: 1}}
        obj.get("a").b = 2`, ast.NotAssignable},
		{"field of a const", `const c = {a: 1}
        c.a = 2`, `cannot assign to constant "c"`},
		{"field of an input", `self.limits.max = 2`, `cannot assign to input "limits"`},
		{"field of an undeclared self name", `self.ghost.x = 1`, `self.ghost: not a declared input, var, or mem`},
		{"field of an undefined variable", `ghost.x = 1`, `undefined variable "ghost"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			main := filepath.Join(t.TempDir(), "main.mh")
			write(t, main, `
workflow W {
    input limits: object = {max: 1}
    var state = {round: 0, items: [0]}
    step S {
        `+c.src+`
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
			if len(findings) != 1 || !strings.Contains(findings[0].Message, c.want) {
				t.Fatalf("expected one finding containing %q, got %+v", c.want, findings)
			}
		})
	}
}

// TestAssignToTypedParamFieldIsRejected: the typed signature's param is
// read-only through a field too.
func TestAssignToTypedParamFieldIsRejected(t *testing.T) {
	main := filepath.Join(t.TempDir(), "main.mh")
	write(t, main, `
type In = { n: number }
workflow W(req: In) {
    step S {
        req.n = 2
    }
}
`)
	findings := lint.File(main)
	if len(findings) != 1 || !strings.Contains(findings[0].Message, `the typed parameter is read-only`) {
		t.Fatalf("expected the read-only param finding, got %+v", findings)
	}
}

// TestAssignBaseFieldInPartials: in a fragment, `base.spec.attempts` writes
// through the base fragment's var; a field of a base-declared name is
// checked against the base like `base.spec` is.
func TestAssignBaseFieldInPartials(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "main.mh")
	write(t, main, `
import "gen.mh"

partial workflow W {
    var spec = {attempts: 0}
    entry step Load {
        self.spec.attempts += 1
        goto Generate
    }
}
`)
	write(t, filepath.Join(dir, "gen.mh"), `
partial workflow W {
    var gen = {tries: 0}
    step Generate {
        gen.tries += 1
        base.spec.attempts += 1
        base.ghost.x = 1
    }
}
`)
	findings := lint.File(main)
	if len(findings) == 0 {
		t.Fatal("expected the base.ghost finding, got none")
	}
	for _, f := range findings {
		if !strings.Contains(f.Message, "ghost") || f.Line != 7 {
			t.Errorf("unexpected finding (only base.ghost, on line 7, is wrong): %+v", f)
		}
	}
}

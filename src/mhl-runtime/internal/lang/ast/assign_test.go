package ast_test

import (
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

// TestAssignTarget pins the one definition of an assignable target the
// interpreter and lint share.
func TestAssignTarget(t *testing.T) {
	cases := []struct {
		src      string
		ok       bool
		name     string
		pipeline bool
		path     int
	}{
		{"x", true, "x", false, 0},
		{"x.f", true, "x", false, 1},
		{"x[0].f[i]", true, "x", false, 3},
		{"self.x", true, "x", true, 0},
		{"self.spec.attempts", true, "spec", true, 1},
		{"base.pool[0]", true, "pool", true, 1},
		{"base", true, "base", false, 0},
		{"base[0]", true, "base", false, 1},
		{"self", false, "", false, 0},
		{"self[0]", false, "", false, 0},
		{"x?.f", false, "", false, 0},
		{"x[0..1]", false, "", false, 0},
		{"x.f()", false, "", false, 0},
		{"x.f().g", false, "", false, 0},
		{"x with {a: 1}", false, "", false, 0},
		{"(x).f", false, "", false, 0},
	}
	for _, c := range cases {
		e, err := parser.ParseExpr(c.src)
		if err != nil {
			t.Fatalf("%s: parse: %v", c.src, err)
		}
		pf := ast.BarePostfix(e)
		if pf == nil {
			t.Fatalf("%s: not a bare postfix", c.src)
		}
		name, pipeline, path, ok := ast.AssignTarget(pf)
		if ok != c.ok || name != c.name || pipeline != c.pipeline || len(path) != c.path {
			t.Errorf("%s: got (%q, %v, %d trailers, %v), want (%q, %v, %d, %v)", c.src, name, pipeline, len(path), ok, c.name, c.pipeline, c.path, c.ok)
		}
	}
}

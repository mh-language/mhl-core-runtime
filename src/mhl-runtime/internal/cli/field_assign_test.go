package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// TestFieldAssignment runs `x.field = v` targets — on a step var, a pipeline
// var (bare and through `self.`), mixed with indexes, with `+=` and the
// `append` statement sugar — and the shapes and names still refused.
func TestFieldAssignment(t *testing.T) {
	cases := []struct {
		name string
		src  string // a pipeline P program
		out  string // a substring of the output; "" when err is set
		err  string // a substring of the run error; "" = must succeed
	}{
		{"step var field", wrapStep(`
        var obj = {a: 1}
        obj.a = 2
        log(obj)`), `{"a":2}`, ""},
		{"adds an absent field", wrapStep(`
        var obj = {a: 1}
        obj.b = 2
        log(obj)`), `{"a":1,"b":2}`, ""},
		{"field then index then field", wrapStep(`
        var cfg = {models: [{name: "a"}, {name: "b"}]}
        cfg.models[1].name = "c"
        log(cfg)`), `{"models":[{"name":"a"},{"name":"c"}]}`, ""},
		{"index then field", wrapStep(`
        var rows = [{n: 1}]
        rows[0].n += 41
        log(rows)`), `[{"n":42}]`, ""},
		{"add-assign a field", wrapStep(`
        var spec = {attempts: 1, log: "a"}
        spec.attempts += 1
        spec.log += "b"
        log(spec)`), `{"attempts":2,"log":"ab"}`, ""},
		{"append through a field", wrapStep(`
        var gen = {valid: [1]}
        gen.valid.append(2)
        log(gen)`), `{"valid":[1,2]}`, ""},
		{"no aliasing", wrapStep(`
        var a = {x: {y: 1}}
        var b = a
        b.x.y = 2
        log(a)
        log(b)`), "{\"x\":{\"y\":1}}\n{\"x\":{\"y\":2}}", ""},
		{"a ref field is shared", wrapStep(`
        var r = ref {n: 1}
        var holder = {r: r}
        holder.r.n = 5
        log(r.n)`), "5", ""},
		{"pipeline var across steps", `
pipeline P {
    var spec = {attempts: 0, previous: ""}
    step A {
        self.spec.attempts += 1
        spec.previous = "draft"
    }
    step B {
        self.spec.attempts += 1
        log(self.spec)
    }
}
`, `{"attempts":2,"previous":"draft"}`, ""},
		{"mem field", `
pipeline P {
    mem state = {round: 0}
    step A {
        self.state.round = 3
        log(self.state)
    }
}
`, `{"round":3}`, ""},
		{"field of a variable named base", wrapStep(`
        var base = {x: 1}
        base.x = 2
        log(base)`), `{"x":2}`, ""},
		{"missing intermediate field", wrapStep(`
        var obj = {}
        obj.a.b = 1`), "", `field "a" not found`},
		{"field on a non-object", wrapStep(`
        var n = 1
        n.x = 2`), "", `cannot set field "x" on a number value`},
		{"field through a non-object", wrapStep(`
        var obj = {a: "s"}
        obj.a.b.c = 1`), "", `cannot access field "b" on a string value`},
		{"add-assign an absent field", wrapStep(`
        var obj = {}
        obj.n += 1`), "", `field "n" not found`},
		{"optional access", wrapStep(`
        var obj = {a: 1}
        obj?.a = 2`), "", ast.NotAssignable},
		{"field of a const", wrapStep(`
        const c = {a: 1}
        c.a = 2`), "", `cannot assign to constant "c"`},
		{"field of an input", `
pipeline P {
    input limits: object = {max: 1}
    step A {
        self.limits.max = 2
    }
}
`, "", `cannot assign to input "limits"`},
		{"field of an undefined variable", wrapStep(`
        ghost.x = 1`), "", `undefined variable "ghost"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := run(t, c.src)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("expected an error containing %q, got %v (output %q)", c.err, err, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("run: %v (output %q)", err, out)
			}
			if !strings.Contains(out, c.out) {
				t.Errorf("expected output containing %q, got %q", c.out, out)
			}
		})
	}
}

// TestFieldAssignmentAcrossFragments writes a field of the base fragment's
// var from another fragment (`base.spec.attempts`) and of a fragment's own
// var, and reads both back through the output projection.
func TestFieldAssignmentAcrossFragments(t *testing.T) {
	run := runJSONFiles(t, map[string]string{
		"main.mh": `
import "gen.mh"

partial workflow W {
    var spec = {attempts: 0}
    var result = {}

    output: result

    entry step Load {
        self.spec.attempts += 1
        goto Generate
    }
}
`,
		"gen.mh": `
partial workflow W {
    var gen = {pool: []}

    step Generate {
        gen.pool.append("p1")
        base.spec.attempts += 1
        base.result.attempts = base.spec.attempts
        base.result.pool = gen.pool
    }
}
`,
	})
	obj, err := run("main.mh")
	if err != nil {
		t.Fatalf("run: %v (%v)", err, obj)
	}
	got, _ := json.Marshal(obj["vars"])
	if string(got) != `{"attempts":2,"pool":["p1"]}` {
		t.Errorf("output = %s, want {\"attempts\":2,\"pool\":[\"p1\"]} (%v)", got, obj)
	}
}

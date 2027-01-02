package parser

import (
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// `on <event>[(param)] { ... }` parses into the same property-with-a-lambda
// the older `<event>: (param) -> { ... }` spelling does, marked On; without a
// parameter the lambda still takes one, named ast.HookParamOmitted.
func TestOnHookExpandsToProperty(t *testing.T) {
	prog, err := Parse(`
workflow P {
    on step_end(step) { log(step.step) }
    on session_start { log("start") }
    step One { }
}
`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	body := prog.Decls[0].Pipeline.Body
	for i, want := range []struct{ name, param string }{{"step_end", "step"}, {"session_start", ast.HookParamOmitted}} {
		m := body[i]
		if m.Hook != nil || m.Prop == nil || !m.Prop.On || m.Prop.Name != want.name {
			t.Fatalf("member %d: want an On property %q, got %+v", i, want.name, m)
		}
		l, ok := ast.LambdaValue(m.Prop.Value)
		if !ok || len(l.Params) != 1 || l.Params[0].Name != want.param || len(l.Block) != 1 {
			t.Fatalf("member %d: want a one-statement lambda of (%s), got %+v", i, want.param, l)
		}
	}
}

// An agent's `on <event>[(params)] { ... }` parses into the property the
// older spelling does, marked On, with the parameters as written and in
// source order among the other properties — in an inline agent too.
func TestAgentOnHookExpandsToProperty(t *testing.T) {
	prog, err := Parse(`
agent A {
    on before { return { who: "x" } }
    command: "echo"
    on after(reply) { return reply }
    fallback: [agent { command: "echo" on after { return result } }]
}
`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	a := prog.Decls[0].Agent
	if a.Hooks != nil {
		t.Fatalf("Hooks should be cleared, got %d", len(a.Hooks))
	}
	var names []string
	for _, p := range a.Props {
		names = append(names, p.Name)
	}
	if got := strings.Join(names, ","); got != "before,command,after,fallback" {
		t.Fatalf("properties = %s", got)
	}
	for i, params := range map[int]int{0: 0, 2: 1} {
		l, ok := ast.LambdaValue(a.Props[i].Value)
		if !a.Props[i].On || !ok || len(l.Params) != params || len(l.Block) != 1 {
			t.Fatalf("property %d: want an On lambda of %d parameter(s), got %+v", i, params, l)
		}
	}
	refs, err := ast.AgentFallbackRefs(a)
	if err != nil || len(refs) != 1 || refs[0].Inline == nil {
		t.Fatalf("fallback: %v %+v", err, refs)
	}
	inline := refs[0].Inline
	if inline.Hooks != nil || len(inline.Props) != 2 || inline.Props[1].Name != "after" || !inline.Props[1].On {
		t.Fatalf("inline agent: want its hook as an On property, got %+v", inline.Props)
	}
}

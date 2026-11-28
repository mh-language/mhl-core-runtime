package ast

import "github.com/alecthomas/participle/v2/lexer"

// Binding is one name a pipeline/workflow body declares — an `input`,
// `const`, `var` or `mem` member: the names a step reads bare or through
// `self.`/`base.`. A partial declaration's fragments all declare into this
// one set of names.
type Binding struct {
	Kind string // "input", "const", "var" or "mem"
	Name string
	Pos  lexer.Position
}

// Rebinding is a body member declaring a name an earlier member already
// declared: First is the earlier declaration, Again the later one.
type Rebinding struct {
	First, Again Binding
}

// Rebindings lists, in body order, every member of p that declares a name an
// earlier member already declared — for a merged partial declaration, across
// all its fragments. Nothing at run time tells the two apart: one silently
// replaces the other (the later var's initial value wins; a var and an input
// of one name overwrite each other). lint.checkRebindings reports them and
// runtime.FindPipeline refuses to run one.
func (p *Pipeline) Rebindings() []Rebinding {
	var out []Rebinding
	first := map[string]Binding{}
	for _, m := range p.Body {
		b, ok := memberBinding(m)
		if !ok {
			continue
		}
		if f, seen := first[b.Name]; seen {
			out = append(out, Rebinding{First: f, Again: b})
			continue
		}
		first[b.Name] = b
	}
	return out
}

// memberBinding is the name m declares, when m is an input/const/var/mem.
func memberBinding(m *PipelineMember) (Binding, bool) {
	switch {
	case m.Input != nil:
		return Binding{Kind: "input", Name: m.Input.Name, Pos: m.Input.Pos}, true
	case m.Const != nil:
		return Binding{Kind: "const", Name: m.Const.Name, Pos: m.Pos}, true
	case m.Var != nil:
		return Binding{Kind: "var", Name: m.Var.Name, Pos: m.Pos}, true
	case m.Mem != nil:
		return Binding{Kind: "mem", Name: m.Mem.Name, Pos: m.Pos}, true
	}
	return Binding{}, false
}

package ast

import "github.com/alecthomas/participle/v2/lexer"

// Router declares a set of already-declared `agent`s and a decision policy
// for picking one of them at call time (`.delegate(prompt: ...)`). Unlike
// Agent, a Router always requires a name — there is no inline-literal form.
//
// Hooks holds each `on <event>(params) { ... }` member as written — today
// only `on select(prompt[, call]) { ... }`. It is pure syntax:
// parser.expandHooks rewrites every one into the Property the older spelling
// produces (`on select(prompt) { ... }`, marked Property.On) and clears
// Hooks, so lint, the interpreter and the LSP only ever read Props.
type Router struct {
	Pos   lexer.Position
	Name  string          `parser:"'router' @Ident '{'"`
	Hooks []*PipelineHook `parser:"( @@" json:",omitempty"`
	Props []*Property     `parser:"| @@ )* '}'"`
	// Doc is the `///` block right above the router (parser.attachDeclDocs):
	// its description, read by RouterDescription.
	Doc string `parser:"" digest:"-"`
}

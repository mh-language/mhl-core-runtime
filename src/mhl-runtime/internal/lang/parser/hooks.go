package parser

import (
	"sort"

	"github.com/alecthomas/participle/v2/lexer"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// expandHooks rewrites every `on <event>[(param)] { ... }` member of a
// pipeline/workflow body (ast.PipelineHook) into the property the older
// spelling parses to — `<event>: (param) -> { ... }` — marked Property.On.
// A hook written without a parameter gets one named ast.HookParamOmitted,
// so the lambda always takes the one argument the runtime passes. With more
// than one parameter the lambda keeps only the first; Property.OnParams
// keeps them all for lint to report.
//
// A router's `on select(prompt[, call]) { ... }` becomes its `select`
// property the same way (expandRouterHooks).
func expandHooks(prog *ast.Program) {
	for _, decl := range prog.Decls {
		if decl.Router != nil {
			expandRouterHooks(decl.Router)
		}
		if decl.Pipeline == nil {
			continue
		}
		for _, m := range decl.Pipeline.Body {
			h := m.Hook
			if h == nil {
				continue
			}
			param := &ast.Param{Pos: h.Pos, Name: ast.HookParamOmitted}
			if len(h.Params) > 0 {
				param = h.Params[0]
			}
			m.Prop = &ast.Property{
				Pos:      h.Pos,
				EndPos:   h.EndPos,
				Name:     h.Event,
				Value:    lambdaExpr(&ast.Lambda{Params: []*ast.Param{param}, Block: h.Block}, h.Pos),
				On:       true,
				OnParams: h.Params,
			}
			m.Hook = nil
		}
	}
}

// expandRouterHooks rewrites each `on <event>(params) { ... }` member of a
// router body into the property `<event>: (params) -> { ... }`, marked
// Property.On, in source order among the other properties. The lambda keeps
// every parameter as written (select takes one or two); a hook written
// without any gets one named ast.HookParamOmitted. The lambda owns the
// parameters — Property.OnParams stays nil — so nothing is shared between
// two fields.
func expandRouterHooks(r *ast.Router) {
	if len(r.Hooks) == 0 {
		return
	}
	for _, h := range r.Hooks {
		params := h.Params
		if len(params) == 0 {
			params = []*ast.Param{{Pos: h.Pos, Name: ast.HookParamOmitted}}
		}
		r.Props = append(r.Props, &ast.Property{
			Pos:    h.Pos,
			EndPos: h.EndPos,
			Name:   h.Event,
			Value:  lambdaExpr(&ast.Lambda{Params: params, Block: h.Block}, h.Pos),
			On:     true,
		})
	}
	r.Hooks = nil
	sort.SliceStable(r.Props, func(i, j int) bool {
		a, b := r.Props[i].Pos, r.Props[j].Pos
		return a.Offset < b.Offset
	})
}

// expandAgentHooks rewrites each `on <event>[(params)] { ... }` member of an
// agent body into the property `<event>: (params) -> { ... }`, marked
// Property.On, in source order among the other properties. The lambda takes
// the parameters exactly as written — none for `on before { ... }` — and
// owns them, so nothing is shared between two fields. It is reached from
// expandShorthand's walk, which visits every agent, inline ones included.
func expandAgentHooks(a *ast.Agent) {
	if len(a.Hooks) == 0 {
		return
	}
	for _, h := range a.Hooks {
		a.Props = append(a.Props, &ast.Property{
			Pos:    h.Pos,
			EndPos: h.EndPos,
			Name:   h.Event,
			Value:  lambdaExpr(&ast.Lambda{Params: h.Params, Block: h.Block}, h.Pos),
			On:     true,
		})
	}
	a.Hooks = nil
	sort.SliceStable(a.Props, func(i, j int) bool {
		return a.Props[i].Pos.Offset < a.Props[j].Pos.Offset
	})
}

// lambdaExpr builds the expression for a bare lambda literal, at pos.
func lambdaExpr(l *ast.Lambda, pos lexer.Position) *ast.Expr {
	e := identExpr("", pos)
	p := ast.BarePostfix(e).Primary
	p.Ident = ""
	p.Lambda = l
	return e
}

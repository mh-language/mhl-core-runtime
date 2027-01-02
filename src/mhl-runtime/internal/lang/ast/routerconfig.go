package ast

import "fmt"

// This file holds the AST-literal-reading parts of a router declaration's
// config properties, mirroring agentconfig.go's split: these functions only
// ever read literals already present in the parse tree, shared by
// internal/lang/lint and internal/engine/interpreter.

// RouterAgentRefs reads a router's `agents: [...]` property — a bare array
// of identifiers, each naming an already-declared `agent`. Unlike
// AgentFallbackRefs, there is no inline `agent { ... }` literal form: a
// router only ever references agents declared elsewhere.
func RouterAgentRefs(router *Router) ([]string, error) {
	for _, prop := range router.Props {
		if prop.Name != "agents" {
			continue
		}
		arr := BareArray(prop.Value)
		if arr == nil {
			return nil, fmt.Errorf("router %q agents must be an array", router.Name)
		}
		names := make([]string, 0, len(arr.Items))
		for _, item := range arr.Items {
			name, ok := IdentValue(item)
			if !ok {
				return nil, fmt.Errorf("router %q agents entries must be declared agent names", router.Name)
			}
			names = append(names, name)
		}
		return names, nil
	}
	return nil, fmt.Errorf("router %q has no agents", router.Name)
}

// DeciderRef is a router's `decider: ...` property: either an inline
// `agent { ... }` literal or a bare name referring to another declared
// agent — the same two shapes FallbackRef already reads for an agent's own
// `fallback: [...]`. Resolving Name against the program (including
// import-alias handling) stays in each caller's own package, exactly like
// FallbackRef's doc comment already notes for that same pre-existing
// duplication between internal/lang/lint and internal/engine/interpreter.
type DeciderRef struct {
	Inline *Agent
	Name   string
}

// RouterDeciderRef reads a router's `decider: ...` property, if declared.
// The decider is the agent the LLM cascade calls to pick one of `agents:`
// — an ordinary, independently useful agent (it may even be a lightweight
// one dedicated to routing), not one of RouterBodyProperties'
// engine/command/... duplicated directly on the router. ok is false when
// the router declares no `decider` at all.
func RouterDeciderRef(router *Router) (ref DeciderRef, ok bool, err error) {
	for _, prop := range router.Props {
		if prop.Name != "decider" {
			continue
		}
		if inline, isInline := AgentValue(prop.Value); isInline {
			return DeciderRef{Inline: inline}, true, nil
		}
		if name, isName := IdentValue(prop.Value); isName {
			return DeciderRef{Name: name}, true, nil
		}
		return DeciderRef{}, true, fmt.Errorf("router %q decider must be an inline agent {...} block or a declared agent name", router.Name)
	}
	return DeciderRef{}, false, nil
}

// RouterHasDecider reports whether router declares a `decider` property at
// all (regardless of whether it resolves to a real agent — that's
// RouterDeciderRef's job). The LLM cascade is entirely optional: a router
// that declares no `decider` is a purely deterministic one — its `select`
// hook is the only way `.delegate()` can ever resolve an agent, and a
// `select` miss is a clear, dedicated error instead of an attempt to run an
// unconfigured decision call.
func RouterHasDecider(router *Router) bool {
	_, ok, _ := RouterDeciderRef(router)
	return ok
}

// RouterSelectExpr reads a router's select hook, if declared — written `on
// select(prompt[, call]) { ... }`, which the parser rewrites into the
// `select` property read here (the older spelling, `select: (prompt) -> {
// ... }`): a Property whose Value resolves to a lambda of one or two
// parameters. This only reports whether the property is present at all; it's
// the shared building block for both the interpreter's evaluation of it and
// lint's static "can this router ever decide anything" check
// (checkRouterDecidable).
func RouterSelectExpr(router *Router) (*Expr, bool) {
	for _, p := range router.Props {
		if p.Name == "select" {
			return p.Value, true
		}
	}
	return nil, false
}

// RouterDescription reads a router's optional `description: "..."` — what a
// router listing this one in its own `agents:` tells its decider about it,
// the way an agent's description does (AgentDescription).
func RouterDescription(router *Router) (string, bool) {
	for _, prop := range router.Props {
		if prop.Name == "description" {
			return StringValue(prop.Value)
		}
	}
	return router.Doc, router.Doc != ""
}

// RouterBodyProperty is one property allowed directly in a `router { ... }`
// body. RouterBodyProperties below is the single source of truth
// internal/lang/lint (checkRouterProperties) and internal/lsp (property
// completion) both derive their allow-list from, so adding one is a single
// edit here plus wiring its value into the interpreter's router.go.
type RouterBodyProperty struct {
	Name string
	// Doc is the one-line detail shown in editor completion.
	Doc string
	// Hook marks a property written as an event handler — `on select(prompt)
	// { ... }` — which the parser rewrites into this property; the property
	// spelling still works, deprecated.
	Hook bool
	// Deprecated marks a property that still works but should not be written.
	Deprecated bool
}

// RouterBodyProperties is the allow-list of router body properties.
var RouterBodyProperties = []RouterBodyProperty{
	{Name: "agents", Doc: "[Agent, ...] — required; the declared agents .run() may choose among. An entry may be another router, which then decides among its own"},
	{Name: "select", Hook: true, Doc: "on select(prompt[, call]) { ... } — deterministic hook tried before the LLM decision; returns an agent name, or nothing to hand the choice to the decider (an error without one). call is what the call passed besides the prompt: {inputs, schema, skills}. A returned name that is not one of agents is always an error, never a silent cascade — return nameof(Billing), not a string literal, so mhl lint catches a typo"},
	{Name: "description", Deprecated: true, Doc: "deprecated: write it as /// lines right above the router — what the decider of a router listing this one in its agents reads about it"},
	{Name: "decider", Doc: "Agent | agent {...} — optional; an ordinary declared agent (or inline literal) the LLM cascade calls to pick one of agents when select is absent/inconclusive. It is called as Decider.run(...) would be: its engine, retry, cache, hooks, guard and fallback all apply — nothing is duplicated on the router. Omit entirely for a purely deterministic router driven only by select"},
}

// RouterBodyPropertyNames returns the allow-list as a set, for a membership
// check.
func RouterBodyPropertyNames() map[string]bool {
	m := make(map[string]bool, len(RouterBodyProperties))
	for _, p := range RouterBodyProperties {
		m[p.Name] = true
	}
	return m
}

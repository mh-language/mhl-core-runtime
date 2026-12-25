package interpreter

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// Who made a router's decision (RouterEvent.By, `decide()`'s `by`).
const (
	RoutedBySelect  = "select"
	RoutedByDecider = "decider"
)

// RouterEvent is one decision of a router — which agent, and whether its
// select hook or its decider chose — reported to the observer a run installs
// with WithRouterObserver: execsvc.Request.OnRouter, which `mhl run --format
// jsonl` writes as "router" events. A decision that fails reports nothing.
type RouterEvent struct {
	Router string
	Agent  string
	// By is RoutedBySelect or RoutedByDecider.
	By string
	// Elapsed is the time the decision took, the decider's call included.
	Elapsed time.Duration
}

type routerObserverKey struct{}

// WithRouterObserver returns ctx with fn installed: every router decision
// made under it is reported to fn, from the goroutine that made it.
func WithRouterObserver(ctx context.Context, fn func(RouterEvent)) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, routerObserverKey{}, fn)
}

func routerObserver(ctx context.Context) func(RouterEvent) {
	fn, _ := ctx.Value(routerObserverKey{}).(func(RouterEvent))
	return fn
}

func findRouter(prog *ast.Program, name string) (*ast.Router, bool) {
	name = resolveName(prog, name)
	for _, decl := range prog.Decls {
		if decl.Router != nil && decl.Router.Name == name {
			return decl.Router, true
		}
	}
	return nil, false
}

// isRouter reports whether name is a declared router. evalPostfix asks before
// it takes `name.delegate/decide/select(...)` for a router call: those are
// plain names a tool method may carry too.
func isRouter(prog *ast.Program, name string) bool {
	_, ok := findRouter(prog, name)
	return ok
}

// routeTarget is one entry of a router's `agents: [...]`: a declared agent,
// or another router, which decides in turn among its own.
type routeTarget struct {
	name   string
	agent  *ast.Agent
	router *ast.Router
}

// description is what the decider reads about the target: an agent's
// `description`, or a router's.
func (t routeTarget) description() string {
	if t.agent != nil {
		d, _ := ast.AgentDescription(t.agent)
		return d
	}
	d, _ := ast.RouterDescription(t.router)
	return d
}

// routerTargets resolves a router's `agents: [...]` property to the declared
// agents and routers it names, in order — error `"router %q: agent %q is not
// declared"` on a name that resolves to neither, mirroring agentFallback's
// own check.
func routerTargets(prog *ast.Program, router *ast.Router) ([]routeTarget, error) {
	names, err := ast.RouterAgentRefs(router)
	if err != nil {
		return nil, err
	}
	targets := make([]routeTarget, 0, len(names))
	for _, name := range names {
		if agent, ok := findAgent(prog, name); ok {
			targets = append(targets, routeTarget{name: agent.Name, agent: agent})
			continue
		}
		if sub, ok := findRouter(prog, name); ok {
			targets = append(targets, routeTarget{name: sub.Name, router: sub})
			continue
		}
		return nil, fmt.Errorf("router %q: agent %q is not declared", router.Name, name)
	}
	return targets, nil
}

// routerLeafInputs adds to names every input an agent reachable from router
// declares, through the routers it lists. seen guards a cycle.
func routerLeafInputs(prog *ast.Program, router *ast.Router, names map[string]any, seen map[string]bool) {
	if seen[router.Name] {
		return
	}
	seen[router.Name] = true
	targets, err := routerTargets(prog, router)
	if err != nil {
		return
	}
	for _, t := range targets {
		if t.router != nil {
			routerLeafInputs(prog, t.router, names, seen)
			continue
		}
		for _, in := range t.agent.Inputs {
			names[in.Name] = nil
		}
	}
}

func findTarget(targets []routeTarget, name string) (routeTarget, bool) {
	for _, t := range targets {
		if t.name == name {
			return t, true
		}
	}
	return routeTarget{}, false
}

func targetNames(targets []routeTarget) []string {
	names := make([]string, len(targets))
	for i, t := range targets {
		names[i] = t.name
	}
	return names
}

// routeCall is what a call passed besides its prompt, for a select hook that
// declares the `call` parameter (routerCallInfo): the inputs it named, its
// schema text (nil when it gave none) and the skill names it selected.
type routeCall struct {
	passed map[string]any
	schema any
	skills []string
}

// routeCallOf is the routeCall of arguments already resolved — an agent's
// call, when a router is one of its fallbacks.
func routeCallOf(passed map[string]any, schemaText string, skills []string) func() (routeCall, error) {
	return func() (routeCall, error) {
		rc := routeCall{passed: passed, skills: skills}
		if schemaText != "" {
			rc.schema = schemaText
		}
		return rc, nil
	}
}

// routeCallFrom evaluates the routeCall of a `Router.run/decide/select(...)`
// call, in the caller's scope, the first time a hook asks for it. The chosen
// agent's own run evaluates the arguments again, the way the prompt is.
func routeCallFrom(ctx *evalCtx, routerName string, call *ast.Call, depth int) func() (routeCall, error) {
	var (
		done bool
		rc   routeCall
		err  error
	)
	return func() (routeCall, error) {
		if done {
			return rc, err
		}
		done = true
		if rc.passed, err = callInputArgs(ctx, routerName, call, depth); err != nil {
			return rc, err
		}
		text, ok, serr := resolveAgentStringArg(ctx, call, "schema", depth)
		if serr != nil {
			err = fmt.Errorf("%s.select: %w", routerName, serr)
			return rc, err
		}
		if ok {
			rc.schema = text
		}
		if rc.skills, _, err = resolveCallSkillsArg(call); err != nil {
			err = fmt.Errorf("%s.select: %w", routerName, err)
		}
		return rc, err
	}
}

// routerPrompt resolves the `prompt:` of a router call; method words the
// errors.
func routerPrompt(ctx *evalCtx, routerName, method string, call *ast.Call, depth int) (string, error) {
	promptText, ok, err := resolvePromptArgument(ctx, call, depth)
	if err != nil {
		return "", fmt.Errorf("%s.%s: %w", routerName, method, err)
	}
	if !ok || promptText == "" {
		return "", fmt.Errorf("%s.%s requires a non-empty prompt", routerName, method)
	}
	return promptText, nil
}

// runRouterDelegate executes router's `.run(...)` call (older name:
// `.delegate(...)`). It resolves what to run via a hybrid decision: a
// deterministic `select` hook runs first (routerSelect), if declared; only
// when it's absent or returns nothing does this fall back to an LLM decision
// call against router's `decider` agent (routerDecide) — and that cascade
// only happens at all when one is actually declared (ast.RouterHasDecider).
// A router with no `decider` is a deliberately, purely deterministic one: a
// `select` miss there is a clear, dedicated error rather than an attempt to
// run an unconfigured agent. The chosen agent then runs with call's original
// arguments — so it sees the same `prompt:`/`schema:` the caller passed —
// and its response is returned unchanged, gaining that agent's own
// before/after/retry/cache/fallback behavior for free. A chosen router
// decides in turn, on the same prompt.
//
// method is the name the call used — "run", the spelling an agent shares, or
// the older "delegate" — and only words the errors.
func runRouterDelegate(ctx *evalCtx, routerName, method string, router *ast.Router, call *ast.Call, depth int) (string, error) {
	promptText, err := routerPrompt(ctx, routerName, method, call, depth)
	if err != nil {
		return "", err
	}
	return routerRun(ctx, routerName, method, router, call, promptText, routeCallFrom(ctx, routerName, call, depth), depth, nil)
}

// routerRun is one router's part of a run: its decision, then the agent it
// chose — or the router it chose, which decides next. via is the routers
// already passed through, outermost first.
func routerRun(ctx *evalCtx, routerName, method string, router *ast.Router, call *ast.Call, promptText string, rc func() (routeCall, error), depth int, via []string) (response string, err error) {
	if err := routerCycle(routerName, via); err != nil {
		return "", err
	}
	// One span per router: the decision (select, the decider's call) and
	// what it chose to run are its children.
	spanCtx, span := telemetry.Start(goctxOf(ctx), "mhl.router "+routerName, telemetry.Router.String(routerName))
	defer enterSpan(ctx, spanCtx)()
	defer func() { telemetry.End(span, err) }()

	chosen, _, err := routerResolve(ctx, span, routerName, method, router, promptText, rc, depth)
	if err != nil {
		return "", err
	}
	if chosen.router != nil {
		return routerRun(ctx, chosen.name, method, chosen.router, call, promptText, rc, depth, append(via, routerName))
	}
	return runAgent(ctx, chosen.name, chosen.agent, call, depth)
}

// routerCycle refuses a router reached again through the routers it lists.
// mhl lint reports the cycle at the declaration (checkRouterAgentRefs).
func routerCycle(routerName string, via []string) error {
	for _, v := range via {
		if v == routerName {
			return fmt.Errorf("router %q routes back to itself (%s -> %s)", routerName, strings.Join(via, " -> "), routerName)
		}
	}
	return nil
}

// routerLeafAgent decides, for a prompt and call already resolved, which
// agent router leads to — through the routers it may choose on the way —
// without running it. An agent's `fallback:` uses it for a router entry: the
// agent it returns is that leg. Each router passed through has its span and
// reports its decision.
func routerLeafAgent(ctx *evalCtx, routerName string, router *ast.Router, promptText string, rc func() (routeCall, error), depth int) (*ast.Agent, error) {
	var via []string
	for {
		if err := routerCycle(routerName, via); err != nil {
			return nil, err
		}
		_, span := telemetry.Start(goctxOf(ctx), "mhl.router "+routerName, telemetry.Router.String(routerName))
		chosen, _, err := routerResolve(ctx, span, routerName, "run", router, promptText, rc, depth)
		telemetry.End(span, err)
		if err != nil {
			return nil, err
		}
		if chosen.router == nil {
			return chosen.agent, nil
		}
		via = append(via, routerName)
		routerName, router = chosen.name, chosen.router
	}
}

// runRouterDecide executes `RouterName.decide(prompt: ...)`: the whole
// decision `.run(...)` makes — select, then the decider when select returns
// nothing — without running what it chose. It returns `{agent, by}`: the
// name chosen among the router's `agents` (an agent's, or a router's) and
// who chose it (RoutedBySelect or RoutedByDecider). Unlike `.select(...)` it
// never returns null: a router that cannot decide fails here the way its run
// would. A decider is an LLM call, made again by a `.run(...)` that follows
// unless the decider declares `cache:`.
func runRouterDecide(ctx *evalCtx, routerName string, router *ast.Router, call *ast.Call, depth int) (result any, err error) {
	promptText, err := routerPrompt(ctx, routerName, "decide", call, depth)
	if err != nil {
		return nil, err
	}
	spanCtx, span := telemetry.Start(goctxOf(ctx), "mhl.router "+routerName, telemetry.Router.String(routerName))
	defer enterSpan(ctx, spanCtx)()
	defer func() { telemetry.End(span, err) }()

	chosen, by, err := routerResolve(ctx, span, routerName, "decide", router, promptText, routeCallFrom(ctx, routerName, call, depth), depth)
	if err != nil {
		return nil, err
	}
	return map[string]any{"agent": chosen.name, "by": by}, nil
}

// routerResolve makes router's decision for one prompt: the select hook
// first; when it returns nothing, the decider — if one is declared, else a
// dedicated error. It records the outcome on span and reports it to the
// run's observer (RouterEvent). method is the name the call used, for the
// errors.
func routerResolve(ctx *evalCtx, span *telemetry.Span, routerName, method string, router *ast.Router, promptText string, rc func() (routeCall, error), depth int) (routeTarget, string, error) {
	started := time.Now()
	targets, err := routerTargets(ctx.prog, router)
	if err != nil {
		return routeTarget{}, "", err
	}
	if len(targets) == 0 {
		return routeTarget{}, "", fmt.Errorf("router %q: agents must declare at least one agent", routerName)
	}

	selected, err := routerSelect(ctx, routerName, router, promptText, rc, depth)
	if err != nil {
		return routeTarget{}, "", err
	}
	by := RoutedBySelect
	chosen, found := findTarget(targets, selected)
	if !found {
		// A non-empty selected that still didn't resolve is almost always a
		// typo (or a stale rename) in select's returned name, not "select
		// declined to decide" — treated the same way, it would silently
		// fall through to the LLM cascade (or the generic "not configured"
		// error below), masking the real bug. Surfacing it immediately, by
		// name, against the actual declared agents, is what lets a typo be
		// caught the first time this router is ever called instead of
		// misrouting or erroring confusingly downstream.
		if selected != "" {
			return routeTarget{}, "", selectedUnknown(routerName, selected, targets)
		}
		if !ast.RouterHasDecider(router) {
			return routeTarget{}, "", fmt.Errorf("%s.%s: select did not resolve an agent, and no decider is configured — declare a decider on the router to enable an LLM cascade, or make select exhaustive", routerName, method)
		}
		by = RoutedByDecider
		if chosen, err = routerDecide(ctx, routerName, method, router, targets, promptText, depth); err != nil {
			return routeTarget{}, "", err
		}
	}

	span.SetAttributes(telemetry.RouterAgent.String(chosen.name), telemetry.RouterBy.String(by))
	if fn := routerObserver(goctxOf(ctx)); fn != nil {
		fn(RouterEvent{Router: routerName, Agent: chosen.name, By: by, Elapsed: time.Since(started)})
	}
	return chosen, by, nil
}

func selectedUnknown(routerName, selected string, targets []routeTarget) error {
	return fmt.Errorf("%s.select returned %q, which is not one of the declared agents (%s) — check for a typo, or use nameof(...) instead of a string literal so this is caught by mhl lint", routerName, selected, strings.Join(targetNames(targets), ", "))
}

// runRouterSelect executes a public `RouterName.select(prompt: ...)` call —
// the same select hook a run consults, exposed directly for a caller that
// needs to know the hook's answer *before* running. A router with no select
// hook (a purely LLM-decided one) has nothing deterministic to report, so
// calling `.select()` on one is a clear, dedicated error — never a silent
// `null` that would read as "select declined this time" when the truth is
// "this router can't answer that question at all". A resolved name is
// validated against the declared agents exactly like a run does, so a typo
// in the hook's returned name is caught the same way either way.
func runRouterSelect(ctx *evalCtx, routerName string, router *ast.Router, call *ast.Call, depth int) (any, error) {
	if _, ok := ast.RouterSelectExpr(router); !ok {
		return nil, fmt.Errorf("%s.select: router has no select hook declared (only a decider) — its choice can't be known before calling .delegate(...)", routerName)
	}
	promptText, err := routerPrompt(ctx, routerName, "select", call, depth)
	if err != nil {
		return nil, err
	}
	selected, err := routerSelect(ctx, routerName, router, promptText, routeCallFrom(ctx, routerName, call, depth), depth)
	if err != nil {
		return nil, err
	}
	if selected == "" {
		return nil, nil
	}
	targets, err := routerTargets(ctx.prog, router)
	if err != nil {
		return nil, err
	}
	if _, ok := findTarget(targets, selected); !ok {
		return nil, selectedUnknown(routerName, selected, targets)
	}
	return selected, nil
}

// routerSelect evaluates router's optional select hook — `on select(prompt)
// { ... }`, or the older `select:` lambda property the parser rewrites it
// into (ast.RouterSelectExpr) — against promptText. The hook takes the
// prompt and, optionally, a second parameter describing the rest of the
// call (routerCallInfo), so it can route on an input rather than on the
// prompt's wording. An empty return (with a nil error) means select is
// undeclared, or declared but returned nothing; the caller then cascades to
// the LLM decision phase (if one is configured; see ast.RouterHasDecider).
func routerSelect(ctx *evalCtx, routerName string, router *ast.Router, promptText string, rc func() (routeCall, error), depth int) (string, error) {
	expr, ok := ast.RouterSelectExpr(router)
	if !ok {
		return "", nil
	}
	v, err := evalExprAt(ctx, expr, depth)
	if err != nil {
		return "", fmt.Errorf("%s.select: %w", routerName, err)
	}
	closure, ok := v.(*Closure)
	if !ok {
		return "", fmt.Errorf("%s.select must be a hook, e.g. on select(prompt) { ... }", routerName)
	}
	args := []any{promptText}
	switch len(closure.def.Params) {
	case 1:
	case 2:
		info, err := routerCallInfo(ctx.prog, router, rc)
		if err != nil {
			return "", err
		}
		args = append(args, info)
	default:
		return "", fmt.Errorf("%s.select takes the prompt and, optionally, the call: on select(prompt) { ... } or on select(prompt, call) { ... }", routerName)
	}
	result, err := invokeClosureWithValues(closure, args, depth)
	if err != nil {
		return "", fmt.Errorf("%s.select: %w", routerName, err)
	}
	if result == nil {
		return "", nil
	}
	name, ok := result.(string)
	if !ok {
		return "", fmt.Errorf("%s.select must return a string agent name (or nothing), got %s", routerName, typeName(result))
	}
	return name, nil
}

// routerCallInfo is the value a select hook's second parameter is bound to:
// what the call passed besides the prompt, always with the same three
// fields — `inputs` (every input an agent reachable from the router
// declares, by name: the value the call passed, or null — never an agent's
// default, which differs per agent — so reading one the call left out is
// not a missing field), `schema` (the `schema:` text, or null) and `skills`
// (the names the call's `skills:` selects, in order; empty when none). It is
// built only for a hook that declares the parameter.
func routerCallInfo(prog *ast.Program, router *ast.Router, rc func() (routeCall, error)) (map[string]any, error) {
	call, err := rc()
	if err != nil {
		return nil, err
	}
	inputs := map[string]any{}
	routerLeafInputs(prog, router, inputs, map[string]bool{})
	for k, v := range call.passed {
		inputs[k] = v
	}
	skills := make([]any, len(call.skills))
	for i, n := range call.skills {
		skills[i] = n
	}
	return map[string]any{"inputs": inputs, "schema": call.schema, "skills": skills}, nil
}

// routerDecider resolves router's `decider: ...` property to the actual
// agent to call — either the inline `agent { ... }` literal, or the
// declared agent ref.Name names, mirroring agentFallback's identical
// Inline-vs-Name resolution for `fallback: [...]`. deciderName is a display
// name for error messages and tracing: ref.Name when there is one, else a
// synthesized "<router>.decider" for an unnamed inline literal.
func routerDecider(prog *ast.Program, routerName string, router *ast.Router) (deciderName string, decider *ast.Agent, err error) {
	ref, ok, err := ast.RouterDeciderRef(router)
	if err != nil {
		return "", nil, err
	}
	if !ok {
		return "", nil, fmt.Errorf("router %q has no decider", routerName)
	}
	if ref.Inline != nil {
		return routerName + ".decider", ref.Inline, nil
	}
	agent, found := findAgent(prog, ref.Name)
	if !found {
		return "", nil, fmt.Errorf("router %q: decider agent %q is not declared", routerName, ref.Name)
	}
	return ref.Name, agent, nil
}

// routerDecide runs the LLM cascade: it resolves router's `decider` agent
// (routerDecider) and calls it the way `Decider.run(...)` would
// (runAgentArgs) — its `before`/`after` hooks, `guard`, retry, cache and
// `fallback` all apply, under its own mhl.agent span, with nothing
// duplicated on the router — with a "pick one of these agents" prompt built
// from the targets' names (plus each one's optional `description`) and
// promptText, and a schema naming them.
func routerDecide(ctx *evalCtx, routerName, method string, router *ast.Router, targets []routeTarget, promptText string, depth int) (routeTarget, error) {
	deciderName, decider, err := routerDecider(ctx.prog, routerName, router)
	if err != nil {
		return routeTarget{}, err
	}

	names := targetNames(targets)
	decisionPrompt, decisionSchema := routerDecisionPrompt(targets, promptText), routerDecisionSchema(names)
	response, err := runAgentArgs(ctx, deciderName, decider, agentCallArgs{
		prompt: func(*evalCtx) (string, bool, error) { return decisionPrompt, true, nil },
		schema: func(*evalCtx) (string, error) { return decisionSchema, nil },
	}, depth)
	if err != nil {
		return routeTarget{}, fmt.Errorf("%s.%s: %w", routerName, method, err)
	}

	chosenName := matchAgentName(response, names)
	if chosenName == "" {
		return routeTarget{}, fmt.Errorf("%s.%s: could not resolve a delegate for the given prompt (model answered %q)", routerName, method, strings.TrimSpace(response))
	}
	chosen, _ := findTarget(targets, chosenName)
	return chosen, nil
}

// routerDecisionPrompt builds the "pick one of these agents" prompt sent to
// the decider agent during the cascade phase. Each target contributes its
// bare name, plus its optional `description` when declared — giving the
// decider more to go on than a name alone.
func routerDecisionPrompt(targets []routeTarget, promptText string) string {
	var b strings.Builder
	b.WriteString("You are a routing decision engine. Choose exactly one of the following agent names to handle the request below. Respond with only the chosen agent name and nothing else.\n\nAgents:\n")
	for _, t := range targets {
		b.WriteString("- ")
		b.WriteString(t.name)
		if desc := t.description(); desc != "" {
			b.WriteString(": ")
			b.WriteString(desc)
		}
		b.WriteString("\n")
	}
	b.WriteString("\nRequest:\n")
	b.WriteString(promptText)
	return b.String()
}

// routerDecisionSchema builds a JSON Schema constraining the decision
// call's answer to one of names — honored by the ollama/* engine (see
// adapters.Ollama.Run's format field); a cli/* engine only sees it if its
// own args: declares a literal "${schema}" placeholder.
func routerDecisionSchema(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = strconv.Quote(n)
	}
	return fmt.Sprintf(`{"type":"string","enum":[%s]}`, strings.Join(quoted, ","))
}

// matchAgentName matches an LLM decision response against the declared
// agent names — first an exact match (trimmed of surrounding whitespace and
// quotes, case-insensitive), then, for a model that answered with more than
// just the bare name, whichever declared name occurs earliest in the
// response (ties broken by the longer name at that position) — the "answer
// first, explanation after" shape a model typically produces, and the one
// that stays correct even when the response also quotes back the full list
// of candidate names (e.g. as part of restating the question). Returns ""
// when no declared name occurs in the response at all.
func matchAgentName(response string, names []string) string {
	resp := strings.Trim(strings.TrimSpace(response), `"'`)
	for _, n := range names {
		if strings.EqualFold(resp, n) {
			return n
		}
	}
	lowerResp := strings.ToLower(resp)
	bestIndex := -1
	best := ""
	for _, n := range names {
		idx := strings.Index(lowerResp, strings.ToLower(n))
		if idx < 0 {
			continue
		}
		if bestIndex == -1 || idx < bestIndex || (idx == bestIndex && len(n) > len(best)) {
			bestIndex = idx
			best = n
		}
	}
	return best
}

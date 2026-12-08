package interpreter

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// An agent's `guard: { input: [...], output: [...] }` lists checks its calls
// must pass. runAgent runs the input checks once, on the final prompt, before
// the first attempt: a refusal fails the call there, with no retry and no
// fallback. Every response, live or cached and from whichever leg, runs the
// output checks before it is accepted: a refusal fails that attempt, so
// `retry_on: ["guardrail"]` asks again and a fallback leg may answer, and a
// refused response is never cached. Like before/after, the checks belong to
// the agent called, not to its fallbacks, and run in the scope its hooks see.
//
// A check returns true (pass), false (refuse) or {ok, reason}. One that
// raises, or returns anything else, cannot decide: the call fails with that
// error, which is neither retried nor handed to a fallback.

// GuardEvent is the outcome of one guard check, reported to the observer a
// run installs with WithGuardObserver: execsvc.Request.OnGuard, which `mhl run
// --format jsonl` writes as "guard" events.
type GuardEvent struct {
	Agent string
	// Phase is ast.GuardInput or ast.GuardOutput.
	Phase string
	// Check is Tool.method, or #n (1-based) for a lambda.
	Check  string
	Passed bool
	// Reason is why the check refused; Error why it could not decide.
	Reason  string
	Error   string
	Elapsed time.Duration
}

type guardObserverKey struct{}

// WithGuardObserver returns ctx with fn installed: every guard check run
// under it is reported to fn, from the goroutine that ran the check.
func WithGuardObserver(ctx context.Context, fn func(GuardEvent)) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, guardObserverKey{}, fn)
}

func guardObserver(ctx context.Context) func(GuardEvent) {
	fn, _ := ctx.Value(guardObserverKey{}).(func(GuardEvent))
	return fn
}

// guardFault is a guard check that could not decide. It fails the call like
// any error but, unlike a refusal, is never retried, and no fallback is
// tried: every leg would meet the same check.
type guardFault struct{ err error }

func (f *guardFault) Error() string { return f.err.Error() }
func (f *guardFault) Unwrap() error { return f.err }

// isGuardFault reports whether err is, or wraps, a guardFault.
func isGuardFault(err error) bool {
	var fault *guardFault
	return errors.As(err, &fault)
}

// errRefused ends a refusing check's span: the reason stays out of traces.
var errRefused = errors.New("refused")

// agentGuard is one call's guard: the called agent's checks, made callable
// in the call's scope.
type agentGuard struct {
	ctx    *evalCtx
	agent  string
	trace  bool
	input  []guardFunc
	output []guardFunc
}

type guardFunc struct {
	label string
	call  func(text string) (any, error)
}

// resolveAgentGuard builds agent's guard for one call, in ctx (the scope its
// hooks see). It is nil when the agent declares no guard.
func resolveAgentGuard(ctx *evalCtx, agentName string, agent *ast.Agent, depth int) (*agentGuard, error) {
	cfg, ok, err := ast.AgentGuardConfig(agent)
	if err != nil || !ok {
		return nil, err
	}
	g := &agentGuard{ctx: ctx, agent: agentName, trace: agentTrace(agent)}
	if g.input, err = g.build(ast.GuardInput, cfg.Input, depth); err != nil {
		return nil, err
	}
	if g.output, err = g.build(ast.GuardOutput, cfg.Output, depth); err != nil {
		return nil, err
	}
	return g, nil
}

func (g *agentGuard) build(phase string, checks []ast.GuardCheck, depth int) ([]guardFunc, error) {
	funcs := make([]guardFunc, 0, len(checks))
	for i, c := range checks {
		label := c.Label(i)
		if c.Lambda != nil {
			v, err := evalExprAt(g.ctx, c.Expr, depth)
			if err != nil {
				return nil, fmt.Errorf("agent %q: %s guard %s: %w", g.agent, phase, label, err)
			}
			closure, ok := v.(*Closure)
			if !ok {
				return nil, fmt.Errorf("agent %q: %s guard %s is not a lambda", g.agent, phase, label)
			}
			funcs = append(funcs, guardFunc{label: label, call: func(text string) (any, error) {
				return invokeClosureWithValues(closure, []any{text}, depth)
			}})
			continue
		}
		tool, found := findTool(g.ctx.prog, c.Tool)
		if !found || findToolMethod(tool, c.Method) == nil {
			return nil, fmt.Errorf("agent %q: %s guard %s is not a declared tool method", g.agent, phase, label)
		}
		if findToolMethod(tool, c.Method).Internal {
			return nil, fmt.Errorf("agent %q: %s guard %s is internal to tool %s", g.agent, phase, label, tool.Name)
		}
		funcs = append(funcs, guardFunc{label: label, call: func(text string) (any, error) {
			return invokeToolMethod(g.ctx, tool, c.Method, []any{text}, depth)
		}})
	}
	return funcs, nil
}

// checkInput runs the input checks over the call's prompt.
func (g *agentGuard) checkInput(prompt string) error {
	return g.check(ast.GuardInput, g.input, prompt)
}

// outputCheck returns the func that runs the output checks over one
// response, or nil when there are none.
func (g *agentGuard) outputCheck() func(response string) error {
	if g == nil || len(g.output) == 0 {
		return nil
	}
	return func(response string) error { return g.check(ast.GuardOutput, g.output, response) }
}

// check runs checks over text in order and stops at the first that refuses
// it (a *runtime.GuardrailError) or cannot decide (a *guardFault).
func (g *agentGuard) check(phase string, checks []guardFunc, text string) error {
	for _, c := range checks {
		if err := g.run(phase, c, text); err != nil {
			return err
		}
	}
	return nil
}

func (g *agentGuard) run(phase string, c guardFunc, text string) error {
	spanCtx, span := telemetry.Start(goctxOf(g.ctx), "mhl.guard",
		telemetry.Agent.String(g.agent), telemetry.GuardPhase.String(phase), telemetry.GuardCheck.String(c.label))
	restore := enterSpan(g.ctx, spanCtx)
	start := time.Now()
	v, err := c.call(text)
	restore()
	ev := GuardEvent{Agent: g.agent, Phase: phase, Check: c.label, Elapsed: time.Since(start)}
	if err == nil {
		ev.Passed, ev.Reason, err = guardVerdict(v)
	}
	if err != nil {
		fault := &guardFault{fmt.Errorf("agent %q: %s guard %s: %w", g.agent, phase, c.label, err)}
		ev.Passed, ev.Reason, ev.Error = false, "", auth.Redact(err.Error())
		g.report(ev)
		telemetry.End(span, fault)
		return fault
	}
	span.SetAttributes(telemetry.GuardPassed.Bool(ev.Passed))
	g.report(ev)
	if ev.Passed {
		telemetry.End(span, nil)
		return nil
	}
	telemetry.End(span, errRefused)
	return &runtime.GuardrailError{Agent: g.agent, Phase: phase, Check: c.label, Reason: ev.Reason}
}

// report hands ev to the run's observer and, under `trace: true`, prints it.
func (g *agentGuard) report(ev GuardEvent) {
	if fn := guardObserver(goctxOf(g.ctx)); fn != nil {
		fn(ev)
	}
	if !g.trace || g.ctx == nil || g.ctx.out == nil {
		return
	}
	switch {
	case ev.Error != "":
		fmt.Fprintf(g.ctx.out, "agent %s: %s guard %s failed: %s\n", g.agent, ev.Phase, ev.Check, ev.Error)
	case ev.Passed:
		fmt.Fprintf(g.ctx.out, "agent %s: %s guard %s passed\n", g.agent, ev.Phase, ev.Check)
	default:
		fmt.Fprintf(g.ctx.out, "agent %s: %s guard %s refused: %s\n", g.agent, ev.Phase, ev.Check, auth.Redact(ev.Reason))
	}
}

// guardVerdict reads what a check returned: true passes, false refuses, and
// {ok, reason} says which, with a reason. Anything else is not a verdict.
func guardVerdict(v any) (passed bool, reason string, err error) {
	const want = "return true, false, or {ok: false, reason: \"...\"}"
	switch v := v.(type) {
	case bool:
		if !v {
			reason = "no reason given"
		}
		return v, reason, nil
	case map[string]any:
		ok, isBool := v["ok"].(bool)
		if !isBool {
			return false, "", fmt.Errorf("returned an object without a boolean ok: %s", want)
		}
		for key, field := range v {
			switch key {
			case "ok":
			case "reason":
				if field == nil {
					continue
				}
				s, isString := field.(string)
				if !isString {
					return false, "", fmt.Errorf("reason must be a string, got %s", typeName(field))
				}
				reason = s
			default:
				return false, "", fmt.Errorf("returned an object with %q: %s", key, want)
			}
		}
		if !ok && reason == "" {
			reason = "no reason given"
		}
		if ok {
			reason = ""
		}
		return ok, reason, nil
	}
	return false, "", fmt.Errorf("returned %s: %s", typeName(v), want)
}

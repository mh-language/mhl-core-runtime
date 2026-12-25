package interpreter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"

	"github.com/alecthomas/participle/v2/lexer"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/features/memory"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// RunStep evaluates a step's statements against a fresh, step-scoped
// variable environment (Env): nothing declared with `var` here survives
// past this one step invocation, not across steps and not across a
// `--resume` — state that needs to survive that is expected to go through
// `memory` instead, exactly as language-design.md's own examples do
// (`session_mem.get("attempt", 0)` to recover after a resume), *or* through
// pipelineEnv, for state that only needs to survive across steps within
// this one run (see EvalPipelineVars). pipelineEnv may be nil — a pipeline
// with no top-level `var` declarations never allocates one. mem is likewise
// nil for a pipeline with no top-level `mem` declarations; unlike
// pipelineEnv it survives across loop iterations and --resume too — see
// MemContext (memvar.go). file is the .mh path being run, used only to
// prefix a failing statement's error with its position (see
// execStatement's positionedError wrap below).
//
// goctx is the run's Go context (runtime.Runner threads it in via execsvc):
// it governs every blocking call the step makes — an agent subprocess/HTTP
// call, a `cmd.exec`/`git.*`/`http.*` native op, an extension call — so a
// run-level cancel (a server request timeout, an A2A tasks/cancel) aborts
// work already in flight, not just at the next step boundary. nil is
// tolerated (goctxOf normalizes it to context.Background()), which is what
// the direct-call interpreter tests and RunTests pass.
//
// pipelineName is the declaration the step belongs to (runtime.Pipeline.Decl):
// one program may hold several pipelines with same-named steps — two workflows
// sharing a flow's step names, a workflow and the flow its alias targets — so
// a step is looked up within that declaration, never just by name. "" falls
// back to the first pipeline declaring stepName.
func RunStep(goctx context.Context, prog *ast.Program, pipelineName, stepName, file string, out io.Writer, store *memory.KVStore, jsonStore *memory.JSONStore, pipelineEnv Env, mem *MemContext, cctx *ContextView, spawnSem *SpawnSem) (err error) {
	step, owner := findStep(prog, pipelineName, stepName)
	if step == nil {
		// An `entry route` runs as the run's first stage, under its own name.
		if r := findWorkflowRoute(prog, pipelineName, stepName); r != nil && r.Entry {
			ctx := &evalCtx{prog: prog, pipelineName: pipelineName, store: store, jsonStore: jsonStore, out: out, env: Env{}, pipelineEnv: pipelineEnv, mem: mem.Bind(pipelineEnv), cctx: cctx, file: file, goctx: goctx, aliasTypes: aliasTypesFor(prog), prompts: rootPrompts(goctx), constNames: pipelineConstNames(prog, pipelineName)}
			return execEntryRoute(ctx, r)
		}
		return fmt.Errorf("pipeline step %q not found", stepName)
	}

	consts := pipelineConstNames(prog, owner)
	if param := mergeParamOf(prog, owner, stepName); param != "" {
		// A merge's branches object is a snapshot: read-only, like an input.
		consts = maps.Clone(consts)
		if consts == nil {
			consts = map[string]bool{}
		}
		consts[param] = true
	}
	ctx := &evalCtx{prog: prog, pipelineName: owner, store: store, jsonStore: jsonStore, out: out, env: Env{}, pipelineEnv: pipelineEnv, mem: mem.Bind(pipelineEnv), cctx: cctx, file: file, goctx: goctx, aliasTypes: aliasTypesFor(prog), prompts: rootPrompts(goctx), constNames: consts,
		gates: &gateState{step: stepName, answer: gateAnswerFrom(goctx, stepName)}}
	// A non-nil spawnSem enables `spawn`/`wait` for this step and confines
	// them to it: drainAtStepEnd joins whatever the step body left running,
	// so no spawned goroutine ever outlives the step (and no handle is live
	// across a checkpoint boundary). On a genuine step failure it cancels
	// those stragglers first rather than blocking on work the step will
	// never consume; a normal finish (including `return`/`break`/`goto`)
	// lets them run to completion.
	if spawnSem != nil {
		ctx.spawns = &spawnRegistry{sem: spawnSem}
		defer func() {
			ctx.spawns.drainAtStepEnd(out, err != nil && !isControlSignal(err))
		}()
	}
	err = execBlock(ctx, step.Body)
	var sig *returnSignal
	if errors.As(err, &sig) {
		// A bare `return` inside a step just exits it early — steps don't
		// produce a value in this runtime, so sig.value (if any) is
		// discarded; this is not an error.
		return nil
	}
	return err
}

// findStep returns the step named stepName declared by pipelineName (any
// pipeline when "") and the name of the pipeline that declares it.
func findStep(prog *ast.Program, pipelineName, stepName string) (*ast.Step, string) {
	for _, decl := range prog.Decls {
		if decl.Pipeline == nil || (pipelineName != "" && decl.Pipeline.Name != pipelineName) {
			continue
		}
		for _, member := range decl.Pipeline.Body {
			if member.Step != nil && member.Step.Name == stepName {
				return member.Step, decl.Pipeline.Name
			}
			if member.Parallel != nil {
				for _, s := range member.Parallel.Steps {
					if s.Name == stepName {
						return s, decl.Pipeline.Name
					}
				}
				// A group's merge runs as the step "<group>.merge".
				if m := member.Parallel.MergeStep(); m != nil && m.Name == stepName {
					return m, decl.Pipeline.Name
				}
			}
		}
	}
	return nil, ""
}

// EvalGroupVars evaluates parallel group's own `var` initializers
// (ast.ParallelGroup.Vars), in order, into pipelineEnv — the run's vars —
// as the group starts; runtime.Runner removes them when it ends (wired as
// runtime.Pipeline.GroupVarsInit). An initializer sees the workflow's inputs,
// vars and mem, and the group's earlier vars. goctx governs any blocking call
// it makes, as in RunStep.
func EvalGroupVars(goctx context.Context, prog *ast.Program, pipelineName, group, file string, out io.Writer, store *memory.KVStore, jsonStore *memory.JSONStore, pipelineEnv Env, mem *MemContext, cctx *ContextView) error {
	var pg *ast.ParallelGroup
	for _, decl := range prog.Decls {
		if decl.Pipeline == nil || decl.Pipeline.Name != pipelineName {
			continue
		}
		for _, m := range decl.Pipeline.Body {
			if m.Parallel != nil && m.Parallel.Name == group {
				pg = m.Parallel
			}
		}
	}
	if pg == nil {
		return fmt.Errorf("parallel group %q not found in %s", group, pipelineName)
	}
	ctx := &evalCtx{prog: prog, pipelineName: pipelineName, store: store, jsonStore: jsonStore, out: out, env: Env{}, pipelineEnv: pipelineEnv, mem: mem.Bind(pipelineEnv), cctx: cctx, file: file, goctx: goctx, aliasTypes: aliasTypesFor(prog), prompts: rootPrompts(goctx), constNames: pipelineConstNames(prog, pipelineName)}
	for _, v := range pg.Vars {
		val, err := evalExpr(ctx, v.Decl.Value)
		if err != nil {
			return fmt.Errorf("var %q: %w", v.Decl.Name, err)
		}
		if err := refuseClient(val); err != nil {
			return fmt.Errorf("var %q: %w", v.Decl.Name, err)
		}
		pipelineEnv[v.Decl.Name] = val
	}
	return nil
}

// mergeParamOf is the branches parameter of the merge stepName runs (a
// "<group>.merge" step of pipelineName), "" when stepName is not a merge.
func mergeParamOf(prog *ast.Program, pipelineName, stepName string) string {
	group, ok := strings.CutSuffix(stepName, ast.MergeStepSuffix)
	if !ok {
		return ""
	}
	for _, decl := range prog.Decls {
		if decl.Pipeline == nil || decl.Pipeline.Name != pipelineName {
			continue
		}
		for _, m := range decl.Pipeline.Body {
			if m.Parallel != nil && m.Parallel.Name == group && m.Parallel.Merge != nil {
				return m.Parallel.Merge.Param
			}
		}
	}
	return ""
}

// EvalPipelineVars evaluates pipelineName's top-level `var` declarations
// once, in declaration order (each one's expression can reference an
// earlier one, same as sequential `var`s in a step body), into a fresh Env.
// The result is meant to be threaded into every RunStep call of one
// runtime.Runner.Run() execution — see runtime.InitFunc — so a plain
// assignment in one step is visible to the next; it resets to these
// initial values again the next time Run() executes the pipeline (e.g. the
// next loop iteration), since that calls this fresh rather than reusing
// the prior run's map. A pipeline with no `var` declarations returns an
// empty, non-nil Env — not an error. cctx (may be nil) is visible to a
// var's initializer expression, so `var id = context.session_id` works.
func EvalPipelineVars(prog *ast.Program, pipelineName, file string, out io.Writer, store *memory.KVStore, jsonStore *memory.JSONStore, cctx *ContextView) (Env, error) {
	var pipeline *ast.Pipeline
	for _, decl := range prog.Decls {
		if decl.Pipeline != nil && decl.Pipeline.Name == pipelineName {
			pipeline = decl.Pipeline
			break
		}
	}
	if pipeline == nil {
		return nil, fmt.Errorf("pipeline %q not found", pipelineName)
	}

	env := Env{}
	ctx := &evalCtx{prog: prog, store: store, jsonStore: jsonStore, out: out, env: env, cctx: cctx, file: file, aliasTypes: aliasTypesFor(prog), prompts: rootPrompts(nil)}
	for _, member := range pipeline.Body {
		switch {
		case member.Const != nil:
			v, err := evalExpr(ctx, member.Const.Value)
			if err != nil {
				return nil, err
			}
			env[member.Const.Name] = v
		case member.Var != nil:
			v, err := evalExpr(ctx, member.Var.Value)
			if err != nil {
				return nil, err
			}
			env[member.Var.Name] = v
		case member.Input != nil && member.Input.Default != nil:
			// Seeds the input's default so a step can read it even when the
			// caller omitted it. execsvc re-injects every caller-supplied
			// input on top of this env right after (once per step, so a
			// resume sees it too), which is what makes a supplied value
			// always win over the default rather than the other way around.
			v, err := evalExpr(ctx, member.Input.Default)
			if err != nil {
				return nil, fmt.Errorf("input %q default: %w", member.Input.Name, err)
			}
			env[member.Input.Name] = v
		}
	}
	for name, v := range env {
		if err := refuseClient(v); err != nil {
			return nil, fmt.Errorf("%q: %w", name, err)
		}
	}
	return env, nil
}

// pipelineConstNames is the set of names a pipeline binds with a top-level
// `const` — seeded into every step's evalCtx so execAssign refuses to
// reassign one. A typed signature's param (`workflow X(req: T)`) is in the
// set too: it is read-only, since the runtime rebinds it from the run's
// inputs before every step (runtime.Pipeline.BindInputs) and a write would
// silently vanish at the next one — and so is every declared `input`.
// readOnlyInputKind words the refusal.
func pipelineConstNames(prog *ast.Program, pipelineName string) map[string]bool {
	for _, decl := range prog.Decls {
		if decl.Pipeline == nil || decl.Pipeline.Name != pipelineName {
			continue
		}
		out := map[string]bool{}
		for _, m := range decl.Pipeline.Body {
			if m.Const != nil {
				out[m.Const.Name] = true
			}
			// Inputs are read-only: they are what the caller passed, rebound
			// before every step, so a write could only ever be silently
			// undone by the next step. Mutable state belongs in a `var`.
			if m.Input != nil {
				out[m.Input.Name] = true
			}
		}
		if decl.Pipeline.Param != nil {
			out[decl.Pipeline.Param.Name] = true
		}
		return out
	}
	return nil
}

// returnSignal is not a real error: it's how a `return` statement's
// control-flow unwinds up through execBlock/execIf/execWhile/execTry
// (which already just propagate any non-nil error immediately) to whoever
// is waiting for it — evalToolCall for a tool method's block body, or
// RunStep for a bare `return` inside a step. It's never shown to a user;
// see execTry for the one place that must NOT treat it like a genuine
// error (a return must skip catch but still run finally).
type returnSignal struct{ value any }

func (r *returnSignal) Error() string { return "return" }

// breakSignal and gotoSignal are the same kind of not-a-real-error control
// flow returnSignal already is, for the two statements pipeline.go added
// alongside it. Both are meant to reach all the way out of RunStep (unlike
// returnSignal, which RunStep itself swallows) — cli.go's exec closure is
// what inspects them, via IsBreak/IsGoto below, and translates each into the
// runtime package's own BreakSignal/GotoSignal for Runner.Run to act on;
// interpreter and runtime stay independent of each other's types the same
// way they already are everywhere else (see internal/engine/runtime's
// package doc).
type breakSignal struct{ reason any }

func (b *breakSignal) Error() string { return "break" }

type gotoSignal struct{ target string }

func (g *gotoSignal) Error() string { return "goto " + g.target }

// pauseSignal is the control signal a `pause(...)` builtin call raises: it
// unwinds out of RunStep exactly like breakSignal (never swallowed by
// try/catch), but cli.go's exec closure translates it into a
// runtime.PauseSignal, which suspends the run — not a failure, not a
// completion — leaving its checkpoint in place so a `run/resume` (or
// `mhl run --resume`) re-enters the step that paused. The reason value is
// carried into the run's status for the caller / human operator.
type pauseSignal struct {
	reason any
	// gate is set for a typed pause, `pause(reason, decision: T)` (gate.go).
	gate *runtime.Gate
}

func pauseSignalOf(err error) *pauseSignal {
	var sig *pauseSignal
	if errors.As(err, &sig) {
		return sig
	}
	return nil
}

func (p *pauseSignal) Error() string { return "pause" }

// completeSignal is the control signal a `complete()` builtin call raises:
// it unwinds out of RunStep exactly like pauseSignal/breakSignal (never
// swallowed by try/catch, never caught the way returnSignal is), but
// execsvc's exec closure translates it into a runtime.CompleteSignal, which
// Runner.Run treats exactly like walking off the end of the merged step
// list — the run ends in the normal "completed" state, checkpoint cleared,
// right there, regardless of what step (if any) comes after this one
// physically. It exists specifically so a convergence/terminal step never
// has to rely on being the last item in a `partial` pipeline's merged
// order — see ast.Pipeline.Partial's doc comment and the FALLTHROUGH ACROSS
// FRAGMENTS note in docs/site/Docs-Reference.dc.html for the production
// incident this was added to prevent for good, not just flag via lint.
// Deliberately takes no payload — unlike pause/break, "completed" is the
// ordinary, unremarkable outcome, and the run's own vars already carry
// whatever the caller needs to know.
type completeSignal struct{}

func (c *completeSignal) Error() string { return "complete" }

// isControlSignal reports whether err is one of the not-a-real-error
// control-flow signals (return/break/goto/pause/complete) rather than a
// genuine failure — the shared check execStatement (skip the
// positionedError wrap) and execTry (skip Catch, still run Finally) both
// need.
func isControlSignal(err error) bool {
	var retSig *returnSignal
	var brkSig *breakSignal
	var gtSig *gotoSignal
	var pauseSig *pauseSignal
	var completeSig *completeSignal
	return errors.As(err, &retSig) || errors.As(err, &brkSig) || errors.As(err, &gtSig) || errors.As(err, &pauseSig) || errors.As(err, &completeSig)
}

// IsBreak reports whether err (as returned by RunStep) came from a `break`
// statement, and the value its optional reason expression evaluated to (nil
// when break carried none).
func IsBreak(err error) (reason any, ok bool) {
	var sig *breakSignal
	if errors.As(err, &sig) {
		return sig.reason, true
	}
	return nil, false
}

// IsGoto reports whether err (as returned by RunStep) came from a `goto
// Target` statement, and that target step's name.
func IsGoto(err error) (target string, ok bool) {
	var sig *gotoSignal
	if errors.As(err, &sig) {
		return sig.target, true
	}
	return "", false
}

// IsPause reports whether err (as returned by RunStep) came from a
// `pause(...)` builtin call, and the value its optional reason argument
// evaluated to (nil when it carried none).
func IsPause(err error) (reason any, ok bool) {
	var sig *pauseSignal
	if errors.As(err, &sig) {
		return sig.reason, true
	}
	return nil, false
}

// IsComplete reports whether err (as returned by RunStep) came from a
// `complete()` builtin call.
func IsComplete(err error) bool {
	var sig *completeSignal
	return errors.As(err, &sig)
}

// maxLoopIterations caps how many times a `while` loop's body may run, so a
// pipeline bug (a condition that never turns false) fails with a clear error
// instead of hanging `mhl run` forever. Mirrors the existing maxValueDepth
// safety-cap convention (eval.go).
const maxLoopIterations = 10_000

// execBlock runs a list of statements in order against ctx's environment,
// stopping at the first error. All six Statement shapes the grammar allows
// (internal/lang/ast/pipeline.go) are handled here.
func execBlock(ctx *evalCtx, statements []*ast.Statement) error {
	for _, statement := range statements {
		if err := execStatement(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

// positionedError decorates a runtime error with the file:line:column of
// the statement that raised it, mirroring the position lint already
// reports for static errors (internal/lang/lint.Finding). execStatement is
// the single wrap point: nested statements (an if/while/try body, a
// closure's or tool method's block) wrap first as their own error
// propagates outward, and the errors.As guard below stops each enclosing
// execStatement from re-wrapping (and overwriting) that innermost, most
// relevant position.
type positionedError struct {
	file string
	pos  lexer.Position
	err  error
}

func (e *positionedError) Error() string {
	return fmt.Sprintf("%s:%d:%d: %s", e.file, e.pos.Line, e.pos.Column, e.err)
}

func (e *positionedError) Unwrap() error { return e.err }

// errorMessage returns err's message with any positionedError prefix
// stripped, for binding to `catch (e)`. A caught error is meant to hold
// the same plain diagnostic text pipeline logic matches against (e.g. `if
// (e == "not found")`), not the file:line:column prefix that's only useful
// once an error becomes fatal and reaches RunStep's caller uncaught.
func errorMessage(err error) string {
	var posErr *positionedError
	if errors.As(err, &posErr) {
		return posErr.err.Error()
	}
	return err.Error()
}

func execStatement(ctx *evalCtx, statement *ast.Statement) error {
	err := execStatementBody(ctx, statement)
	if err == nil {
		return nil
	}
	if isControlSignal(err) {
		return err
	}
	var posErr *positionedError
	if errors.As(err, &posErr) {
		return err
	}
	return &positionedError{file: ctx.file, pos: statement.Pos, err: err}
}

func execStatementBody(ctx *evalCtx, statement *ast.Statement) error {
	switch {
	case statement.Const != nil:
		v, err := evalExpr(ctx, statement.Const.Value)
		if err != nil {
			return err
		}
		ctx.env[statement.Const.Name] = v
		if ctx.constNames == nil {
			ctx.constNames = map[string]bool{}
		}
		ctx.constNames[statement.Const.Name] = true
		return nil
	case statement.Var != nil:
		if ctx.constNames[statement.Var.Name] {
			switch readOnlyInputKind(ctx, statement.Var.Name) {
			case "param":
				return fmt.Errorf("%q is the typed parameter of %s and can't be redeclared", statement.Var.Name, ctx.pipelineName)
			case "input":
				return fmt.Errorf("%q is an input of %s and can't be redeclared", statement.Var.Name, ctx.pipelineName)
			}
			return fmt.Errorf("%q is already declared as a constant", statement.Var.Name)
		}
		v, err := evalExpr(ctx, statement.Var.Value)
		if err != nil {
			return err
		}
		ctx.env[statement.Var.Name] = v
		return nil
	case statement.Return != nil:
		var v any
		if statement.Return.Value != nil {
			var err error
			v, err = evalExpr(ctx, statement.Return.Value)
			if err != nil {
				return err
			}
		}
		return &returnSignal{value: v}
	case statement.Break != nil:
		var reason any
		if statement.Break.Reason != nil {
			var err error
			reason, err = evalExpr(ctx, statement.Break.Reason)
			if err != nil {
				return err
			}
			if err := refuseClient(reason); err != nil {
				return fmt.Errorf("break: %w", err)
			}
		}
		return &breakSignal{reason: reason}
	case statement.Goto != nil:
		if statement.Goto.Called {
			return execGotoRoute(ctx, statement.Goto)
		}
		return &gotoSignal{target: statement.Goto.Target}
	case statement.GotoMatch != nil:
		return execGotoMatch(ctx, statement.GotoMatch)
	case statement.Spawn != nil:
		return execSpawn(ctx, statement.Spawn)
	case statement.Wait != nil:
		return execWait(ctx, statement.Wait)
	case statement.Assign != nil:
		return execAssign(ctx, statement.Assign)
	case statement.If != nil:
		return execIf(ctx, statement.If)
	case statement.While != nil:
		return execWhile(ctx, statement.While)
	case statement.ForIn != nil:
		return execForIn(ctx, statement.ForIn)
	case statement.Try != nil:
		return execTry(ctx, statement.Try)
	case statement.Expr != nil:
		return execExprStatement(ctx, statement.Expr.Expr)
	}
	return nil
}

// execExprStatement evaluates a bare expression statement for its side
// effect, discarding the value. log(...) is recognized inside the general
// expression evaluator itself now (evalPostfix/evalLogCall in eval.go), not
// specially here — that's what lets it appear anywhere an expression can,
// including a `tool` method body, not just as a top-level statement.
//
// When ctx.assertions is set (running a `describe` block's body, see
// test.go), a bare call to a builtin assertion function is recognized here
// first and recorded rather than evaluated as an ordinary expression — this
// is what lets an assertion appear nested inside if/while/for-in without
// any dedicated grammar or a parallel statement-execution path: it's the
// exact same execBlock/execIf/execWhile/execForIn (below) a pipeline step
// uses, just with this one interception point.
func execExprStatement(ctx *evalCtx, expr *ast.Expr) error {
	if ctx.assertions != nil {
		if name, call, ok := assertionCall(expr); ok {
			result, err := evalAssertionCall(ctx, name, call)
			if err != nil {
				return err
			}
			*ctx.assertions = append(*ctx.assertions, result)
			return nil
		}
	}
	if assign := appendSugar(ctx, expr); assign != nil {
		return execAssign(ctx, assign)
	}
	_, err := evalExpr(ctx, expr)
	return err
}

// appendSugar reads a bare `recv.append(x)` statement as `recv =
// recv.append(x)`. Values never alias, so append returns a new array and the
// statement on its own would change nothing; written as a statement, the
// intent can only be to grow recv. It applies when recv is an assignable
// target (ast.AssignTarget: `name`, `self.name`, `base.name`, each with any
// `.field`/`[i]` chain — `self.gen.valid`) naming a variable — a step var, a
// pipeline input/var/mem — so a declaration with its own append (a `memory`
// log) is still called as before. nil otherwise. Writing to a const or an
// input this way fails like any assignment.
func appendSugar(ctx *evalCtx, expr *ast.Expr) *ast.AssignStmt {
	pf := ast.BarePostfix(expr)
	if pf == nil || pf.Primary == nil || len(pf.WithTail) > 0 || len(pf.Ops) < 2 {
		return nil
	}
	call, method := pf.Ops[len(pf.Ops)-1], pf.Ops[len(pf.Ops)-2]
	if call.Call == nil || method.Member != "append" || method.Optional {
		return nil
	}
	recv := &ast.Postfix{Primary: pf.Primary, Ops: pf.Ops[:len(pf.Ops)-2]}
	name, self, _, ok := assignTarget(ctx, recv)
	if !ok {
		return nil
	}
	_, inEnv := ctx.env[name]
	_, inPipeline := ctx.pipelineEnv[name]
	switch {
	case self && ctx.pipelineName != "" && (inPipeline || isMemVar(ctx, name)):
	case !self && (inEnv || inPipeline || isMemVar(ctx, name)):
	case !self && ctx.constNames[name]:
		// A const or input: let execAssign refuse it, rather than a silent no-op.
	default:
		return nil
	}
	return &ast.AssignStmt{Target: recv, Op: "=", Value: expr}
}

// assignTarget is ast.AssignTarget resolved against ctx's scope: where a
// variable named `base` is bound, `base.x` is a field of that variable, as
// on the read side (isBaseRef), not the pipeline's own x.
func assignTarget(ctx *evalCtx, p *ast.Postfix) (name string, self bool, path []*ast.Trailer, ok bool) {
	name, self, path, ok = ast.AssignTarget(p)
	if ok && self && p.Primary.Ident == "base" && !isBaseRef(ctx, "base") {
		return "base", false, p.Ops, true
	}
	return name, self, path, ok
}

// execAssign handles `target = expr` and `target += expr`. The target
// (ast.AssignTarget) names a variable — a step var, or a pipeline
// input/var/mem written bare or as `self.name`/`base.name` — optionally
// followed by a chain of `.field` and `[index]` trailers: `x`,
// `self.spec.attempts`, `matrix[i][j]`, `cfg.models[0].name`. An index is
// an integer into an array or a runtime-computed string key into an
// object; a `.field` is a key spelled in the source. A call, slice or
// optional (`?.`) trailer in the target fails closed with a clear error
// rather than silently no-oping. Assigning to a name never declared with
// `var` is also an error: it never implicitly declares, consistent with
// the rest of the interpreter's fail-closed philosophy.
//
// A write through a chain changes the stored array/object in place
// (writePath) rather than rebuilding it: what ctx.env / ctx.pipelineEnv
// holds is the variable's own structure — every read hands out a copy
// (evalPostfix's value.DeepCopy), so no other name can observe it — and
// changing it in place is what makes `self.spec.attempts = n` or
// `matrix[i][j] = v` reach the variable, with no reassignment at each
// level of the chain.
//
// A name declared with the step's own `var` always wins over a
// same-named pipeline variable (env is checked before pipelineEnv,
// exactly like the read side in evalPrimary) — this is what a step's
// `var` shadowing a pipeline var would mean, though in practice a step
// author has no reason to pick the same name on purpose.
func execAssign(ctx *evalCtx, assign *ast.AssignStmt) error {
	name, self, path, ok := assignTarget(ctx, assign.Target)
	if !ok {
		return errors.New(ast.NotAssignable)
	}
	if ctx.constNames[name] {
		switch readOnlyInputKind(ctx, name) {
		case "param":
			return fmt.Errorf("cannot assign to %q: the typed parameter of %s is read-only (copy it into a var to change it)", name, ctx.pipelineName)
		case "input":
			return fmt.Errorf("cannot assign to input %q of %s: inputs are read-only (copy it into a var to change it)", name, ctx.pipelineName)
		}
		return fmt.Errorf("cannot assign to constant %q", name)
	}
	var target Env
	shared := self
	if self {
		// `self.name = value` — see evalSelfPipelineRef's doc comment for
		// why this bypasses step-local shadowing on purpose.
		if ctx.pipelineName == "" {
			return fmt.Errorf("self.%s: self.<name> is only valid inside a pipeline/workflow step, assigning a declared input, var, or mem", name)
		}
		if _, declared := ctx.pipelineEnv[name]; declared {
			target = ctx.pipelineEnv
		} else if isMemVar(ctx, name) {
			return execMemAssign(ctx, name, path, assign)
		} else if isContextRef(ctx, name) {
			return fmt.Errorf("cannot assign to %q: the pipeline's context is read-only", name)
		} else {
			return fmt.Errorf("self.%s: not a declared input, var, or mem of this pipeline", name)
		}
	} else {
		target = ctx.env
		if _, declared := target[name]; !declared {
			if _, declared = ctx.pipelineEnv[name]; !declared {
				if isMemVar(ctx, name) {
					return execMemAssign(ctx, name, path, assign)
				}
				if isContextRef(ctx, name) {
					return fmt.Errorf("cannot assign to %q: the pipeline's context is read-only", name)
				}
				return fmt.Errorf("undefined variable %q", name)
			}
			target = ctx.pipelineEnv
			shared = true
		}
	}
	v, err := evalExpr(ctx, assign.Value)
	if err != nil {
		return err
	}
	if shared {
		// The pipeline's own state outlives the step and is checkpointed.
		if err := refuseClient(v); err != nil {
			return fmt.Errorf("cannot assign to %q: %w", name, err)
		}
	}
	if len(path) == 0 {
		if assign.Op == "+=" {
			if v, err = addValues(target[name], v); err != nil {
				return err
			}
		}
		target[name] = v
		return nil
	}
	if assign.Op == "+=" {
		cur, err := applyTrailers(ctx, target[name], path, 0)
		if err != nil {
			return err
		}
		if v, err = addValues(cur, v); err != nil {
			return err
		}
	}
	return writePath(ctx, target[name], path, v)
}

// writePath stores v at the place path (a non-empty chain of `.field` and
// `[index]` trailers, see ast.AssignTarget) names inside root — the
// variable's own stored structure (execAssign) or a mem container read for
// the write (execMemAssign). Every trailer but the last is walked as a read
// would walk it: a `.field` must exist, an `[index]` must be in range. The
// last one is set: `[index]` through indexWrite, `.field` as that key of an
// object — added when the object has no such key, the same as `obj["key"] =
// v`. A reference object on the way is written through, so every name
// holding it sees the change.
//
// An extension client is refused: root may be, or lead to, an object that
// outlives the step.
func writePath(ctx *evalCtx, root any, path []*ast.Trailer, v any) error {
	if err := refuseClient(v); err != nil {
		return err
	}
	cur := root
	for _, op := range path[:len(path)-1] {
		if op.Index != nil {
			next, err := indexRead(ctx, cur, op.Index, 0)
			if err != nil {
				return err
			}
			cur = next
			continue
		}
		obj, ok := unref(cur).(map[string]any)
		if !ok {
			return fmt.Errorf("cannot access field %q on a %s value", op.Member, typeName(unref(cur)))
		}
		next, ok := obj[op.Member]
		if !ok {
			return fmt.Errorf("field %q not found", op.Member)
		}
		cur = next
	}
	last := path[len(path)-1]
	if last.Index != nil {
		return indexWrite(ctx, cur, last.Index, v, 0)
	}
	obj, ok := unref(cur).(map[string]any)
	if !ok {
		return fmt.Errorf("cannot set field %q on a %s value", last.Member, typeName(unref(cur)))
	}
	obj[last.Member] = v
	return nil
}

func execIf(ctx *evalCtx, stmt *ast.IfStmt) error {
	v, err := evalExpr(ctx, stmt.Cond)
	if err != nil {
		return err
	}
	b, ok := v.(bool)
	if !ok {
		return fmt.Errorf("if condition must be a bool, got %s", typeName(v))
	}
	if b {
		return execBlock(ctx, stmt.Then)
	}
	return execBlock(ctx, stmt.Else)
}

func execWhile(ctx *evalCtx, stmt *ast.WhileStmt) error {
	for i := 0; ; i++ {
		if i >= maxLoopIterations {
			return fmt.Errorf("while loop exceeded the maximum of %d iterations", maxLoopIterations)
		}
		v, err := evalExpr(ctx, stmt.Cond)
		if err != nil {
			return err
		}
		b, ok := v.(bool)
		if !ok {
			return fmt.Errorf("while condition must be a bool, got %s", typeName(v))
		}
		if !b {
			return nil
		}
		if err := execBlock(ctx, stmt.Body); err != nil {
			return err
		}
	}
}

// execForIn evaluates Iterable (must be an array) and runs Body once per
// element, binding it to VarName each time — the same maxLoopIterations
// cap execWhile uses guards against a pathologically large array (e.g.
// loaded from disk via a json memory), even though a for-in loop can never
// truly run forever the way a mistyped while condition can.
func execForIn(ctx *evalCtx, stmt *ast.ForInStmt) error {
	v, err := evalExpr(ctx, stmt.Iterable)
	if err != nil {
		return err
	}
	items, ok := v.([]any)
	if !ok {
		return fmt.Errorf("for-in requires an array, got %s", typeName(v))
	}
	if len(items) > maxLoopIterations {
		return fmt.Errorf("for-in exceeded the maximum of %d iterations", maxLoopIterations)
	}
	for _, item := range items {
		ctx.env[stmt.VarName] = item
		if err := execBlock(ctx, stmt.Body); err != nil {
			return err
		}
	}
	return nil
}

// execTry runs Body; on error it binds ErrName (when given) to the error's
// message and runs Catch. Finally always runs afterward — on success, on a
// caught error, or on an error raised inside Catch itself — and if Finally
// itself errors, that error is what propagates, overriding whatever came
// before it.
//
// A `return`, `break` or `goto` inside Body (or Catch) is not a real error —
// it's control flow unwinding past the try — so it skips Catch entirely
// (nothing to "catch") but Finally still runs, same as
// return-inside-try-finally in any language with the construct.
func execTry(ctx *evalCtx, stmt *ast.TryStmt) error {
	result := execBlock(ctx, stmt.Body)
	if result != nil && !isControlSignal(result) {
		if stmt.ErrName != "" {
			ctx.env[stmt.ErrName] = errorMessage(result)
		}
		result = execBlock(ctx, stmt.Catch)
	}
	if len(stmt.Finally) > 0 {
		if err := execBlock(ctx, stmt.Finally); err != nil {
			return err
		}
	}
	return result
}

// readOnlyInputKind reports why name is read-only in the pipeline ctx is
// running a step of: "param" for its typed signature param, "input" for a
// declared input, "" for neither (a plain `const`).
func readOnlyInputKind(ctx *evalCtx, name string) string {
	for _, decl := range ctx.prog.Decls {
		p := decl.Pipeline
		if p == nil || p.Name != ctx.pipelineName {
			continue
		}
		if p.Param != nil && p.Param.Name == name {
			return "param"
		}
		for _, m := range p.Body {
			if m.Input != nil && m.Input.Name == name {
				return "input"
			}
		}
		return ""
	}
	return ""
}

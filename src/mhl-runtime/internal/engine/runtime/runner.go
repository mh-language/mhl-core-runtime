package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/mh-language/mhl-core-runtime/internal/engine/value"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
)

// RunContext carries the accumulated variable/session state across steps. It is
// persisted into and restored from checkpoints. Vars is deliberately
// map[string]any, not map[string]string: cli.go's --input flags only ever
// put strings in here, but InitFunc (below) also stores a pipeline's
// top-level `var` values here, which — like any interpreter.Env — can hold
// numbers, bools, arrays and objects, not just strings.
type RunContext struct {
	Vars map[string]any
	// InstanceID identifies which run of this pipeline is executing. Set
	// from Pipeline.InstanceID when Run allocates ctx — "default" for a plain
	// pipeline (Pipeline.InstanceID is only ever populated by LoopRunner), or
	// a loop's per-run/per-resume id for a `loop pipeline`, recorded in its
	// LoopCheckpoint. (A `mem` value no longer needs it: it lives in Vars,
	// under MemVarPrefix.)
	InstanceID string
	// Branch is true for the context of one branch of a `parallel` group —
	// a copy of the run's Vars that runParallelStage merges back after the
	// barrier — and false for the run's own context.
	Branch bool
	// SessionID is the per-execution id of the directory this run's
	// checkpoints live under (Runner.SessionID / Store.Session). Empty for an
	// unscoped runner. cli.go exposes it to a pipeline's `context:` element as
	// context.session_id.
	SessionID string
	// Out, when non-nil, is the writer this step's output must go to instead
	// of cli.go's exec closure's default — set by runParallelStage to a
	// per-branch buffer so concurrent branch steps never interleave on the
	// real stdout; their buffers are flushed in declared order once the
	// group joins. nil everywhere else (the closure uses its own writer).
	Out io.Writer
}

// StepFunc executes a single step. Returning a plain error aborts the
// pipeline; the last successfully completed step remains checkpointed for a
// later --resume. Returning a *BreakSignal or *GotoSignal instead (see
// signal.go) is not a failure — execsvc's exec closure produces these from
// interpreter.IsBreak/IsGoto — and Run reacts to each differently, per their
// doc comments.
//
// ctx is the run's context.Context: Run checks it at every step boundary and
// aborts the run (without checkpointing further) once it is done, and passes
// it here so a step implementation can thread it into whatever it blocks on.
// A step already in flight is not interrupted — cancellation takes effect
// when it returns.
type StepFunc func(ctx context.Context, step string, rc *RunContext) error

// InitFunc runs once at the very start of a fresh (non-resumed) Run() —
// before its first step — to seed ctx.Vars. cli.go's implementation
// evaluates the pipeline's top-level `var` declarations
// (interpreter.EvalPipelineVars) into it; a pipeline with none of those can
// pass a nil InitFunc, which Run treats as a no-op. On a resumed run,
// init is skipped entirely and ctx.Vars is restored from the checkpoint
// instead (the same "don't recompute what may have moved on" reasoning
// NextStep's doc comment already gives for the step side of resume).
type InitFunc func(ctx *RunContext) error

// RunResult reports which steps actually executed and which were skipped by
// a resume, plus how the run ended when that wasn't by simply completing:
// Broke is true when a step's `break` ended the run early, with BreakReason
// carrying whatever value (if any) it evaluated. Paused is true when a step
// called `pause(...)` — the run is suspended, not finished: its checkpoint is
// left in place so a --resume / run/resume re-enters the pausing step, with
// PauseReason carrying the pause argument. FinalVars is the accumulated
// variable state as it stood when the run finished — set on normal completion
// and on `break` / `pause` alike (each keeps its output), captured before the
// checkpoint is cleared so cli.go can persist it as this session's
// result.json for a later run's `context:` to read; nil only when the run
// failed with an error.
type RunResult struct {
	Executed    []string
	Skipped     []string
	Resumed     bool
	Broke       bool
	BreakReason any
	Paused      bool
	PauseReason any
	// PauseGate is set when the pause is a typed one (Gate): the decision the
	// run now waits for.
	PauseGate *Gate
	// PauseInputs is set when the run paused on entering a named stage
	// whose required inputs were still unbound (InputGate).
	PauseInputs *InputGate
	FinalVars   map[string]any
}

// maxStepVisits caps how many times Run may (re-)enter the same step name,
// so a `goto` cycle with no `break` to escape it (e.g. `goto A` inside step
// A itself) fails with a clear error instead of hanging `mhl run` forever —
// the same safety cap internal/engine/interpreter's maxLoopIterations
// already applies to a runaway `while`.
const maxStepVisits = 10_000

// ErrStepTimeout is the sentinel wrapped in the error Run returns when a step
// (or a `parallel` group) exceeds the duration of its `timeout <dur>` header
// clause. execsvc / the serve adapters test for it with errors.Is to report
// a clean `reason: "step_timeout"` rather than string-matching. The run is
// left resumable exactly as a drain-cancel is: a checkpoint is written when
// checkpointing is enabled (see saveCancelCheckpoint).
var ErrStepTimeout = errors.New("step timeout exceeded")

// ctxDeadlineExceeded reports whether c was cancelled specifically by its own
// deadline elapsing (a step `timeout`), as opposed to a parent cancel.
func ctxDeadlineExceeded(c context.Context) bool {
	return c != nil && errors.Is(c.Err(), context.DeadlineExceeded)
}

// Runner executes a pipeline's steps in order, checkpointing per step when
// the pipeline's checkpoint config is enabled with the per_step strategy.
type Runner struct {
	Store *Store
	// cp is where checkpoints and result.json actually go. It defaults to
	// Store (so the public field stays the source of truth for the built-in
	// path and for tests that read it), and WithStateStore swaps it for an
	// alternative implementation without disturbing Store or Session.
	cp StateStore
	// SessionID is the per-execution id whose directory Store is scoped to
	// (see Store.Session), surfaced on RunContext.SessionID and used by
	// cli.go's `context:` support. Empty for an unscoped runner — the legacy
	// single-file layout, still used by a --resume that fell back to a
	// pre-session checkpoint and by tests that construct a Runner directly.
	SessionID string
	// Out is where a `parallel` group's per-branch captured output is
	// flushed, in declared order, once the group joins — the Runner
	// otherwise never writes step output itself (cli.go's exec closure
	// does). nil is tolerated (output is discarded); a pipeline with no
	// `parallel` group never reaches this path at all.
	Out io.Writer

	// definitionDigest binds checkpoints this runner writes to the program
	// structure they came from (DefinitionDigest). Set via WithDefinition;
	// empty disables the resume-time compatibility check (tests that build a
	// Pipeline literal have no AST to digest).
	definitionDigest string
	// forceResume downgrades a resume-time definition-digest mismatch from an
	// error to a logged warning (the operator asserting the edit is safe).
	forceResume bool
	// resumeFrom, when set, is a named stage a resume re-enters at its first
	// member instead of the checkpoint's NextStep (WithResumeFrom).
	resumeFrom string
	// inputs are the run's caller-supplied inputs (WithInputs), bound into
	// each step's vars by the exec closure: a stage input among them is not
	// missing even before its first step has bound it.
	inputs map[string]any
}

// WithInputs tells the runner which inputs the caller supplied this time
// (a fresh run's, or a resume's `--input`s) — what the exec closure binds
// before every step. Run pauses on entering a named stage only for a
// required input of it that is neither in the run's variables nor among
// these. Returns r for chaining.
func (r *Runner) WithInputs(inputs map[string]any) *Runner {
	r.inputs = inputs
	return r
}

// missingStageInputs is the InputGate entering unit current would stop at:
// the required inputs of its named stage bound neither in vars nor by the
// caller's inputs; nil when there is nothing to wait for.
func (r *Runner) missingStageInputs(p Pipeline, current string, vars map[string]any) *InputGate {
	stage := p.StageOf[current]
	if stage == "" {
		return nil
	}
	var missing []string
	for _, name := range p.MissingStageInputs(stage, vars) {
		if _, ok := r.inputs[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return &InputGate{Step: current, Stage: stage, Inputs: missing}
}

// WithResumeFrom makes a resume re-enter the named stage stage at its first
// member (`mhl run --resume --from <stage>`), redoing the phase, instead of
// continuing at the step the run stopped at. The variables are the
// checkpoint's — the state as of the stop, nothing rolled back — and a gate
// the run was waiting at is dropped: the phase runs again and reaches it
// anew. Run fails when the stage is unknown or there is no checkpoint. ""
// keeps the plain resume. Returns r for chaining.
func (r *Runner) WithResumeFrom(stage string) *Runner {
	r.resumeFrom = stage
	return r
}

// pauseAt suspends the run at unit current — a pause() inside it, or an
// InputGate before it — writing a checkpoint whose NextStep is current, so a
// --resume / run/resume re-enters it. It is written even without per_step:
// a run is always resumable from a pause. g, when current is a `parallel`
// group some of whose branches finished, keeps them for the resume; if they
// cannot be saved, the pause is still written without them (the resume then
// runs the whole group).
func (r *Runner) pauseAt(p Pipeline, current string, completed []string, ctx *RunContext, result *RunResult, pause *PauseSignal, g *groupRun) (*RunResult, error) {
	cp := stopCheckpoint(p, current, completed, ctx, g)
	cp.LastStep = current
	cp.Gate, cp.InputGate = pause.Gate, pause.Inputs
	saveErr := r.save(cp)
	if saveErr != nil && cp.Parallel != nil {
		cp = stopCheckpoint(p, current, completed, ctx, nil)
		cp.LastStep = current
		cp.Gate, cp.InputGate = pause.Gate, pause.Inputs
		saveErr = r.save(cp)
	}
	if saveErr != nil {
		return result, saveErr
	}
	result.Paused, result.PauseReason, result.PauseGate, result.PauseInputs = true, pause.Reason, pause.Gate, pause.Inputs
	result.FinalVars = copyVars(ctx.Vars)
	return result, nil
}

// Checkpoint returns the checkpoint a resume of pipeline would continue
// from (found false when there is none), without running anything — how a
// caller checks what a suspended run waits for (its Gate) up front.
func (r *Runner) Checkpoint(pipeline string) (*Checkpoint, bool, error) {
	return r.checkpoints().Load(pipeline)
}

// NewRunner returns a Runner backed by a Store rooted at root. It is
// unscoped — call Session to isolate one execution's checkpoints.
func NewRunner(root string) *Runner {
	s := NewStore(root)
	return &Runner{Store: s, cp: s}
}

// Session returns a copy of r whose Store writes under a per-execution
// directory named id, so two concurrent runs of the same pipeline never
// clobber each other's checkpoint. An empty id returns an unscoped runner.
func (r *Runner) Session(id string) *Runner {
	s := r.Store.Session(id)
	return &Runner{Store: s, cp: s, SessionID: id, Out: r.Out, definitionDigest: r.definitionDigest, forceResume: r.forceResume, resumeFrom: r.resumeFrom}
}

// WithStateStore routes this runner's checkpoint and result persistence
// through cp instead of the built-in file Store. The serve layer uses it
// (Phase 3) to back a fleet of concurrent runs with an external store; cp is
// expected to already be scoped to this run. Returns r for chaining.
func (r *Runner) WithStateStore(cp StateStore) *Runner {
	r.cp = cp
	return r
}

// WithDefinition records the digest of the program this run is executing, so
// every checkpoint written carries it and a later --resume refuses a
// checkpoint written for a structurally different definition. An empty digest
// is a no-op (the check is skipped). Returns r for chaining.
func (r *Runner) WithDefinition(digest string) *Runner {
	r.definitionDigest = digest
	return r
}

// WithForceResume makes a resume-time definition-digest mismatch a logged
// warning instead of a hard error. It does not affect an incompatible state
// schema. Returns r for chaining.
func (r *Runner) WithForceResume(force bool) *Runner {
	r.forceResume = force
	return r
}

// save stamps version/digest provenance onto cp and persists it. Every
// checkpoint the Runner writes goes through here. A pipeline variable that
// cannot be JSON round-tripped (a closure, a handle) fails the save rather
// than being silently persisted as `{}`.
func (r *Runner) save(cp *Checkpoint) error {
	if err := CheckpointableVars(cp.Variables); err != nil {
		return err
	}
	if cp.Parallel != nil {
		for step, vars := range cp.Parallel.Done {
			if err := CheckpointableVars(vars); err != nil {
				return fmt.Errorf("parallel step %q: %w", step, err)
			}
		}
	}
	cp.DefinitionDigest = r.definitionDigest
	cp.RuntimeVersion = Version
	cp.StateSchema = StateSchemaVersion
	return r.checkpoints().Save(cp)
}

// checkpoints returns the StateStore this runner persists through — cp when
// set (always, once constructed via NewRunner/Session), else the file Store.
func (r *Runner) checkpoints() StateStore {
	if r.cp != nil {
		return r.cp
	}
	return r.Store
}

// Run executes the pipeline, starting at its first declared step and then
// following each step's outcome: normal completion advances to the next
// declared step (Pipeline.stepAfter); a *GotoSignal redirects to any named
// step, forward or backward; a *BreakSignal ends the run early (a clean stop
// that still returns RunResult.FinalVars). When
// resume is true and a valid checkpoint exists, execution starts at the
// checkpoint's NextStep instead of the first step, and the
// already-completed steps are neither re-executed nor reported as executed
// (RF-6, QR-3, AC-7). On full completion the checkpoint is cleared (RF-5,
// AC-6); on break, it is left in place — see BreakSignal's doc comment.
//
// init (may be nil) seeds ctx.Vars before the first step of a *fresh* run
// only — a resumed run restores ctx.Vars from the checkpoint instead, the
// same way it restores current from NextStep rather than recomputing
// either from scratch. Called once per Run() invocation, so pipeline-level
// state resets every time Run() is called anew — once per loop iteration
// when LoopRunner drives it (loop.go), or once for a plain, non-looped
// pipeline.
func (r *Runner) Run(runCtx context.Context, p Pipeline, init InitFunc, exec StepFunc, resume bool) (*RunResult, error) {
	if runCtx == nil {
		runCtx = context.Background()
	}
	result := &RunResult{}
	// Opportunistic housekeeping: drop long-abandoned session directories
	// left by runs that were hard-killed and never resumed. Best-effort and
	// bounded (see PruneExpired) so it never slows a run down noticeably.
	if r.SessionID != "" && r.Store != nil {
		_ = PruneExpired(r.Store.base)
	}
	instanceID := p.InstanceID
	if instanceID == "" {
		instanceID = "default"
	}
	ctx := &RunContext{Vars: map[string]any{}, InstanceID: instanceID, SessionID: r.SessionID, Out: r.Out}

	// PipelineFromAST fills Stages, but a Pipeline built as a literal (tests,
	// and any caller that only sets Steps) may not — derive one singleton
	// stage per step so the stage walk below is the single code path.
	if len(p.Stages) == 0 {
		p.Stages = make([]Stage, len(p.Steps))
		for i, s := range p.Steps {
			p.Stages[i] = Stage{Name: s, Steps: []string{s}}
		}
	}

	perStep := p.Checkpoint.Enabled && p.Checkpoint.Strategy == "per_step"

	first, ok := p.firstStage()
	current := first.Name
	resumedFromCheckpoint := false
	// pending is a parallel group's progress the checkpoint resumes inside
	// of, handed to that group when the run enters it — the first unit run.
	var pending *ParallelProgress
	if resume && p.Checkpoint.Enabled {
		cp, found, err := r.checkpoints().Load(p.Name)
		if err != nil {
			return result, err
		}
		if r.resumeFrom != "" && !found {
			return result, fmt.Errorf("runtime: no stopped run of %q to resume from stage %q", p.Name, r.resumeFrom)
		}
		if found {
			if err := cp.CompatibleWith(r.definitionDigest); err != nil {
				if r.forceResume && errors.Is(err, ErrCheckpointDefinitionMismatch) {
					if r.Out != nil {
						fmt.Fprintf(r.Out, "warning: resuming across a changed pipeline definition (--force): %v\n", err)
					}
				} else {
					return result, err
				}
			}
			entry := ""
			if r.resumeFrom != "" {
				var known bool
				if entry, known = p.StageEntry[r.resumeFrom]; !known {
					return result, fmt.Errorf("runtime: %q has no stage %q", p.Name, r.resumeFrom)
				}
			}
			if cp.NextStep == "" && entry == "" {
				// The prior run had already reached its final step.
				return result, nil
			}
			current, ok = cp.NextStep, true
			if entry != "" {
				current = entry
			}
			if cp.Variables != nil {
				ctx.Vars = cp.Variables
			}
			pending = resumeProgress(p, cp, entry, ctx.Vars)
			result.Resumed = true
			result.Skipped = append([]string{}, cp.CompletedSteps...)
			if entry != "" {
				// The stage's own steps run again: they are not skipped.
				result.Skipped = result.Skipped[:0]
				for _, s := range cp.CompletedSteps {
					if p.StageOf[s] != r.resumeFrom {
						result.Skipped = append(result.Skipped, s)
					}
				}
			}
			resumedFromCheckpoint = true
		}
	}
	if !resumedFromCheckpoint && init != nil {
		if err := init(ctx); err != nil {
			return result, err
		}
	}

	visits := map[string]int{}
	for ok {
		// The group a resume continues inside of, when this is it: its
		// finished branches are restored rather than run.
		g := &groupRun{}
		if pending != nil && pending.Group == current {
			g.resume, pending = pending, nil
		}
		if err := runCtx.Err(); err != nil {
			if !perStep && p.Checkpoint.Enabled {
				r.saveStop(p, false, current, result.Executed, ctx, g.unentered())
			}
			return result, &StepError{Pipeline: p.Name, Step: current, Kind: "cancelled", Err: fmt.Errorf("run cancelled before this step: %w", err)}
		}
		visits[current]++
		if visits[current] > maxStepVisits {
			return result, &StepError{Pipeline: p.Name, Step: current, Kind: "max_step_visits", Err: fmt.Errorf("step %q revisited more than %d times (a goto cycle with no break?)", current, maxStepVisits)}
		}

		stage, found := p.stageByName(current)
		if !found {
			return result, fmt.Errorf("runtime: pipeline %q has no step or parallel group %q", p.Name, current)
		}

		// A named stage asks for its own inputs on entry: with one still
		// unbound, suspend before the unit runs at all, exactly where a
		// pause() would land — a resume supplying them re-enters it.
		if gate := r.missingStageInputs(p, current, ctx.Vars); gate != nil {
			return r.pauseAt(p, current, result.Executed, ctx, result, &PauseSignal{Reason: gate.reason(), Inputs: gate}, g.unentered())
		}

		before := len(result.Executed)
		err, timedOut := r.execStage(runCtx, p, stage, ctx, exec, g)
		result.Executed = append(result.Executed, g.ran(stage.Steps)...)
		result.Skipped = append(result.Skipped, g.restored...)
		// The units finished before this one, which re-runs on a resume.
		completedBefore := result.Executed[:before]

		var brk *BreakSignal
		var gt *GotoSignal
		var pause *PauseSignal
		var complete *CompleteSignal
		switch {
		case errors.As(err, &complete):
			// A `complete()` call ends the run in the normal "completed"
			// state right here — exactly what happens below when current
			// has no successor, just reached explicitly instead of by
			// physical position. Falling out of the loop (ok = false)
			// reaches that exact same tail: FinalVars captured, checkpoint
			// cleared if enabled, (result, nil) returned. This is the
			// primitive that removes the reliance on "the terminal step
			// must be physically last" a `partial` pipeline's merged
			// order otherwise imposes — see CompleteSignal's doc comment.
			ok = false

		case errors.As(err, &pause):
			// Suspend: write a checkpoint whose NextStep is *this* step, so a
			// --resume / run/resume re-enters it (with any merged arguments) —
			// the human-in-the-loop landing point. Always write it, even
			// without per_step, so the run is always resumable from a pause.
			// A pause in one branch of a group keeps its finished siblings.
			return r.pauseAt(p, current, completedBefore, ctx, result, pause, g)

		case errors.As(err, &brk):
			if perStep {
				cp := &Checkpoint{
					Pipeline:       p.Name,
					LastStep:       current,
					NextStep:       "",
					CompletedSteps: append([]string{}, result.Executed...),
					Variables:      copyVars(ctx.Vars),
					TTLSeconds:     int64(p.Checkpoint.TTL.Seconds()),
				}
				if saveErr := r.save(cp); saveErr != nil {
					return result, saveErr
				}
			}
			result.Broke, result.BreakReason = true, brk.Reason
			// A break is a clean early exit, not a discard: hand back the
			// variable state built up so far as the run's result, exactly as
			// a normal completion does below.
			result.FinalVars = copyVars(ctx.Vars)
			return result, nil

		case errors.As(err, &gt):
			// A target is a step, or a whole `parallel` group by its name
			// (a stage: all its branches run, then the barrier) — never one
			// branch step of a group. A named stage's name enters it at its
			// first member.
			gt = &GotoSignal{Target: p.StageTarget(gt.Target)}
			_, isStage := p.stageByName(gt.Target)
			if !isStage && !p.hasStep(gt.Target) {
				return result, fmt.Errorf("runtime: goto target %q is not a step or parallel group of pipeline %q", gt.Target, p.Name)
			}
			if !isStage && p.stepInParallelGroup(gt.Target) {
				return result, fmt.Errorf("runtime: goto target %q is a step inside a parallel group of pipeline %q", gt.Target, p.Name)
			}
			if err := r.checkpointStep(p, perStep, current, gt.Target, result.Executed, ctx); err != nil {
				return result, err
			}
			current, ok = gt.Target, true

		case err != nil:
			// A cancelled run (drain / shutdown) that enabled checkpointing
			// without per_step has nothing persisted yet — save a resume point
			// at this step before surfacing the error. A step that blew its
			// own `timeout` is treated the same: fail here, stay resumable.
			// per_step already has one at this unit, unless a `parallel`
			// group stopped with branches finished: then it is written again
			// with them, so the resume runs only the others.
			stopped := runCtx.Err() != nil || timedOut
			if p.Checkpoint.Enabled && (stopped || perStep) && (!perStep || g.stopped != nil) {
				r.saveStop(p, perStep, current, completedBefore, ctx, g)
			}
			if timedOut {
				return result, &StepError{Pipeline: p.Name, Step: current, Kind: "timeout", Err: ErrStepTimeout}
			}
			if runCtx.Err() != nil {
				return result, &StepError{Pipeline: p.Name, Step: current, Kind: "cancelled", Err: err}
			}
			// The prior stage's checkpoint (if any) is already persisted;
			// surface the failure so a later --resume can continue here.
			kind := "failed"
			var refused *GuardrailError
			if errors.As(err, &refused) {
				kind = "guardrail"
			}
			return result, &StepError{Pipeline: p.Name, Step: current, Kind: kind, Err: err}

		default:
			next, hasNext := p.stageAfter(current)
			if err := r.checkpointStep(p, perStep, current, next.Name, result.Executed, ctx); err != nil {
				return result, err
			}
			current, ok = next.Name, hasNext
		}
	}

	// Capture the final variable state before the checkpoint is cleared, so
	// cli.go can persist it as this session's result.json for a later run's
	// `context:` to read.
	result.FinalVars = copyVars(ctx.Vars)

	// Successful completion clears checkpoint state (checkpoint.clear()).
	if p.Checkpoint.Enabled {
		if err := r.checkpoints().Clear(p.Name); err != nil {
			return result, err
		}
	}
	return result, nil
}

// stopCheckpoint is the checkpoint of a run stopping at unit current, which
// a resume re-enters (NextStep); completedBefore is the units finished
// before it. When g holds a `parallel` group's progress, it rides along, and
// the variables are the group's pre-fork state it was measured against.
func stopCheckpoint(p Pipeline, current string, completedBefore []string, ctx *RunContext, g *groupRun) *Checkpoint {
	cp := &Checkpoint{
		Pipeline:       p.Name,
		NextStep:       current,
		CompletedSteps: append([]string{}, completedBefore...),
		Variables:      copyVars(ctx.Vars),
		TTLSeconds:     int64(p.Checkpoint.TTL.Seconds()),
	}
	if g != nil && g.stopped != nil {
		cp.Parallel = g.stopped
		if g.vars != nil {
			cp.Variables = copyVars(g.vars)
		}
	}
	return cp
}

// saveStop persists a resume point at unit current when the run stops there
// without finishing it: a cancel (a serve-layer drain / shutdown) or a step
// timeout when the pipeline checkpoints but not per_step — per_step already
// saved one after the last completed unit — and, with either strategy, a
// `parallel` group that stopped after some of its branches finished, whose
// progress g carries. Best-effort: a save error is swallowed so it never
// masks the stop the caller is about to report; when the progress cannot be
// saved, the plain resume point is still written where one would have been
// without it.
func (r *Runner) saveStop(p Pipeline, perStep bool, current string, completedBefore []string, ctx *RunContext, g *groupRun) {
	cp := stopCheckpoint(p, current, completedBefore, ctx, g)
	if r.save(cp) == nil || cp.Parallel == nil || perStep {
		return
	}
	_ = r.save(stopCheckpoint(p, current, completedBefore, ctx, nil))
}

// groupRun is one entry of Run into a unit, as a `parallel` group sees it:
// the progress a resume restores, and what the group leaves when it stops.
// It stays empty for a plain step.
type groupRun struct {
	// resume is the checkpoint's progress for this group, when a resume
	// continues inside it: its finished branches are restored, not run, and
	// the group's own vars are already in the run's vars.
	resume *ParallelProgress
	// restored lists the branches restored from resume instead of run.
	restored []string
	// stopped is set when the group ended in an error or a pause after at
	// least one branch finished: what a checkpoint keeps so a resume runs
	// only the others. vars is then the group's pre-fork state.
	stopped *ParallelProgress
	vars    map[string]any
}

// unentered is the group's state for a checkpoint written before the run
// entered it: the progress a resume was about to restore, kept as it was
// (the run's vars still hold the group's own vars); nil when there is none.
func (g *groupRun) unentered() *groupRun {
	if g.resume == nil {
		return nil
	}
	return &groupRun{stopped: g.resume}
}

// ran is steps without the branches restored instead of run.
func (g *groupRun) ran(steps []string) []string {
	if len(g.restored) == 0 {
		return steps
	}
	out := make([]string, 0, len(steps))
	for _, s := range steps {
		if !slices.Contains(g.restored, s) {
			out = append(out, s)
		}
	}
	return out
}

// restoring returns the snapshots of stage's branches a resume restores,
// keyed by step — ok false when nothing is resumed, or when the group's own
// vars are not all in vars (the group then seeds them and runs every
// branch: a snapshot is only valid against the state it forked from).
func (g *groupRun) restoring(stage Stage, vars map[string]any) (map[string]map[string]any, bool) {
	if g == nil || g.resume == nil {
		return nil, false
	}
	for _, k := range stage.Vars {
		if _, ok := vars[k]; !ok {
			return nil, false
		}
	}
	out := map[string]map[string]any{}
	for step, snapshot := range g.resume.Done {
		if slices.Contains(stage.Steps, step) {
			out[step] = snapshot
		}
	}
	return out, true
}

// stop records, for a checkpoint, the branches of stage that finished (a nil
// errs[i]) when the group ends without completing, with the pre-fork state
// base; nothing when no branch finished.
func (g *groupRun) stop(stage Stage, base map[string]any, bctxs []*RunContext, errs []error) {
	if g == nil {
		return
	}
	done := map[string]map[string]any{}
	for i, bctx := range bctxs {
		if errs[i] == nil {
			done[stage.Steps[i]] = branchSnapshot(base, bctx.Vars)
		}
	}
	if len(done) == 0 {
		return
	}
	g.stopped = &ParallelProgress{Group: stage.Name, GroupVars: append([]string(nil), stage.Vars...), Done: done}
	g.vars = base
}

// branchSnapshot is what of a finished branch's vars a resume needs to merge
// it again (ParallelProgress.Done): each var whose value differs from the
// pre-fork state base, and every var holding a ref object, whose fields the
// branch may have changed — so every ref of the restored branch comes from
// its one snapshot, its identity whole. Bookkeeping keys never merge.
func branchSnapshot(base, vars map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range vars {
		if bookkeepingKey(k) {
			continue
		}
		if old, ok := base[k]; ok && value.Equal(old, v) && !value.HasRefs(v) {
			continue
		}
		out[k] = v
	}
	return out
}

// resumeProgress is the `parallel` group progress a resume from cp continues
// with: cp.Parallel when the resume re-enters that group where it stopped —
// not a --from re-entry (entry), and the group still declares the same own
// vars. A progress not continued is dropped along with the group's own vars
// it left in vars: the group seeds them anew when it next starts.
func resumeProgress(p Pipeline, cp *Checkpoint, entry string, vars map[string]any) *ParallelProgress {
	pp := cp.Parallel
	if pp == nil {
		return nil
	}
	if entry == "" && pp.Group == cp.NextStep {
		if stage, ok := p.stageByName(pp.Group); ok && stage.Parallel && sameNames(stage.Vars, pp.GroupVars) {
			return pp
		}
	}
	for _, k := range pp.GroupVars {
		delete(vars, k)
	}
	return nil
}

func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// checkpointStep persists NextStep exactly as Run just resolved it — before
// current is reassigned — so a crash between now and the next iteration
// resumes down the same branch this run actually took (see Checkpoint's doc
// comment).
func (r *Runner) checkpointStep(p Pipeline, perStep bool, current, next string, executed []string, ctx *RunContext) error {
	if !perStep {
		return nil
	}
	cp := &Checkpoint{
		Pipeline:       p.Name,
		LastStep:       current,
		NextStep:       next,
		CompletedSteps: append([]string{}, executed...),
		Variables:      copyVars(ctx.Vars),
		TTLSeconds:     int64(p.Checkpoint.TTL.Seconds()),
	}
	return r.save(cp)
}

func copyVars(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// execStage runs one stage — a plain step or a `parallel` group — applying
// the `timeout <dur>` header clause that names this stage, if any: the
// stage's context is derived with context.WithTimeout so every blocking call
// it makes (agent, http, cmd, extension) observes the deadline. timedOut
// reports that the stage failed specifically because that deadline elapsed
// (the parent runCtx still live) — for a plain step, its derived context hit
// its deadline; for a group, either the group's own deadline elapsed or a
// branch's did (runParallelStage wraps that with ErrStepTimeout). The caller
// turns timedOut into a resumable fail(), same as a drain-cancel. g carries a
// group's resume progress in and its stop progress out (runParallelStage).
func (r *Runner) execStage(runCtx context.Context, p Pipeline, stage Stage, ctx *RunContext, exec StepFunc, g *groupRun) (err error, timedOut bool) {
	stepCtx := runCtx
	if d := p.StepTimeouts[stage.Name]; d > 0 {
		var cancel context.CancelFunc
		stepCtx, cancel = context.WithTimeout(runCtx, d)
		defer cancel()
	}
	if stage.Parallel {
		err = r.runParallelStage(stepCtx, p, stage, ctx, exec, g)
	} else {
		err = exec(stepCtx, stage.Steps[0], ctx)
	}
	if err == nil || runCtx.Err() != nil {
		return err, false
	}
	timedOut = ctxDeadlineExceeded(stepCtx) || errors.Is(err, ErrStepTimeout)
	return err, timedOut
}

// runParallelStage runs every branch step of a `parallel` group concurrently
// and joins them before returning — the pipeline does not advance past the
// group until all branches finish. Each branch gets its own deep copy of
// ctx.Vars (so branches never race on the shared map) and its own output
// buffer (flushed to r.Out in declared order once the group joins, so
// concurrent branches never interleave on stdout). The join is fail-slow:
// even when one branch errors, the rest are allowed to finish before the
// first error (in declared order) is returned; runCtx (already carrying the
// group's own `timeout`, if any) is passed to each branch, and a branch that
// also declares `timeout <dur>` gets a further-derived context — but the
// barrier still waits for every branch to return. On success, each branch's
// writes are merged back into ctx.Vars — a key two branches set to different
// values is a hard error, so a parallel group's variable outcome is always
// deterministic.
//
// Ref objects (value.Ref) are merged by identity, not by variable: each
// branch mutates its own clones (same IDs), and at the barrier every field a
// branch changed on a ref is applied to the parent's object with that ID —
// two branches changing different fields of one ref both land; the same
// field set to different values is a conflict, like a pipeline var. A
// variable only counts as "assigned" when it points somewhere else, not
// when a ref it holds was mutated (value.Equal compares refs by ID).
//
// A group that stops without completing — a branch failed, timed out, was
// cancelled or paused, or the merge failed — after some branches finished
// records them in g (groupRun.stop) for Run to checkpoint; a resume hands
// them back in g, and each is restored from its snapshot rather than run
// again: only the others execute, then every branch merges as usual.
func (r *Runner) runParallelStage(runCtx context.Context, p Pipeline, stage Stage, ctx *RunContext, exec StepFunc, g *groupRun) error {
	restore, resuming := g.restoring(stage, ctx.Vars)
	// The group's own vars live from here to the end of the group, however
	// it ends: seeded fresh each time it starts, before the fork, so every
	// branch copies them and the merge rules apply to them as to any var. A
	// resume finds them in the run's vars, as the restored branches saw them.
	if len(stage.Vars) > 0 {
		defer func() {
			for _, k := range stage.Vars {
				delete(ctx.Vars, k)
			}
		}()
		if !resuming {
			if p.GroupVarsInit == nil {
				return fmt.Errorf("parallel group %q declares vars, but this runner cannot evaluate them (no GroupVarsInit)", stage.Name)
			}
			if err := p.GroupVarsInit(runCtx, stage.Name, ctx); err != nil {
				return fmt.Errorf("parallel group %q: %w", stage.Name, err)
			}
		}
	}
	base := cloneVars(ctx.Vars)
	n := len(stage.Steps)
	bctxs := make([]*RunContext, n)
	branchCtxs := make([]context.Context, n)
	bufs := make([]*bytes.Buffer, n)
	errs := make([]error, n)

	var wg sync.WaitGroup
	for i, name := range stage.Steps {
		buf := &bytes.Buffer{}
		bufs[i] = buf
		branchCtxs[i] = runCtx
		if snapshot, ok := restore[name]; ok {
			// Finished before the run stopped: its vars as they stood at
			// the barrier, over the pre-fork state, without running again.
			vars := cloneVars(ctx.Vars)
			for k, v := range cloneVars(snapshot) {
				vars[k] = v
			}
			bctxs[i] = &RunContext{Vars: vars, InstanceID: ctx.InstanceID, SessionID: ctx.SessionID, Out: buf, Branch: true}
			g.restored = append(g.restored, name)
			continue
		}
		bctx := &RunContext{
			Vars:       cloneVars(ctx.Vars),
			InstanceID: ctx.InstanceID,
			SessionID:  ctx.SessionID,
			Out:        buf,
			Branch:     true,
		}
		bctxs[i] = bctx
		if d := p.StepTimeouts[name]; d > 0 {
			var cancel context.CancelFunc
			branchCtxs[i], cancel = context.WithTimeout(runCtx, d)
			defer cancel()
		}
		wg.Add(1)
		go func(i int, name string, bctx *RunContext, branchCtx context.Context) {
			defer wg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					errs[i] = fmt.Errorf("parallel step %q panicked: %v", name, rec)
				}
			}()
			errs[i] = exec(branchCtx, name, bctx)
		}(i, name, bctx, branchCtxs[i])
	}
	wg.Wait()

	out := r.Out
	if out == nil {
		out = io.Discard
	}
	for _, buf := range bufs {
		if buf.Len() > 0 {
			_, _ = io.WriteString(out, buf.String())
		}
	}

	for i, err := range errs {
		if err != nil {
			g.stop(stage, base, bctxs, errs)
			if runCtx.Err() == nil && ctxDeadlineExceeded(branchCtxs[i]) {
				return fmt.Errorf("parallel group %q: step %q exceeded its timeout: %w", stage.Name, stage.Steps[i], ErrStepTimeout)
			}
			return fmt.Errorf("parallel group %q: step %q: %w", stage.Name, stage.Steps[i], err)
		}
	}

	if err := mergeBranches(runCtx, stage, ctx, base, bctxs, exec); err != nil {
		// A goto/complete() from the merge ends the group, complete; any
		// other error leaves every branch finished, for a resume to restore.
		var gt *GotoSignal
		var cs *CompleteSignal
		if !errors.As(err, &gt) && !errors.As(err, &cs) {
			g.stop(stage, base, bctxs, errs)
		}
		return err
	}
	ctx.Vars["__last_step"] = stage.Name
	return nil
}

// mergeBranches merges the vars of a parallel group's finished branches
// (bctxs, forked from base) back into ctx.Vars after the barrier, then runs
// the group's merge, if any — see runParallelStage.
func mergeBranches(runCtx context.Context, stage Stage, ctx *RunContext, base map[string]any, bctxs []*RunContext, exec StepFunc) error {
	n := len(bctxs)
	// writtenBy records which branch first set a given key to a value that
	// differs from the pre-fork snapshot; a second branch setting the same
	// key to a different value is a conflict — an error, unless the group
	// has a merge, which then has to assign that key itself.
	writtenBy := make(map[string]int, n)
	conflicts := map[string][2]int{}
	for i, bctx := range bctxs {
		for k, v := range bctx.Vars {
			if bookkeepingKey(k) {
				continue // interpreter bookkeeping (e.g. __last_step); a mem merges like a var
			}
			if value.Equal(base[k], v) {
				continue
			}
			if prev, ok := writtenBy[k]; ok {
				if !value.Equal(bctxs[prev].Vars[k], v) {
					if stage.Merge == "" {
						label, _ := varLabel(k)
						return fmt.Errorf("parallel group %q: steps %q and %q both assigned %s — give each branch its own var, or combine them in a `merge (branches) { ... }` block at the end of the group",
							stage.Name, stage.Steps[prev], stage.Steps[i], label)
					}
					if _, seen := conflicts[k]; !seen {
						conflicts[k] = [2]int{prev, i}
					}
				}
				continue
			}
			writtenBy[k] = i
			ctx.Vars[k] = v
		}
	}
	// A conflicting var keeps its pre-group value for the merge to read
	// (each branch's own value is in the branches object).
	for k := range conflicts {
		if b, ok := base[k]; ok {
			ctx.Vars[k] = b
		} else {
			delete(ctx.Vars, k)
		}
	}
	if err := mergeRefFields(stage, ctx.Vars, base, bctxs); err != nil {
		return err
	}
	if stage.Merge != "" {
		if err := runMerge(runCtx, stage, ctx, bctxs, conflicts, exec); err != nil {
			// A goto/complete() from the merge is the group's: Run handles it
			// exactly as one ending a plain step.
			ctx.Vars["__last_step"] = stage.Name
			return err
		}
	}
	return nil
}

// runMerge runs a parallel group's `merge (param) { ... }` block once, after
// the barrier and the automatic merge, in the workflow's own vars (ctx), with
// param bound to {branch step name: that branch's vars} — plain values
// (value.Materialize), a snapshot the merge cannot write back through. param
// is unbound again afterwards. Every var two branches disagreed on
// (conflicts) must be assigned by the merge: one left at its pre-group value
// would silently drop both branches' work.
//
// A `goto` or `complete()` in the merge ends the group the way it ends a
// step: the signal is returned unwrapped, once the merge's writes are
// checked, for Run to act on — the group is complete, then control goes to
// the target (or the run completes). `break` and `pause()` are refused (lint
// rejects them statically too): the merge is not a point a run can be
// resumed at, and a break means no more than it does at the end of any step.
func runMerge(runCtx context.Context, stage Stage, ctx *RunContext, bctxs []*RunContext, conflicts map[string][2]int, exec StepFunc) error {
	branches := make(map[string]any, len(bctxs))
	for i, bctx := range bctxs {
		if stage.MergeParam == "" {
			break // `merge { ... }`: nothing to bind
		}
		vars := make(map[string]any, len(bctx.Vars))
		for k, v := range bctx.Vars {
			if bookkeepingKey(k) || k == stage.MergeParam {
				continue
			}
			// A branch's mem is shown under its own name, like its vars.
			_, name := varLabel(k)
			m, err := value.Materialize(v)
			if err != nil {
				return fmt.Errorf("parallel group %q: merge: branch %q var %q: %w", stage.Name, stage.Steps[i], name, err)
			}
			vars[name] = m
		}
		branches[stage.Steps[i]] = vars
	}
	before := make(map[string]any, len(conflicts))
	for k := range conflicts {
		before[k] = value.DeepCopy(ctx.Vars[k])
	}
	var err error
	if stage.MergeParam == "" {
		err = exec(runCtx, stage.Merge, ctx)
	} else {
		prev, had := ctx.Vars[stage.MergeParam]
		ctx.Vars[stage.MergeParam] = branches
		err = exec(runCtx, stage.Merge, ctx)
		if had {
			ctx.Vars[stage.MergeParam] = prev
		} else {
			delete(ctx.Vars, stage.MergeParam)
		}
	}
	var signal error
	if err != nil {
		var (
			brk *BreakSignal
			gt  *GotoSignal
			ps  *PauseSignal
			cs  *CompleteSignal
		)
		switch {
		case errors.As(err, &gt):
			signal = gt
		case errors.As(err, &cs):
			signal = cs
		case errors.As(err, &brk) || errors.As(err, &ps):
			return fmt.Errorf("parallel group %q: `%s` cannot be used inside a merge", stage.Name, err.Error())
		default:
			return fmt.Errorf("parallel group %q: merge: %w", stage.Name, err)
		}
	}
	keys := make([]string, 0, len(conflicts))
	for k := range conflicts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if value.Equal(before[k], ctx.Vars[k]) {
			c := conflicts[k]
			label, name := varLabel(k)
			return fmt.Errorf("parallel group %q: steps %q and %q both assigned %s, and its merge did not assign it — combine them there (e.g. self.%s = ...)",
				stage.Name, stage.Steps[c[0]], stage.Steps[c[1]], label, name)
		}
	}
	return signal
}

// mergeRefFields applies each branch's field changes on ref objects back to
// the parent's objects (by ID), then canonicalizes vars so every ID is one
// object again — the branch clones that just got merged into vars
// included. See runParallelStage's doc comment for the conflict rule.
func mergeRefFields(stage Stage, vars, base map[string]any, bctxs []*RunContext) error {
	baseRefs := map[string]*value.Ref{}
	for _, v := range base {
		value.CollectRefs(v, baseRefs)
	}
	// canon starts as the parent's own objects: the identity every name
	// held before the fork keeps pointing at.
	canon := map[string]*value.Ref{}
	for k, v := range vars {
		if !strings.HasPrefix(k, "__") {
			value.CollectRefs(v, canon)
		}
	}
	type change struct {
		branch int
		val    any
		del    bool
	}
	changes := map[string]map[string]change{} // ref id → field → change
	for i, bctx := range bctxs {
		branchRefs := map[string]*value.Ref{}
		for _, v := range bctx.Vars {
			value.CollectRefs(v, branchRefs)
		}
		for id, br := range branchRefs {
			orig, existed := baseRefs[id]
			if !existed {
				if _, ok := canon[id]; !ok {
					canon[id] = br // created in this branch
				}
				continue
			}
			for _, f := range fieldUnion(orig.Fields, br.Fields) {
				bv, present := br.Fields[f]
				if present && value.Equal(orig.Fields[f], bv) {
					continue
				}
				if _, inBase := orig.Fields[f]; !present && !inBase {
					continue
				}
				c := change{branch: i, val: bv, del: !present}
				if changes[id] == nil {
					changes[id] = map[string]change{}
				}
				if prev, ok := changes[id][f]; ok {
					if prev.del != c.del || !value.Equal(prev.val, c.val) {
						return fmt.Errorf("parallel group %q: steps %q and %q both changed field %q of the same ref object",
							stage.Name, stage.Steps[prev.branch], stage.Steps[i], f)
					}
					continue
				}
				changes[id][f] = c
			}
		}
	}
	for id, fields := range changes {
		target, ok := canon[id]
		if !ok {
			continue // no longer reachable from any var
		}
		for f, c := range fields {
			if c.del {
				delete(target.Fields, f)
			} else {
				target.Fields[f] = c.val
			}
		}
	}
	done := map[*value.Ref]bool{}
	for k, v := range vars {
		if !strings.HasPrefix(k, "__") {
			vars[k] = value.Canonicalize(v, canon, done)
		}
	}
	return nil
}

func fieldUnion(a, b map[string]any) []string {
	seen := make(map[string]bool, len(a)+len(b))
	var out []string
	for _, m := range []map[string]any{a, b} {
		for k := range m {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}

// cloneVars gives a parallel branch (or the pre-fork snapshot) its own copy
// of every variable — plain structures and ref objects alike (value.
// CloneRefs keeps each ref's ID, and identity within the copy) — so
// concurrent branches never share a mutable Go map.
func cloneVars(in map[string]any) map[string]any {
	clones := map[*value.Ref]*value.Ref{}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = value.CloneRefs(v, clones)
	}
	return out
}

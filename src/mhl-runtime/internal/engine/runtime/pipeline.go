package runtime

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/types"
)

// CheckpointConfig is how a Runner persists a pipeline's progress for
// `mhl run --resume` / `run/resume`.
//
// A .mh program does not configure it: PipelineFromAST always projects
// DefaultCheckpointConfig — per-step checkpoints that expire after
// CheckpointTTL — so every run is resumable. (The `checkpoint: { ... }` body
// property is deprecated and ignored; lint warns on it.) The fields remain
// for a Pipeline built directly in Go, which starts from the zero
// CheckpointConfig{} — Enabled false — so tests and literal construction
// keep their behaviour.
type CheckpointConfig struct {
	Enabled  bool
	Strategy string        // "per_step" saves after every step; anything else only on cancel
	Storage  string        // informational only
	TTL      time.Duration // how long a stopped run stays resumable
}

// CheckpointTTL is how long a stopped run (failed, cancelled, timed out or
// paused) stays resumable. It is fixed by the language. A checkpoint
// saved without a TTL (one written before the TTL was fixed, or by a
// zero-config Pipeline) expires after it too (Checkpoint.Expired).
const CheckpointTTL = 30 * 24 * time.Hour

// DefaultCheckpointConfig is the checkpoint configuration every
// pipeline/workflow receives from PipelineFromAST: per-step checkpointing,
// expiring after CheckpointTTL.
func DefaultCheckpointConfig() CheckpointConfig {
	return CheckpointConfig{Enabled: true, Strategy: "per_step", TTL: CheckpointTTL}
}

// ContextConfig is the resolved `context: { ... }` block of a pipeline: it
// opts the pipeline into the read-only `context.*` accessor its steps can
// then read (context.session_id, context.started_at, context.resumed,
// context.vars). A nil *ContextConfig on Pipeline means the block was not
// declared at all and `context` stays an undefined identifier.
//
// Source selects which prior state context.vars is hydrated from:
// "latest" (default) follows the .latest pointer to the most recent session
// of this pipeline; "session:<id>" pins an explicit one. Require makes the
// run fail when Source resolves to no stored state at all, rather than
// exposing an empty context.vars.
type ContextConfig struct {
	Source  string
	Require bool
}

// SpawnConfig is the resolved `spawn { max_concurrency: N }` block of a
// pipeline: the ceiling on how many `spawn`ed agent calls run their
// subprocess/HTTP request at once, across all of the pipeline's steps.
// MaxConcurrency <= 0 means "use the interpreter default".
type SpawnConfig struct {
	MaxConcurrency int
}

// Stage is one unit the Runner advances through: either a single plain step
// (Parallel false, Steps has exactly one entry, Name == that step) or a
// `parallel` group (Parallel true, Steps holds the group's branch step
// names in declared order, Name is the group label). The Runner walks
// Stages; Steps (below, on Pipeline) stays as the flattened name list the
// legacy step-name helpers and resume-skip reporting still use.
type Stage struct {
	Name     string
	Steps    []string
	Parallel bool
	// Merge is the step name a parallel group's `merge (Param) { ... }`
	// block runs under (ast.MergeStepName), "" without one; MergeParam is
	// the name its branches object is bound to ("" for `merge { ... }`).
	// See runParallelStage.
	Merge      string
	MergeParam string
	// Vars are a parallel group's own var names (ast.ParallelGroup.Vars):
	// Pipeline.GroupVarsInit seeds them as the group starts, and they are
	// removed from the run's vars once it ends.
	Vars []string
}

// GroupVarsFunc evaluates parallel group's `var` initializers into rc.Vars,
// as the group starts (each time it does — a goto back to it re-initializes
// them). The runtime cannot evaluate an expression itself, so whoever runs a
// pipeline with group vars (execsvc, interpreter's test runner) sets
// Pipeline.GroupVarsInit to interpreter.EvalGroupVars.
type GroupVarsFunc func(ctx context.Context, group string, rc *RunContext) error

// Pipeline is the runtime-facing view of an ast.Pipeline: its name, ordered
// stages (and the flattened step-name list), checkpoint configuration, and —
// when Loop is set — the repeat policy LoopRunner enforces (StopWhen
// re-evaluated after every iteration, MaxIterations as a hard ceiling;
// either or both may be zero-valued, same as the old standalone `loop`
// declaration allowed).
type Pipeline struct {
	Name string
	// Decl is the name of the declaration whose steps, vars, mem and hooks
	// this pipeline runs — what the interpreter looks a pipeline up by. It
	// equals Name, except for a workflow alias (ast.PipelineAlias), whose
	// Name is the public one (sessions, checkpoints, MCP tool, results) and
	// whose Decl is its target's.
	Decl string
	// Bound holds a workflow alias's fixed inputs (already converted and
	// type-checked), merged into every run's inputs; they are not in
	// Inputs, so a caller can neither see nor pass them. nil otherwise.
	Bound map[string]any
	// EntryRoute names the declaration's `entry route`, "" without one: the
	// run's first stage (Stages[0]) evaluates it — see PipelineFromAST.
	EntryRoute string
	// Kind is "pipeline" or "workflow" (ast.Pipeline.Kind, projected
	// verbatim) — purely informational here (the runtime executes both
	// identically), surfaced to a session_start/session_end hook's payload
	// as session.kind so a hook shared across many declarations can tell
	// them apart.
	Kind string
	// Description is the declaration's `///` doc (ast.Pipeline.Description;
	// the deprecated `description: "..."` property when it has none) — a
	// human-readable summary surfaced as the MCP tool / A2A skill description
	// by the serve adapters. Empty when the pipeline declares none.
	Description string
	Steps       []string
	Stages      []Stage
	// StageOf maps a step — a top-level one, a parallel group, a group's
	// branch or merge — to its named stage: the header stage of the
	// fragment it was declared in (ast.Stage; not to be confused with Stage,
	// a unit of execution here). Absent for a step of a fragment without one.
	// StageEntry maps each named stage to its first member, where `goto
	// <stage>` enters it. Both nil without any named stage.
	StageOf    map[string]string
	StageEntry map[string]string
	// PauseSteps are the steps (a parallel group's branch or merge
	// included) whose body calls `pause(...)`, in declaration order: where a
	// run may suspend for a human. Static — a conditional pause counts. A
	// stage input without a default is another such point (InputGate), read
	// from Inputs, not listed here.
	PauseSteps []string
	// StepTimeouts maps a step name — or a `parallel` group name — to the
	// duration from its optional `timeout <dur>` header clause. Nil when no
	// clause is declared anywhere (a missing key reads back as 0, i.e. no
	// cap). Runner.Run wraps that step's / group's context with
	// context.WithTimeout; an expiry fails it like an explicit fail().
	StepTimeouts map[string]time.Duration
	Checkpoint   CheckpointConfig
	Spawn        SpawnConfig
	Loop         bool
	StopWhen     *ast.Expr
	// MaxIterations is the loop's hard iteration ceiling, from either the
	// `max <N>` header clause or a `repeat { max_iterations: N }` block (the
	// block wins if both are written — a lint finding), else from the
	// `limits` policy's `iterations` (applyLimits). Zero means no ceiling.
	MaxIterations int
	// Limits names the `limits` declaration the header applies (`limits
	// Polling`), "" without one. LimitSources lists every value a `limits`
	// declaration gave StepTimeouts / MaxIterations, in declaration order —
	// nil when none did (applyLimits).
	Limits       string
	LimitSources []LimitSource
	// InstanceID is not derived from the AST at all — PipelineFromAST never
	// sets it. It's a runtime-only field LoopRunner.Run fills in (resolved
	// or freshly generated from its own LoopCheckpoint, see loop.go) right
	// before each iteration's Runner.Run call, so Run can thread it into
	// RunContext.InstanceID. Left empty for a plain (non-`loop`) pipeline —
	// Run treats that as instance "default". (`mem` values live in the run's
	// vars under MemVarPrefix, not under this id.)
	InstanceID string
	// GroupVarsInit seeds a parallel group's own vars (Stage.Vars) as it
	// starts. Like InstanceID, never set by PipelineFromAST: the caller that
	// can evaluate expressions sets it. A group with vars and no
	// GroupVarsInit fails.
	GroupVarsInit GroupVarsFunc
	// Context is the resolved `context:` block, or nil when the pipeline
	// declares none — see ContextConfig.
	Context *ContextConfig
	// Output is the optional `output: { name: expr, ... }` mapping expression,
	// or nil when the pipeline declares none. When set, it is the sole
	// projection a run exposes to a caller (execsvc evaluates it via
	// interpreter.EvalOutputs against the final variable state); when nil, the
	// legacy behaviour applies and every non-internal `var` is returned. The
	// runner never touches this — it is evaluated one level up, in execsvc.
	Output *ast.Expr
	// Inputs lists this pipeline's declared `input name: Type` members, in
	// declaration order. A malformed/unrecognized Type text resolves to
	// types.Any here (best-effort, same as every other reader in this
	// function) — internal/lang/lint is what reports the typo as a Finding.
	Inputs []PipelineInputSpec
	// InputParam is the parameter name of a typed signature
	// (`workflow X(req: ReviewInput)`), or "" for the per-line-input form.
	// When set, Inputs is the param type's fields (sorted by name) and a
	// step reads them as `req.<field>` — execsvc binds them as one object
	// under this name instead of as individual vars. InputTypeName is the
	// type as written (`ReviewInput`), for display.
	InputParam    string
	InputTypeName string
	// OutputType is the declared result type of a typed signature
	// (`workflow X(...): ReviewOutput`), or nil when none is declared.
	// execsvc checks the `output:` projection against it (types.Check)
	// before the result leaves the run. OutputTypeName is the type as
	// written, for display.
	OutputType     *types.Type
	OutputTypeName string
	// Enums maps every `enum` declared in the program to its variants, in
	// declaration order — what InputSchema/OutputSchema use to turn an
	// enum-typed field at any depth into a JSON Schema `"enum": [...]`
	// (types.Type carries only an enum's name, see Type.JSONSchema).
	Enums map[string][]string

	// SessionStart, SessionEnd, StepStart, StepEnd, and StopFailure are the
	// optional `name: (x) -> { ... }` lifecycle hook properties — each a
	// single-parameter lambda, unevaluated here (mirrors Output above: the raw
	// *ast.Expr is stored, evaluation happens at the point execsvc.Run
	// actually fires it, via interpreter.RunPipelineHook). nil when the
	// pipeline declares none. See PipelineBodyProperties for their semantics.
	SessionStart *ast.Expr
	SessionEnd   *ast.Expr
	StepStart    *ast.Expr
	StepEnd      *ast.Expr
	StopFailure  *ast.Expr
}

// PipelineInputSpec is one `input name: Type` declaration, resolved to the
// shared types.Type vocabulary. Default is nil for a required input (no
// `= expr` written); when non-nil, the input is optional — see
// ValidateInputs/InputSchema and interpreter.EvalPipelineVars. EnumVariants
// is set only when Type.Kind == types.EnumKind and the named `enum` is
// declared in the same program — the declared variant list, in declaration
// order, so InputSchema can advertise a real JSON Schema `"enum": [...]`
// instead of the type-only `{"type": "string"}` Type.JSONSchema() falls
// back to on its own (it has no access to the enum declaration, only its
// name — see its own doc comment).
//
// Optional is set for a field declared `name?: T` in a typed signature's
// param type: like a Default, it makes the input non-required, but there is
// no value to seed — the field is simply absent from the param object.
type PipelineInputSpec struct {
	Name         string
	Type         types.Type
	Default      *ast.Expr
	EnumVariants []string
	Optional     bool
	// Stage is the named stage the input was declared in (ast.PipelineInput
	// .Stage), "" for a workflow-level one. A stage input is never required
	// when the run starts — ValidateInputs leaves it out — but Runner.Run
	// pauses on entering its stage while it is still unbound (InputGate).
	Stage string
	// Doc is the input's `///` documentation (ast.PipelineInput.Doc): its
	// "description" in InputSchema. "" when it has none.
	Doc string
}

// Required reports whether a caller must supply this input (when the run
// starts for a workflow-level input, on entering its stage for a stage one).
func (in PipelineInputSpec) Required() bool { return in.Default == nil && !in.Optional }

// StageInputs lists the inputs declared in named stage stage, in declaration
// order; nil when it declares none.
func (p Pipeline) StageInputs(stage string) []PipelineInputSpec {
	if stage == "" {
		return nil
	}
	var out []PipelineInputSpec
	for _, in := range p.Inputs {
		if in.Stage == stage {
			out = append(out, in)
		}
	}
	return out
}

// MissingStageInputs lists, in declaration order, the required inputs of
// named stage stage that vars does not bind yet — what a run must be given
// before any member of the stage runs. nil when there are none.
func (p Pipeline) MissingStageInputs(stage string, vars map[string]any) []string {
	var missing []string
	for _, in := range p.StageInputs(stage) {
		if _, ok := vars[in.Name]; !ok && in.Required() {
			missing = append(missing, in.Name)
		}
	}
	return missing
}

// PipelineFromAST projects an ast.Pipeline onto a runtime Pipeline, extracting
// ordered step names, the checkpoint configuration, and — for a `loop
// pipeline` — its `repeat { stop_when, max_iterations }` block. Named
// `repeat`, not `loop`, specifically to avoid reading as `loop pipeline X {
// loop: {...} }` — the leading `loop` keyword already says this pipeline
// repeats; the block itself only needs to say how.
// PipelineFromAST projects a parsed pipeline onto the runtime Pipeline
// value. aliases resolves `type X = ...` declarations for input-type
// annotations (built by the caller from the whole program via
// types.Aliases); a nil map just means aliased input types fall back to
// types.Any, exactly as an unrecognized keyword already does here. prog is
// the whole program p was found in — its only use is looking up an enum
// input's declared variant list (enumVariants) for PipelineInputSpec /
// InputSchema; a nil prog just means an enum-typed input carries no
// EnumVariants, the same as before this existed.
//
// Checkpoint is always DefaultCheckpointConfig: the deprecated
// `checkpoint: { ... }` block is not read.
//
// The `m.Prop.Name` cases below must stay a subset of
// ast.PipelineBodyProperties (the shared allow-list lint and the LSP also
// read); adding a body property means adding both its entry there and its
// case here.
func PipelineFromAST(p *ast.Pipeline, aliases map[string]types.Type, prog *ast.Program) Pipeline {
	out := Pipeline{Name: p.Name, Decl: p.Name, Kind: p.Kind, Loop: p.Loop, Checkpoint: DefaultCheckpointConfig(), Description: p.Description()}
	entryStage := -1
	// `max <N>` header clause — shorthand for `repeat { max_iterations: N }`.
	// Read first so an explicit `repeat` block below still wins (both being
	// set is a lint finding); a non-positive / non-integer value is ignored
	// here, the same best-effort handling the `timeout` clause gets, with
	// lint.checkLoopMax reporting it.
	if n, err := strconv.Atoi(p.Max); err == nil && n > 0 {
		out.MaxIterations = n
	}
	if prog != nil {
		for _, decl := range prog.Decls {
			if decl.Enum != nil {
				if out.Enums == nil {
					out.Enums = map[string][]string{}
				}
				out.Enums[decl.Enum.Name] = decl.Enum.Variants
			}
		}
	}
	// Typed signature. A param type that isn't a shaped object (a lint
	// error) resolves to no inputs here, best-effort like every other
	// reader in this function.
	if p.Param != nil {
		out.InputParam = p.Param.Name
		out.InputTypeName = p.Param.Type.String()
		if t, ok := types.FromExprAlias(p.Param.Type, aliases); ok && t.Kind == types.ObjectKind {
			names := make([]string, 0, len(t.Fields))
			for name := range t.Fields {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				ft := t.Fields[name]
				spec := PipelineInputSpec{Name: name, Type: ft, Optional: t.IsOptional(name)}
				if ft.Kind == types.EnumKind {
					spec.EnumVariants = enumVariants(prog, ft.Name)
				}
				out.Inputs = append(out.Inputs, spec)
			}
		}
	}
	if p.Returns != nil {
		out.OutputTypeName = p.Returns.String()
		if t, ok := types.FromExprAlias(p.Returns, aliases); ok {
			out.OutputType = &t
		}
	}
	for _, m := range p.Body {
		switch {
		case m.Step != nil:
			out.inNamedStage(m.Step.Stage, m.Step.Name)
			out.notePause(m.Step)
			out.Steps = append(out.Steps, m.Step.Name)
			out.Stages = append(out.Stages, Stage{Name: m.Step.Name, Steps: []string{m.Step.Name}})
			out.setStepTimeout(m.Step.Name, m.Step.Timeout)
			if m.Step.Entry {
				entryStage = len(out.Stages) - 1
			}
		case m.Parallel != nil:
			out.inNamedStage(m.Parallel.Stage, m.Parallel.Name)
			for _, s := range m.Parallel.Steps {
				out.inNamedStage(m.Parallel.Stage, s.Name)
				out.notePause(s)
			}
			if ms := m.Parallel.MergeStep(); ms != nil {
				out.notePause(ms)
			}
			if m.Parallel.Merge != nil {
				out.inNamedStage(m.Parallel.Stage, ast.MergeStepName(m.Parallel.Name))
			}
			names := make([]string, 0, len(m.Parallel.Steps))
			for _, s := range m.Parallel.Steps {
				names = append(names, s.Name)
				out.setStepTimeout(s.Name, s.Timeout)
			}
			out.Steps = append(out.Steps, names...)
			stage := Stage{Name: m.Parallel.Name, Steps: names, Parallel: true}
			if m.Parallel.Merge != nil {
				stage.Merge, stage.MergeParam = ast.MergeStepName(m.Parallel.Name), m.Parallel.Merge.Param
			}
			for _, v := range m.Parallel.Vars {
				stage.Vars = append(stage.Vars, v.Decl.Name)
			}
			out.Stages = append(out.Stages, stage)
			out.setStepTimeout(m.Parallel.Name, m.Parallel.Timeout)
		case m.Prop != nil && m.Prop.Name == "spawn":
			out.Spawn = spawnConfigFromExpr(m.Prop.Value)
		case m.Prop != nil && m.Prop.Name == "repeat":
			var mi int
			out.StopWhen, mi = repeatConfigFromExpr(m.Prop.Value)
			// Only override the `max <N>` header clause when the block
			// actually carries a max_iterations — otherwise a `repeat` block
			// with just a stop_when would silently reset the ceiling to 0.
			if mi > 0 {
				out.MaxIterations = mi
			}
		case m.Prop != nil && m.Prop.Name == "context":
			out.Context = contextConfigFromExpr(m.Prop.Value)
		case m.Prop != nil && m.Prop.Name == "output":
			out.Output = m.Prop.Value
		case m.Prop != nil && m.Prop.Name == "session_start":
			out.SessionStart = m.Prop.Value
		case m.Prop != nil && m.Prop.Name == "session_end":
			out.SessionEnd = m.Prop.Value
		case m.Prop != nil && m.Prop.Name == "step_start":
			out.StepStart = m.Prop.Value
		case m.Prop != nil && m.Prop.Name == "step_end":
			out.StepEnd = m.Prop.Value
		case m.Prop != nil && m.Prop.Name == "stop_failure":
			out.StopFailure = m.Prop.Value
		case m.Input != nil:
			t, ok := types.FromExprAlias(m.Input.Type, aliases)
			if !ok {
				t = types.Any
			}
			spec := PipelineInputSpec{Name: m.Input.Name, Type: t, Default: m.Input.Default, Stage: m.Input.Stage, Doc: m.Input.Doc}
			if t.Kind == types.EnumKind {
				spec.EnumVariants = enumVariants(prog, t.Name)
			}
			out.Inputs = append(out.Inputs, spec)
		}
	}
	// A `partial` pipeline/workflow's merged step list is in whatever order
	// its fragments happened to be pulled in, not execution order — an
	// `entry step` (ast.Step.Entry, lint-enforced to be exactly one, and
	// only inside a `partial` declaration) names the real starting point.
	// Move its Stage to the front — Runner.Run/execStage still simply start
	// at Stages[0] — and rebuild the flattened Steps list to match, rather
	// than keep two separately-reordered slices in sync by hand.
	if entryStage > 0 {
		reordered := make([]Stage, 0, len(out.Stages))
		reordered = append(reordered, out.Stages[entryStage])
		reordered = append(reordered, out.Stages[:entryStage]...)
		reordered = append(reordered, out.Stages[entryStage+1:]...)
		out.Stages = reordered

		out.Steps = out.Steps[:0]
		for _, stage := range out.Stages {
			out.Steps = append(out.Steps, stage.Steps...)
		}
	}
	// An `entry route` (ast.WorkflowRoute.Entry) runs first, as a stage of
	// its own under the route's name: it never falls through — it always
	// ends in a goto (or a fail), which the Runner follows like any step's.
	// interpreter.RunStep recognizes the name and evaluates the route.
	if r := p.EntryRoute(); r != nil {
		out.EntryRoute = r.Name
		out.Stages = append([]Stage{{Name: r.Name, Steps: []string{r.Name}}}, out.Stages...)
		out.Steps = append([]string{r.Name}, out.Steps...)
	}
	return out
}

// setStepTimeout records the parsed duration of a `timeout <dur>` header
// clause under the given step or parallel-group name. A blank or
// unparseable string is ignored (internal/lang/lint reports the typo); the
// map is created lazily so a pipeline with no clause keeps a nil map.
func (p *Pipeline) setStepTimeout(name, raw string) {
	if raw == "" {
		return
	}
	d, ok := ast.ParseDuration(raw)
	if !ok || d <= 0 {
		return
	}
	if p.StepTimeouts == nil {
		p.StepTimeouts = make(map[string]time.Duration)
	}
	p.StepTimeouts[name] = d
}

// firstStage returns the pipeline's first stage, or ok=false for a pipeline
// with no steps at all.
func (p Pipeline) firstStage() (Stage, bool) {
	if len(p.Stages) == 0 {
		return Stage{}, false
	}
	return p.Stages[0], true
}

// stageAfter returns the stage declared immediately after the stage named
// name, or ok=false when it is the last one (or not found). This is the
// *default* transition Run falls back to when a stage completes normally
// without a `goto` redirecting it — see Checkpoint.NextStep's doc comment
// for why a resume never recomputes this after the fact.
func (p Pipeline) stageAfter(name string) (Stage, bool) {
	for i, s := range p.Stages {
		if s.Name == name && i+1 < len(p.Stages) {
			return p.Stages[i+1], true
		}
	}
	return Stage{}, false
}

// stageByName returns the stage whose Name is name. A plain step's stage is
// named after the step itself, so this resolves both a `goto <step>` target
// and a checkpoint's NextStep (which, since `parallel` exists, may name a
// group rather than a step).
func (p Pipeline) stageByName(name string) (Stage, bool) {
	for _, s := range p.Stages {
		if s.Name == name {
			return s, true
		}
	}
	return Stage{}, false
}

// stageForStep returns the stage that contains the step named name — the
// same as stageByName for a plain step, but for a step inside a `parallel`
// group it returns the group's stage. Used to reject a `goto` aimed inside a
// group (its target resolves to a stage whose Name != the target).
func (p Pipeline) stageForStep(name string) (Stage, bool) {
	for _, s := range p.Stages {
		for _, st := range s.Steps {
			if st == name {
				return s, true
			}
		}
	}
	return Stage{}, false
}

// stepInParallelGroup reports whether name is a branch step of some
// `parallel` group (as opposed to a plain top-level step) — a `goto` may not
// target such a step.
func (p Pipeline) stepInParallelGroup(name string) bool {
	s, ok := p.stageForStep(name)
	return ok && s.Parallel
}

// hasStep reports whether name is one of the pipeline's declared steps —
// used to fail a `goto` closed at the step it targets rather than let the
// Runner wander onto a name that was never declared.
func (p Pipeline) hasStep(name string) bool {
	for _, s := range p.Steps {
		if s == name {
			return true
		}
	}
	return false
}

// enumVariants looks up name's declared `enum` variants in prog, in
// declaration order — runtime's own small copy of the same lookup
// lint.findEnumDecl and the interpreter each keep independently (there is
// no shared source of truth for it; see lint/match.go's doc comment on its
// own copy). nil prog or no matching enum both just return nil.
func enumVariants(prog *ast.Program, name string) []string {
	if prog == nil {
		return nil
	}
	for _, decl := range prog.Decls {
		if decl.Enum != nil && decl.Enum.Name == name {
			return decl.Enum.Variants
		}
	}
	return nil
}

// FindPipeline returns the named pipeline from a program, or the first one when
// name is empty.
//
// This is where a `partial` pipeline/workflow's entry-step count is finally
// validated — deliberately not earlier, at import-resolution time (see
// interpreter.mergePartialGroup's doc comment): by the time something calls
// FindPipeline, it's actually about to run, describe, or otherwise use the
// declaration for real, so "zero entries" and "more than one" both stop
// being ambiguous with "this fragment's siblings just aren't visible from
// here" and become the real errors they are.
func FindPipeline(prog *ast.Program, name string) (Pipeline, error) {
	if prog == nil {
		return Pipeline{}, fmt.Errorf("runtime: nil program")
	}
	aliases, _ := types.Aliases(prog)
	for _, d := range prog.Decls {
		// With no name (`mhl run file.mh`), the first declaration that is an
		// entry point runs — an `internal` one is skipped.
		if d.Alias != nil && ((name == "" && !d.Alias.Internal) || d.Alias.Name == name) {
			return pipelineFromAlias(d.Alias, aliases, prog)
		}
		if d.Pipeline == nil {
			continue
		}
		if (name == "" && !d.Pipeline.Internal) || d.Pipeline.Name == name {
			if d.Pipeline.Partial {
				if n := d.Pipeline.EntryStepCount(); n != 1 {
					hint := ""
					if n == 0 {
						// Typically a fragment file run on its own: it doesn't import
						// the fragment that declares the `entry`, the file that does
						// imports it.
						hint = " — run the file whose fragment declares the `entry` (it imports the others), not a fragment alone"
					}
					return Pipeline{}, fmt.Errorf("partial %s %q: expected exactly one `entry step` or `entry route` across its fragments, found %d%s", d.Pipeline.Kind, d.Pipeline.Name, n, hint)
				}
			}
			if err := checkRebindings(d.Pipeline); err != nil {
				return Pipeline{}, err
			}
			if err := checkBlockLimits(d.Pipeline); err != nil {
				return Pipeline{}, err
			}
			out := PipelineFromAST(d.Pipeline, aliases, prog)
			if err := applyLimits(d.Pipeline, prog, &out); err != nil {
				return Pipeline{}, err
			}
			return out, nil
		}
	}
	if name == "" {
		for _, d := range prog.Decls {
			if d.Pipeline != nil && d.Pipeline.Internal {
				return Pipeline{}, fmt.Errorf("runtime: %s %q is internal — run a workflow alias of it, or call it from a test", d.Pipeline.Kind, d.Pipeline.Name)
			}
		}
		return Pipeline{}, fmt.Errorf("runtime: no pipeline declared in program")
	}
	return Pipeline{}, fmt.Errorf("runtime: pipeline %q not found", name)
}

// checkRebindings refuses a pipeline whose body (every fragment of a
// partial one) declares one input/const/var/mem name twice
// (ast.Pipeline.Rebindings): one declaration would silently replace the
// other. lint.checkRebindings reports the same, with both positions — the
// positions here carry no file name for an imported fragment, so the error
// names none.
func checkRebindings(p *ast.Pipeline) error {
	rb := p.Rebindings()
	if len(rb) == 0 {
		return nil
	}
	r := rb[0]
	if r.First.Kind == r.Again.Kind {
		return fmt.Errorf("%s %q: %s %q is declared twice — one would silently replace the other; declare it once (`mhl lint` shows where)", p.Kind, p.Name, r.Again.Kind, r.Again.Name)
	}
	return fmt.Errorf("%s %q: %s %q has the name of %s %q — one would silently replace the other; rename one (`mhl lint` shows where)", p.Kind, p.Name, r.Again.Kind, r.Again.Name, r.First.Kind, r.First.Name)
}

// checkBlockLimits refuses a pipeline whose deprecated `repeat:` / `spawn:`
// block carries a limit PipelineFromAST cannot read
// (ast.Pipeline.BlockLimitProblems): `mhl run` does not lint, and running
// it anyway would silently drop the limit — a computed max_iterations left
// the loop with no ceiling. lint.checkBlockLimits reports the same, with
// the position.
func checkBlockLimits(p *ast.Pipeline) error {
	problems := p.BlockLimitProblems()
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("%s %q: %s (`mhl lint` shows where)", p.Kind, p.Name, problems[0].Message)
}

// repeatConfigFromExpr reads a `repeat { stop_when, max_iterations }`
// property's object literal — grouping a `loop pipeline`'s two repeat-policy
// fields under one marker, the same way `checkpoint: { ... }` already groups
// its own, instead of leaving them loose directly in the pipeline body.
// Either field may be absent (stopWhen stays nil, maxIterations stays 0),
// matching how a loop with no explicit ceiling or condition already behaved
// before this grouping existed — see Pipeline.StopWhen/MaxIterations's doc
// comment.
func repeatConfigFromExpr(e *ast.Expr) (stopWhen *ast.Expr, maxIterations int) {
	obj := ast.BareObject(e)
	if obj == nil {
		return nil, 0
	}
	for _, f := range obj.Fields {
		key := ""
		switch {
		case f.KeyIdent != nil:
			key = *f.KeyIdent
		case f.KeyStr != nil:
			key = *f.KeyStr
		}
		switch key {
		case "stop_when":
			stopWhen = f.Value
		case "max_iterations":
			if n, ok := ast.NumberValue(f.Value); ok {
				maxIterations = int(n)
			}
		}
	}
	return stopWhen, maxIterations
}

// spawnConfigFromExpr reads a `spawn { max_concurrency: N }` block. An
// absent, non-numeric, or non-positive value leaves MaxConcurrency at 0,
// which the interpreter reads as "use the default".
func spawnConfigFromExpr(e *ast.Expr) SpawnConfig {
	cfg := SpawnConfig{}
	obj := ast.BareObject(e)
	if obj == nil {
		return cfg
	}
	for _, f := range obj.Fields {
		key := ""
		switch {
		case f.KeyIdent != nil:
			key = *f.KeyIdent
		case f.KeyStr != nil:
			key = *f.KeyStr
		}
		if key == "max_concurrency" {
			if n, ok := ast.NumberValue(f.Value); ok && n > 0 {
				cfg.MaxConcurrency = int(n)
			}
		}
	}
	return cfg
}

// contextConfigFromExpr reads a `context: { source, require }` property's
// object literal via the shared ast literal readers, the same way
// spawnConfigFromExpr does. A bare `context: {}` (or an
// unreadable value) still returns a non-nil config with Source defaulting to
// "latest" — the block's mere presence is what opts the pipeline into the
// `context.*` accessor.
func contextConfigFromExpr(e *ast.Expr) *ContextConfig {
	cfg := &ContextConfig{Source: "latest"}
	obj := ast.BareObject(e)
	if obj == nil {
		return cfg
	}
	for _, f := range obj.Fields {
		key := ""
		switch {
		case f.KeyIdent != nil:
			key = *f.KeyIdent
		case f.KeyStr != nil:
			key = *f.KeyStr
		}
		switch key {
		case "source":
			if s, ok := ast.StringValue(f.Value); ok && s != "" {
				cfg.Source = s
			}
		case "require":
			if b, ok := ast.BoolValue(f.Value); ok {
				cfg.Require = b
			}
		}
	}
	return cfg
}

// notePause records step in PauseSteps when its body calls pause(...).
func (p *Pipeline) notePause(step *ast.Step) {
	if ast.CallsPause(step.Body) {
		p.PauseSteps = append(p.PauseSteps, step.Name)
	}
}

// CanPause reports whether a run may suspend for a human: a step calls
// pause(...), or a stage input has no default. A caller that cannot resume a
// run (MCP tools/call) cannot see such a run through.
func (p Pipeline) CanPause() bool {
	if len(p.PauseSteps) > 0 {
		return true
	}
	for _, in := range p.Inputs {
		if in.Stage != "" && in.Required() {
			return true
		}
	}
	return false
}

// inNamedStage records that step (or group) name belongs to named stage
// stage — the first such name being where `goto <stage>` enters it. A no-op
// for stage "".
func (p *Pipeline) inNamedStage(stage, name string) {
	if stage == "" {
		return
	}
	if p.StageOf == nil {
		p.StageOf, p.StageEntry = map[string]string{}, map[string]string{}
	}
	p.StageOf[name] = stage
	if _, ok := p.StageEntry[stage]; !ok {
		p.StageEntry[stage] = name
	}
}

// StageTarget resolves a goto target: a named stage's name is its
// first member; anything else is returned unchanged.
func (p Pipeline) StageTarget(target string) string {
	if entry, ok := p.StageEntry[target]; ok {
		return entry
	}
	return target
}

// NamedStage is one named stage of a pipeline — a fragment's header stage
// (ast.Stage), not a Stage of execution — as a caller sees it: its
// name and every step that runs in it — top-level steps, a parallel group's
// branches and merge — in order.
type NamedStage struct {
	Name  string   `json:"name"`
	Steps []string `json:"steps"`
}

// NamedStages lists the pipeline's named stages in run order; nil
// without any.
func (p Pipeline) NamedStages() []NamedStage {
	if len(p.StageOf) == 0 {
		return nil
	}
	var out []NamedStage
	for _, unit := range p.Stages {
		name := p.StageOf[unit.Name]
		if name == "" {
			continue
		}
		if len(out) == 0 || out[len(out)-1].Name != name {
			out = append(out, NamedStage{Name: name})
		}
		last := &out[len(out)-1]
		last.Steps = append(last.Steps, unit.Steps...)
		if unit.Merge != "" {
			last.Steps = append(last.Steps, unit.Merge)
		}
	}
	return out
}

// StageNameOf is the named stage step runs in, nil when none — the
// value a hook's StepContext.stage and a step event carry.
func (p Pipeline) StageNameOf(step string) any {
	if name, ok := p.StageOf[step]; ok {
		return name
	}
	return nil
}

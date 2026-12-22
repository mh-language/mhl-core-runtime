package execsvc

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/engine/interpreter"
	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/flow"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

// Inspection is the static plan of a pipeline/workflow — everything Run would
// do up to executing a step: which steps run, in what order, which are
// concurrent, the input contract, the checkpoint policy, and whether a
// result projection is declared. It executes nothing: no session directory,
// no agent calls, no memory or state writes.
type Inspection struct {
	Pipeline      string         `json:"pipeline"`
	File          string         `json:"file,omitempty"`
	Kind          string         `json:"kind"` // "pipeline" | "workflow"
	Loop          bool           `json:"loop,omitempty"`
	MaxIterations int            `json:"max_iterations,omitempty"`
	Steps         []string       `json:"steps"`
	Stages        []InspectStage `json:"stages"`
	// NamedStages are the fragments' header stages (runtime.NamedStage) —
	// named phases, not the units of execution Stages lists.
	NamedStages   []runtime.NamedStage `json:"named_stages,omitempty"`
	Inputs        []InspectInput       `json:"inputs,omitempty"`
	MissingInputs []string             `json:"missing_inputs,omitempty"`
	UnknownInputs []string             `json:"unknown_inputs,omitempty"`
	// InvalidInputs lists supplied values that fail their declared `input
	// name: Type` — the same coercion/type check Run performs, so a dry-run
	// catches `--input count=abc` for `input count: number` before a real run
	// would. One human-readable message per bad input.
	InvalidInputs []string          `json:"invalid_inputs,omitempty"`
	Checkpoint    InspectCheckpoint `json:"checkpoint"`
	StepTimeouts  map[string]string `json:"step_timeouts,omitempty"`
	// Limits is the `limits` policy the declaration applies, and
	// LimitSources every value a `limits` declaration gave StepTimeouts /
	// MaxIterations, with where it came from (runtime.LimitSource). Both
	// empty for a pipeline that uses no `limits`.
	Limits              string                `json:"limits,omitempty"`
	LimitSources        []runtime.LimitSource `json:"limit_sources,omitempty"`
	HasOutputProjection bool                  `json:"has_output_projection"`
	// Goto lists the `goto <target>` edges declared in the pipeline's step
	// bodies (a workflow only). Whether each target resolves is a lint
	// concern; this is the static control-flow graph.
	Goto []InspectGoto `json:"goto,omitempty"`
}

// InspectStage is one execution unit — a lone step, or a `parallel` group.
type InspectStage struct {
	Name     string   `json:"name"`
	Steps    []string `json:"steps"`
	Parallel bool     `json:"parallel,omitempty"`
	// Merge is a parallel group's merge step name ("<group>.merge"), when
	// it declares one.
	Merge string `json:"merge,omitempty"`
}

// InspectGoto is one `goto` edge: From is the step it appears in, To its
// target step name.
type InspectGoto struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// InspectInput is one declared `input name: Type`, with whether the caller
// supplied a value.
type InspectInput struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Supplied bool   `json:"supplied"`
	// Stage is the named stage a stage input belongs to: the run asks for
	// it on entering that stage, so it is never in MissingInputs.
	Stage string `json:"stage,omitempty"`
	// Doc is the input's `///` documentation.
	Doc string `json:"doc,omitempty"`
}

// InspectCheckpoint is the resolved checkpoint policy.
type InspectCheckpoint struct {
	Enabled  bool   `json:"enabled"`
	Strategy string `json:"strategy,omitempty"`
	Storage  string `json:"storage,omitempty"`
	TTL      string `json:"ttl,omitempty"`
}

// Inspect parses the program in req (Program or Source), resolves imports,
// selects the pipeline, and returns its static plan. req.Inputs is checked
// against the input contract — presence (MissingInputs/UnknownInputs) and
// declared value types (InvalidInputs), the same pure check Run runs — but
// nothing is executed; req.Resume/Session/BaseDir and every execution-only
// field are ignored.
func Inspect(req Request) (*Inspection, error) {
	prog := req.Program
	file := req.File
	if prog == nil {
		if req.Source == "" {
			return nil, fmt.Errorf("execsvc: neither Program nor Source given")
		}
		if file == "" {
			file = req.Source
		}
		src, err := os.ReadFile(req.Source)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", req.Source, err)
		}
		prog, err = parser.ParseCached(req.Source, string(src))
		if err != nil {
			return nil, fmt.Errorf("parsing %s: %w", req.Source, err)
		}
		if err := interpreter.ResolveImports(file, prog); err != nil {
			return nil, err
		}
	}

	pipeline, err := runtime.FindPipeline(prog, req.Workflow)
	if err != nil {
		return nil, err
	}

	interpreter.CheckSessionExtensions(prog)

	ins := &Inspection{
		Pipeline:            pipeline.Name,
		File:                file,
		Kind:                pipelineKindLabel(prog, pipeline.Decl),
		Loop:                pipeline.Loop,
		MaxIterations:       pipeline.MaxIterations,
		Limits:              pipeline.Limits,
		LimitSources:        pipeline.LimitSources,
		Steps:               pipeline.Steps,
		HasOutputProjection: pipeline.Output != nil,
		Checkpoint: InspectCheckpoint{
			Enabled:  pipeline.Checkpoint.Enabled,
			Strategy: pipeline.Checkpoint.Strategy,
			Storage:  pipeline.Checkpoint.Storage,
		},
	}
	if pipeline.Checkpoint.TTL > 0 {
		ins.Checkpoint.TTL = HumanDuration(pipeline.Checkpoint.TTL)
	}
	ins.Goto = collectPipelineGotos(prog, pipeline.Decl)
	ins.NamedStages = pipeline.NamedStages()
	for _, s := range pipeline.Stages {
		ins.Stages = append(ins.Stages, InspectStage{Name: s.Name, Steps: s.Steps, Parallel: s.Parallel, Merge: s.Merge})
	}
	for name, d := range pipeline.StepTimeouts {
		if ins.StepTimeouts == nil {
			ins.StepTimeouts = map[string]string{}
		}
		ins.StepTimeouts[name] = HumanDuration(d)
	}
	for _, in := range pipeline.Inputs {
		_, supplied := req.Inputs[in.Name]
		ins.Inputs = append(ins.Inputs, InspectInput{Name: in.Name, Type: in.Type.String(), Supplied: supplied, Stage: in.Stage, Doc: in.Doc})
	}

	if err := pipeline.ValidateInputs(req.Inputs); err != nil {
		var bad *runtime.InvalidInputsError
		if errors.As(err, &bad) {
			ins.MissingInputs = bad.Missing
			ins.UnknownInputs = bad.Unknown
		} else {
			return nil, err
		}
	}
	if _, errs := coerceInputs(pipeline, req.Inputs); len(errs) > 0 {
		for _, e := range errs {
			ins.InvalidInputs = append(ins.InvalidInputs, e.Error())
		}
	}
	return ins, nil
}

// pipelineKindLabel reports "workflow" or "pipeline" for the named
// declaration; defaults to "pipeline" if not found (FindPipeline already
// vouched for it).
func pipelineKindLabel(prog *ast.Program, name string) string {
	for _, d := range prog.Decls {
		if d.Pipeline != nil && d.Pipeline.Name == name {
			if d.Pipeline.IsWorkflow() {
				return "workflow"
			}
			return "pipeline"
		}
	}
	return "pipeline"
}

// HumanDuration renders a duration as a `.mh` duration literal — one integer
// in the largest unit that divides it exactly: "30d", "12h", "3m", "90s",
// "500ms". Only a sub-millisecond remainder (which no literal can express)
// falls back to the Go form. The `--dry-run` plan and the MCP workflow
// manifest both use it.
func HumanDuration(d time.Duration) string {
	if d == 0 {
		return "0s"
	}
	for _, u := range []struct {
		unit   time.Duration
		suffix string
	}{
		{24 * time.Hour, "d"}, {time.Hour, "h"}, {time.Minute, "m"}, {time.Second, "s"}, {time.Millisecond, "ms"},
	} {
		if d%u.unit == 0 {
			return fmt.Sprintf("%d%s", d/u.unit, u.suffix)
		}
	}
	return d.String()
}

// collectPipelineGotos walks the named pipeline's step bodies (recursing into
// if/while/for/try) and returns every `goto` edge, in source order.
func collectPipelineGotos(prog *ast.Program, name string) []InspectGoto {
	var out []InspectGoto
	for _, d := range prog.Decls {
		if d.Pipeline == nil || d.Pipeline.Name != name {
			continue
		}
		routes := flow.Routes(d.Pipeline)
		for _, m := range d.Pipeline.Body {
			from, body := "", []*ast.Statement(nil)
			switch {
			case m.Route != nil && m.Route.Entry:
				// The entry route runs as the first stage: its arms are its gotos.
				for _, a := range m.Route.Arms {
					if a.Fail == nil {
						out = append(out, InspectGoto{From: m.Route.Name, To: a.Target})
					}
				}
				continue
			case m.Step != nil:
				from, body = m.Step.Name, m.Step.Body
			case m.Parallel != nil && m.Parallel.Merge != nil:
				// A group's merge may leave it with a goto: the edge is the group's.
				from, body = m.Parallel.Name, m.Parallel.Merge.Body
			default:
				continue
			}
			for _, t := range flow.GotoTargets(body, routes) {
				out = append(out, InspectGoto{From: from, To: t})
			}
		}
	}
	return out
}

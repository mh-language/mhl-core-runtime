package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/execsvc"
	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
)

// runJSON is the machine-readable shape `mhl run --format json` writes exactly
// once, on success or failure. Consumers key on `ok`; the failure fields
// (`error`, `kind`, `step`, `hint`, `missing`, `unknown`, `invalid`) are absent on
// success and the run fields (`vars`, `executed`, ...) absent on failure.
type runJSON struct {
	OK       bool   `json:"ok"`
	Pipeline string `json:"pipeline,omitempty"`
	Session  string `json:"session,omitempty"`
	File     string `json:"file,omitempty"`

	// success
	Executed    []string `json:"executed,omitempty"`
	Skipped     []string `json:"skipped,omitempty"`
	Resumed     bool     `json:"resumed,omitempty"`
	Paused      bool     `json:"paused,omitempty"`
	PauseReason any      `json:"pause_reason,omitempty"`
	// Awaiting is the gate a paused run waits at (`pause(..., decision: T)`):
	// resume with `--resume --decision <json>` of that type.
	Awaiting *execsvc.Awaiting `json:"awaiting,omitempty"`
	// AwaitingInputs is the stage a paused run waits to be given inputs
	// for: resume with `--resume --input name=value` for each of them.
	AwaitingInputs *execsvc.AwaitingInputs `json:"awaiting_inputs,omitempty"`
	Broke          bool                    `json:"broke,omitempty"`
	BreakReason    any                     `json:"break_reason,omitempty"`
	Loop           bool                    `json:"loop,omitempty"`
	Iterations     int                     `json:"iterations,omitempty"`
	TerminalReason string                  `json:"terminal_reason,omitempty"`
	Vars           map[string]any          `json:"vars,omitempty"`

	// failure
	Error   string   `json:"error,omitempty"`
	Kind    string   `json:"kind,omitempty"`
	Step    string   `json:"step,omitempty"`
	Hint    string   `json:"hint,omitempty"`
	Missing []string `json:"missing,omitempty"`
	// Stage is set on an invalid_inputs failure of a resume that did not
	// give a stage's inputs: the run is still paused there, resumable.
	Stage   string   `json:"stage,omitempty"`
	Unknown []string `json:"unknown,omitempty"`
	// Invalid names the inputs given a value not of their declared type
	// (runtime.InputValueError).
	Invalid []string `json:"invalid,omitempty"`
	// Guard names the check that refused a step's agent call (kind
	// "guardrail"); its reason is in error.
	Guard *guardJSON `json:"guard,omitempty"`
	// Resumable is set on an invalid_inputs failure of a resume: nothing
	// ran, so the run is still where it stopped and can be resumed again.
	Resumable bool `json:"resumable,omitempty"`

	// diagnostics captured off the run's output stream (step / log() lines).
	Log string `json:"log,omitempty"`
}

// guardJSON is the guard check behind a "guardrail" failure.
type guardJSON struct {
	Agent string `json:"agent"`
	Phase string `json:"phase"`
	Check string `json:"check"`
}

// writeRunJSON emits the single JSON object for a `mhl run --format json`
// invocation. logText is whatever the run wrote to its output stream.
func writeRunJSON(out io.Writer, res *execsvc.Result, runErr error, file, logText string) {
	rj := runJSON{File: file, Log: auth.Redact(logText)}

	if runErr != nil {
		rj.OK = false
		rj.Error = auth.Redact(runErr.Error())
		classifyRunError(&rj, runErr)
		if res != nil {
			rj.Pipeline = res.PipelineName
			rj.Session = res.SessionID
		}
	} else {
		rj.OK = true
		rj.Pipeline = res.PipelineName
		rj.Session = res.SessionID
		rj.Executed = res.Executed
		rj.Skipped = res.Skipped
		rj.Resumed = res.Resumed
		rj.Paused = res.Paused
		rj.PauseReason = runtime.RedactValue(res.PauseReason)
		rj.Awaiting = res.Awaiting
		rj.AwaitingInputs = res.AwaitingInputs
		rj.Broke = res.Broke
		rj.BreakReason = runtime.RedactValue(res.BreakReason)
		rj.Loop = res.Loop
		rj.Iterations = res.Iterations
		rj.TerminalReason = auth.Redact(res.TerminalReason)
		rj.Vars = runtime.RedactVars(res.Vars)
	}

	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rj)
}

// classifyRunError fills kind / step / hint / missing / unknown from the
// typed errors internal/engine/runtime returns.
func classifyRunError(rj *runJSON, err error) {
	var stepErr *runtime.StepError
	if errors.As(err, &stepErr) {
		rj.Step = stepErr.Step
		if stepErr.Pipeline != "" && rj.Pipeline == "" {
			rj.Pipeline = stepErr.Pipeline
		}
		switch stepErr.Kind {
		case "timeout":
			rj.Kind = "step_timeout"
			rj.Hint = "the step exceeded its `timeout` clause; raise it, or bound the slow operation itself. The budget is per attempt, never persisted."
		case "cancelled":
			rj.Kind = "cancelled"
			rj.Hint = "the run's context ended — a caller cancellation or a server-side drain/shutdown. A checkpoint was saved if per-step checkpointing is enabled; `mhl run --resume` continues it."
		case "guardrail":
			rj.Kind = "guardrail"
			rj.Hint = "an agent's `guard:` check refused its prompt (input) or every response it got (output) — see `error` for the reason. `retry_on: [\"guardrail\"]` asks again on a refused response; `mhl run --resume` re-enters this step."
			var refused *runtime.GuardrailError
			if errors.As(err, &refused) {
				rj.Guard = &guardJSON{Agent: refused.Agent, Phase: refused.Phase, Check: refused.Check}
			}
		case "max_step_visits":
			rj.Kind = "goto_cycle"
			rj.Hint = "a `goto` cycle revisited this step with no `break` to escape it. Add a terminating condition, or a `break`, so the cycle can end."
		default:
			rj.Kind = "step_failed"
			rj.Hint = "the step raised fail() or an operation errored — see `error`. `mhl run --resume` re-enters this step."
		}
		return
	}

	var contract *runtime.OutputContractError
	if errors.As(err, &contract) {
		rj.Kind = "output_contract"
		rj.Pipeline = contract.Pipeline
		rj.Hint = "every step ran, but the `output:` projection does not match the declared result type; fix the projection or the type."
		return
	}

	var badFrom *execsvc.ResumeFromError
	if errors.As(err, &badFrom) {
		rj.Kind = "invalid_from"
		rj.Hint = "--from names a stage of the workflow (`partial workflow X stage Name`) and redoes it in a stopped run: resume with --resume --from <stage>, without --decision."
		return
	}

	var badDecision *execsvc.DecisionError
	if errors.As(err, &badDecision) {
		rj.Kind = "invalid_decision"
		rj.Hint = "a decision answers the gate a paused run waits at (`awaiting` in its result): resume with --decision '<json>' of that type, or without --decision when it is not waiting for one."
		return
	}

	var badValue *runtime.InputValueError
	if errors.As(err, &badValue) {
		rj.Kind = "invalid_inputs"
		rj.Pipeline = badValue.Pipeline
		rj.Invalid = []string{badValue.Input}
		rj.Stage = badValue.Stage
		rj.Resumable = badValue.Resumable
		rj.Hint = fmt.Sprintf("give %q a value of type %s.", badValue.Input, badValue.Type)
		switch {
		case strings.HasSuffix(badValue.Type, "[]"):
			rj.Hint = fmt.Sprintf("give %q a %s value as a JSON list, e.g. --input %s='[\"a\", \"b\"]'.", badValue.Input, badValue.Type, badValue.Input)
		case strings.HasPrefix(badValue.Type, "{"):
			rj.Hint = fmt.Sprintf("give %q a %s value as a JSON object.", badValue.Input, badValue.Type)
		}
		if badValue.Resumable {
			rj.Hint += " Nothing ran: resume again with the corrected input."
		}
		return
	}

	var badInputs *runtime.InvalidInputsError
	if errors.As(err, &badInputs) {
		rj.Kind = "invalid_inputs"
		rj.Pipeline = badInputs.Pipeline
		rj.Missing = badInputs.Missing
		rj.Unknown = badInputs.Unknown
		rj.Hint = "pass every declared input with --input key=value and drop any the pipeline does not declare."
		if badInputs.Stage != "" {
			rj.Stage = badInputs.Stage
			rj.Hint = fmt.Sprintf("the run waits for the inputs of stage %q (`awaiting_inputs` in its result): resume with --input key=value for each missing one.", badInputs.Stage)
		}
		return
	}

	switch {
	case errors.Is(err, runtime.ErrCheckpointDefinitionMismatch):
		rj.Kind = "definition_mismatch"
		rj.Hint = "the pipeline changed since the checkpoint. Re-run with `--resume --force`, restore the original .mh, or drop --resume."
	case errors.Is(err, runtime.ErrCheckpointSchemaTooNew):
		rj.Kind = "state_schema_too_new"
		rj.Hint = "the checkpoint was written by a newer mhl; upgrade this binary or start a fresh run."
	default:
		rj.Kind = "other"
	}
}

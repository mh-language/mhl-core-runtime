// Package playground adapts MHL's parser, linter and execution service to a
// single-file browser editor.
package playground

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mh-language/mhl-core-runtime/internal/engine/interpreter"
	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/execsvc"
	"github.com/mh-language/mhl-core-runtime/internal/features/memory"
	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

const file = "playground.mh"
const maxOutput = 64 * 1024

// Request describes an editor run. Inputs have the same shape as CLI JSON inputs.
type Request struct {
	Source   string         `json:"source"`
	Mode     string         `json:"mode"`
	Inputs   map[string]any `json:"inputs"`
	Resume   bool           `json:"resume"`
	Decision any            `json:"decision"`
}

// Result contains runtime output independently of the lesson's reference output.
type Result struct {
	Log            string                  `json:"log"`
	State          string                  `json:"state"`
	Error          string                  `json:"error,omitempty"`
	Findings       []lint.Finding          `json:"findings,omitempty"`
	Vars           map[string]any          `json:"vars,omitempty"`
	Reason         any                     `json:"reason,omitempty"`
	Awaiting       *execsvc.Awaiting       `json:"awaiting,omitempty"`
	AwaitingInputs *execsvc.AwaitingInputs `json:"awaitingInputs,omitempty"`
	Iterations     int                     `json:"iterations,omitempty"`
}

// Session owns the last paused execution. A new run replaces its checkpoints.
type Session struct {
	id     string
	state  *runtime.MemoryStateStore
	loop   *runtime.MemoryLoopStateStore
	paused bool
}

// Run checks the edited source, then executes it with the native MHL engine.
func (s *Session) Run(ctx context.Context, req Request) (result Result) {
	var out output
	defer func() { result.Log = out.String() }()
	fail := func(err error) Result {
		result.State = "error"
		result.Error = err.Error()
		return result
	}

	if !req.Resume {
		*s = Session{id: runtime.NewSessionID(), state: runtime.NewMemoryStateStore(), loop: runtime.NewMemoryLoopStateStore()}
	} else if !s.paused {
		return fail(errors.New("there is no paused run in this session"))
	}

	result.Findings = lint.Source(file, req.Source)
	for _, finding := range result.Findings {
		if !finding.IsWarning() {
			result.State = "invalid"
			return result
		}
	}
	program, err := parser.Parse(req.Source)
	if err != nil {
		return fail(err)
	}
	if err := interpreter.ResolveImports(file, program); err != nil {
		return fail(err)
	}

	switch req.Mode {
	case "test":
		tests, err := interpreter.RunTests(program, file, &out, memory.NewKVStore(), memory.NewJSONStore())
		if err != nil {
			return fail(err)
		}
		if len(tests) == 0 {
			return fail(errors.New("no test declarations found"))
		}
		result.State = "completed"
		for _, test := range tests {
			fmt.Fprintln(&out, "test", test.Name)
			for _, block := range test.Describes {
				fmt.Fprintln(&out, "  describe", block.Name)
				for _, assertion := range block.Assertions {
					switch {
					case assertion.Skipped:
						fmt.Fprintln(&out, "    SKIP", assertion.Call, assertion.Detail)
					case assertion.Passed:
						fmt.Fprintln(&out, "    PASS", assertion.Call)
					default:
						fmt.Fprintln(&out, "    FAIL", assertion.Call, assertion.Detail)
						result.State = "failed"
					}
				}
			}
		}
	case "run":
		run, err := execsvc.Run(execsvc.Request{
			Context: ctx, Program: program, File: file, Inputs: req.Inputs, Resume: req.Resume, Decision: req.Decision,
			Session: s.id, StateStore: s.state, LoopStateStore: s.loop, Out: &out, NoCache: true,
		})
		if err != nil {
			return fail(err)
		}
		s.paused = run.Paused
		result.State = "completed"
		result.Vars = run.Vars
		result.Iterations = run.Iterations
		if run.Paused {
			result.State, result.Reason, result.Awaiting = "paused", run.PauseReason, run.Awaiting
			result.AwaitingInputs = run.AwaitingInputs
		} else if run.Broke {
			result.State, result.Reason = "broke", run.BreakReason
		}
	default:
		return fail(fmt.Errorf("unknown execution mode %q", req.Mode))
	}
	return result
}

// output keeps verbose runs from flooding the editor.
type output struct {
	builder   strings.Builder
	truncated bool
}

func (o *output) Write(data []byte) (int, error) {
	length := len(data)
	if remaining := maxOutput - o.builder.Len(); length > remaining {
		data = data[:remaining]
		o.truncated = true
	}
	o.builder.Write(data)
	return length, nil
}

func (o *output) String() string {
	if o.truncated {
		return o.builder.String() + "\n[…]"
	}
	return o.builder.String()
}

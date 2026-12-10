package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/mh-language/mhl-core-runtime/internal/execsvc"
	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

// dryRunScope is the fixed disclaimer every --dry-run output carries: it says
// what was and was not checked, so nobody reads the plan as a prediction of a
// model-dependent run.
const dryRunScope = "dry-run: validated parse, imports, lint and the input contract (names and declared value types), and projected the static step plan. No step ran, no agent or tool was called, and any branching that depends on a step's output is not evaluated."

// dryRunPipeline validates file and prints its static plan without executing
// anything. It exits non-zero when lint finds a problem or the input contract
// is not satisfied.
func dryRunPipeline(out io.Writer, file, workflow string, inputs map[string]any, format string) error {
	findings := lint.File(file)

	ins, err := execsvc.Inspect(execsvc.Request{Source: file, Workflow: workflow, Inputs: inputs})
	if err != nil {
		if format == "json" {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			_ = enc.Encode(map[string]any{"ok": false, "dry_run": true, "file": file, "error": err.Error(), "note": dryRunScope})
		}
		return err
	}

	warnings := make([]string, 0, len(findings))
	lintErrors := 0
	for _, f := range findings {
		msg := f.Message
		if f.IsWarning() {
			msg = "warning: " + msg // listed, but not a problem: it does not block
		} else {
			lintErrors++
		}
		if f.Line > 0 {
			warnings = append(warnings, fmt.Sprintf("%s:%d:%d %s", f.File, f.Line, f.Column, msg))
		} else {
			warnings = append(warnings, fmt.Sprintf("%s %s", f.File, msg))
		}
	}
	problems := lintErrors + len(ins.MissingInputs) + len(ins.UnknownInputs) + len(ins.InvalidInputs)
	blocked := problems > 0

	if format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(struct {
			OK       bool     `json:"ok"`
			DryRun   bool     `json:"dry_run"`
			Warnings []string `json:"warnings,omitempty"`
			Note     string   `json:"note"`
			*execsvc.Inspection
		}{OK: !blocked, DryRun: true, Warnings: warnings, Note: dryRunScope, Inspection: ins})
		if blocked {
			return fmt.Errorf("dry-run found %d problem(s)", problems)
		}
		return nil
	}

	printDryRunText(out, ins, warnings)
	if blocked {
		return fmt.Errorf("dry-run found %d problem(s)", problems)
	}
	return nil
}

func printDryRunText(out io.Writer, ins *execsvc.Inspection, warnings []string) {
	kind := ins.Kind
	if ins.Loop {
		kind = "loop " + kind
	}
	fmt.Fprintf(out, "%s %s  (%s)\n", kind, ins.Pipeline, ins.File)

	fmt.Fprintf(out, "  steps (%d):\n", len(ins.Steps))
	for i, st := range ins.Stages {
		if st.Parallel {
			line := fmt.Sprintf("    %2d. parallel %s: %v", i+1, st.Name, st.Steps)
			if st.Merge != "" {
				line += " → merge"
			}
			fmt.Fprintln(out, line)
		} else {
			line := fmt.Sprintf("    %2d. %s", i+1, st.Name)
			if d, ok := ins.StepTimeouts[st.Name]; ok {
				line += "  (timeout " + d + ")"
			}
			fmt.Fprintln(out, line)
		}
	}

	if len(ins.Inputs) > 0 {
		fmt.Fprintln(out, "  inputs:")
		for _, in := range ins.Inputs {
			mark := " "
			if in.Supplied {
				mark = "x"
			}
			fmt.Fprintf(out, "    [%s] %s: %s\n", mark, in.Name, in.Type)
		}
	}
	if len(ins.MissingInputs) > 0 {
		fmt.Fprintf(out, "  MISSING inputs: %v\n", ins.MissingInputs)
	}
	if len(ins.UnknownInputs) > 0 {
		fmt.Fprintf(out, "  UNKNOWN inputs: %v\n", ins.UnknownInputs)
	}
	if len(ins.InvalidInputs) > 0 {
		fmt.Fprintln(out, "  INVALID inputs:")
		for _, m := range ins.InvalidInputs {
			fmt.Fprintf(out, "    ! %s\n", m)
		}
	}

	cp := ins.Checkpoint
	if cp.Enabled {
		line := "  checkpoint: enabled"
		if cp.Strategy != "" {
			line += " (" + cp.Strategy
			if cp.TTL != "" {
				line += ", ttl " + cp.TTL
			}
			line += ")"
		}
		fmt.Fprintln(out, line)
	} else {
		fmt.Fprintln(out, "  checkpoint: disabled")
	}
	if ins.Loop && ins.MaxIterations > 0 {
		fmt.Fprintf(out, "  max iterations: %d\n", ins.MaxIterations)
	}
	printDryRunLimits(out, ins)
	if ins.HasOutputProjection {
		fmt.Fprintln(out, "  output: explicit projection declared")
	}
	if len(ins.NamedStages) > 0 {
		fmt.Fprintln(out, "  stages:")
		for _, st := range ins.NamedStages {
			fmt.Fprintf(out, "    %s: %s\n", st.Name, strings.Join(st.Steps, ", "))
		}
	}
	if len(ins.Goto) > 0 {
		fmt.Fprintln(out, "  goto edges:")
		for _, g := range ins.Goto {
			fmt.Fprintf(out, "    %s -> %s\n", g.From, g.To)
		}
	}

	if len(warnings) > 0 {
		fmt.Fprintf(out, "  lint (%d):\n", len(warnings))
		for _, w := range warnings {
			fmt.Fprintf(out, "    ! %s\n", w)
		}
	}
	fmt.Fprintln(out, dryRunScope)
}

// printDryRunLimits lists the values `limits` declarations gave the plan,
// each with its source — nothing at all for a pipeline that uses none.
func printDryRunLimits(out io.Writer, ins *execsvc.Inspection) {
	if ins.Limits == "" && len(ins.LimitSources) == 0 {
		return
	}
	head := "  limits:"
	if ins.Limits != "" {
		head = "  limits " + ins.Limits + ":"
	}
	fmt.Fprintln(out, head)
	if len(ins.LimitSources) == 0 {
		fmt.Fprintln(out, "    (no value used: every step and the ceiling are written literally)")
		return
	}
	for _, src := range ins.LimitSources {
		what := fmt.Sprintf("max iterations %d", ins.MaxIterations)
		if src.Limit == "timeout" {
			what = fmt.Sprintf("%s: timeout %s", src.Target, ins.StepTimeouts[src.Target])
		}
		from := src.Ref
		if src.From != "" {
			from += " (" + src.From + ")"
		}
		fmt.Fprintf(out, "    %-28s %s\n", what, from)
	}
}

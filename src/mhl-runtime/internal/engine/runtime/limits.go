package runtime

import (
	"fmt"
	"os"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// LimitSource records one value a `limits` declaration (ast.Limits) gave
// the pipeline, for a dry-run to say where it came from.
type LimitSource struct {
	// Target is the step or parallel group a timeout caps; "" for the
	// loop's iteration ceiling.
	Target string `json:"target,omitempty"`
	// Limit is "timeout" or "max_iterations".
	Limit string `json:"limit"`
	// Ref is the value's name in its declaration: `Polling.timeouts.deploy`.
	Ref string `json:"ref"`
	// From is "" for a literal, else the variable read, or "<NAME> unset,
	// default" when its env() default was used.
	From string `json:"from,omitempty"`
}

// applyLimits gives out the values p takes from `limits` declarations: a
// step's or group's `timeout Polling.timeouts.x` reference, and — through
// the `limits Polling` header clause — the policy's `timeouts.default` for
// every step without a `timeout` clause of its own (a group's branches
// included, not the group's barrier) and its `iterations` for a `loop`
// declaration without a `max N` or `repeat { max_iterations }`. A literal
// written on the declaration always wins over the policy.
//
// This is the only place a limit's env() is read (os.LookupEnv, once per
// FindPipeline, i.e. per run or resume), and only for a value p actually
// uses: a variable that is set but not a valid value, or unset without a
// default, fails here, before any step runs — never a silent fallback. A
// pipeline that uses no `limits` is left exactly as PipelineFromAST built it.
func applyLimits(p *ast.Pipeline, prog *ast.Program, out *Pipeline) error {
	specs := map[string]*ast.LimitsSpec{}
	spec := func(name string) (*ast.LimitsSpec, error) {
		if s, ok := specs[name]; ok {
			return s, nil
		}
		decl := prog.LimitsDecl(name)
		if decl == nil {
			return nil, fmt.Errorf("%s %q: limits %q is not declared", p.Kind, p.Name, name)
		}
		s, problems := ast.ReadLimits(decl)
		if len(problems) > 0 {
			return nil, fmt.Errorf("%s (`mhl lint` shows where)", problems[0].Message)
		}
		specs[name] = &s
		return &s, nil
	}
	setTimeout := func(target string, v *ast.LimitValue) error {
		d, from, err := v.Duration(os.LookupEnv)
		if err != nil {
			return err
		}
		if out.StepTimeouts == nil {
			out.StepTimeouts = make(map[string]time.Duration)
		}
		out.StepTimeouts[target] = d
		out.LimitSources = append(out.LimitSources, LimitSource{Target: target, Limit: "timeout", Ref: v.Ref(), From: from})
		return nil
	}
	timeoutRef := func(target string, ref *ast.LimitRef) error {
		s, err := spec(ref.Limits)
		if err != nil {
			return err
		}
		v, msg := s.Ref(ref.Path)
		if v == nil {
			return fmt.Errorf("%s %q: timeout %s: %s", p.Kind, p.Name, ref, msg)
		}
		return setTimeout(target, v)
	}

	var policy *ast.LimitsSpec
	if p.Limits != "" {
		s, err := spec(p.Limits)
		if err != nil {
			return err
		}
		policy = s
		out.Limits = p.Limits
	}
	step := func(s *ast.Step) error {
		switch {
		case s.TimeoutRef != nil:
			return timeoutRef(s.Name, s.TimeoutRef)
		case s.Timeout != "":
			return nil
		case policy != nil && policy.DefaultTimeout() != nil:
			return setTimeout(s.Name, policy.DefaultTimeout())
		}
		return nil
	}
	if policy != nil && policy.Iterations != nil && out.Loop && out.MaxIterations == 0 {
		n, from, err := policy.Iterations.Count(os.LookupEnv)
		if err != nil {
			return err
		}
		out.MaxIterations = n
		out.LimitSources = append(out.LimitSources, LimitSource{Limit: "max_iterations", Ref: policy.Iterations.Ref(), From: from})
	}
	for _, m := range p.Body {
		switch {
		case m.Step != nil:
			if err := step(m.Step); err != nil {
				return err
			}
		case m.Parallel != nil:
			if m.Parallel.TimeoutRef != nil {
				if err := timeoutRef(m.Parallel.Name, m.Parallel.TimeoutRef); err != nil {
					return err
				}
			}
			for _, s := range m.Parallel.Steps {
				if err := step(s); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

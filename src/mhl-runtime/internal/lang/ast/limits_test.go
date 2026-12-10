package ast_test

import (
	"strings"
	"testing"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

func parseProg(t *testing.T, src string) *ast.Program {
	t.Helper()
	prog, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return prog
}

// The new grammar — a `limits` declaration, the `limits <Name>` header
// clause and `timeout <Name>.timeouts.<entry>` — parses alongside the
// literal clauses, which keep reading exactly as before.
func TestParseLimitsGrammar(t *testing.T) {
	prog := parseProg(t, `limits Polling {
    iterations: env("MAX_CHECKS", 5)
    timeouts: {
        default: env("CHECK_TIMEOUT", 30s)
        deploy: 5m
    }
}

loop workflow Poll max 2 limits Polling {
    step Literal timeout 30s { log("a") }
    step Ref timeout Polling.timeouts.deploy { log("b") }
    parallel G timeout Polling.timeouts.deploy {
        step Branch { log("c") }
    }
    step Plain { log("d") }
}
`)
	if prog.Decls[0].Limits == nil || prog.Decls[0].Limits.Name != "Polling" || len(prog.Decls[0].Limits.Props) != 2 {
		t.Fatalf("limits declaration = %+v", prog.Decls[0].Limits)
	}
	p := prog.Decls[1].Pipeline
	if p.Max != "2" || p.Limits != "Polling" {
		t.Fatalf("header: max %q, limits %q", p.Max, p.Limits)
	}
	lit, ref, group, plain := p.Body[0].Step, p.Body[1].Step, p.Body[2].Parallel, p.Body[3].Step
	if lit.Timeout != "30s" || lit.TimeoutRef != nil {
		t.Errorf("literal: Timeout %q, TimeoutRef %v", lit.Timeout, lit.TimeoutRef)
	}
	if ref.Timeout != "" || ref.TimeoutRef.String() != "Polling.timeouts.deploy" {
		t.Errorf("reference: Timeout %q, TimeoutRef %q", ref.Timeout, ref.TimeoutRef.String())
	}
	if group.TimeoutRef.String() != "Polling.timeouts.deploy" {
		t.Errorf("group reference = %q", group.TimeoutRef.String())
	}
	if plain.Timeout != "" || plain.TimeoutRef != nil {
		t.Errorf("no clause: Timeout %q, TimeoutRef %v", plain.Timeout, plain.TimeoutRef)
	}
}

// `limits` is reserved only where the grammar reads it — a top-level
// declaration and the header clause — so a program using it as a name
// still parses.
func TestLimitsStaysAnOrdinaryName(t *testing.T) {
	prog := parseProg(t, `tool Cfg {
    limits(n: number): number { return n }
}
workflow limits {
    input limits: number = 2
    var cfg = { limits: 3 }
    step S { log(limits + cfg.limits + Cfg.limits(1)) }
}
`)
	if p := prog.Decls[1].Pipeline; p == nil || p.Name != "limits" || p.Limits != "" {
		t.Fatalf("workflow = %+v", prog.Decls[1].Pipeline)
	}
}

func limitsSpec(t *testing.T, src string) (ast.LimitsSpec, []ast.LimitsProblem) {
	t.Helper()
	return ast.ReadLimits(parseProg(t, src).Decls[0].Limits)
}

// Every accepted way to write a value reads to its literal or env() form.
func TestReadLimitsValues(t *testing.T) {
	spec, problems := limitsSpec(t, `limits P {
    iterations: 4
    timeouts: {
        default: 30s
        a: env("A")
        b: env("B", 2m)
        c: env("C", "90s")
        "d": env(name: "D", default: 1h)
    }
}`)
	if len(problems) != 0 {
		t.Fatalf("problems = %+v", problems)
	}
	if spec.Iterations.Literal != "4" || spec.Iterations.Ref() != "P.iterations" {
		t.Errorf("iterations = %+v", spec.Iterations)
	}
	for key, want := range map[string]ast.LimitValue{
		"default": {Literal: "30s"},
		"a":       {Env: "A"},
		"b":       {Env: "B", Default: "2m", HasDefault: true},
		"c":       {Env: "C", Default: "90s", HasDefault: true},
		"d":       {Env: "D", Default: "1h", HasDefault: true},
	} {
		got := spec.Timeouts[key]
		if got == nil || got.Literal != want.Literal || got.Env != want.Env || got.Default != want.Default || got.HasDefault != want.HasDefault {
			t.Errorf("timeouts.%s = %+v, want %+v", key, got, want)
		}
	}
	if spec.DefaultTimeout() != spec.Timeouts["default"] {
		t.Error("DefaultTimeout must be timeouts.default")
	}
}

// Resolution: the variable when set (trimmed), the default when it is unset
// or blank, an error when it is required, or set to something that is not a
// value of the limit's kind.
func TestLimitValueResolution(t *testing.T) {
	spec, _ := limitsSpec(t, `limits P {
    iterations: env("N", 3)
    timeouts: { default: env("T") }
}`)
	env := map[string]string{}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }

	if n, from, err := spec.Iterations.Count(lookup); err != nil || n != 3 || from != "N unset, default" {
		t.Errorf("unset: %d %q %v", n, from, err)
	}
	env["N"] = "  "
	if n, _, err := spec.Iterations.Count(lookup); err != nil || n != 3 {
		t.Errorf("blank: %d %v, want the default", n, err)
	}
	env["N"] = " 8 "
	if n, from, err := spec.Iterations.Count(lookup); err != nil || n != 8 || from != "N" {
		t.Errorf("set: %d %q %v", n, from, err)
	}
	env["N"] = "-1"
	if _, _, err := spec.Iterations.Count(lookup); err == nil || !strings.Contains(err.Error(), `N="-1" is not a positive whole number`) {
		t.Errorf("invalid: %v", err)
	}

	d := spec.DefaultTimeout()
	if _, _, err := d.Duration(lookup); err == nil || !strings.Contains(err.Error(), `T is not set and env("T") has no default`) {
		t.Errorf("required: %v", err)
	}
	env["T"] = "1.5m"
	if got, _, err := d.Duration(lookup); err != nil || got != 90*time.Second {
		t.Errorf("duration: %s %v", got, err)
	}
	env["T"] = "0s"
	if _, _, err := d.Duration(lookup); err == nil {
		t.Error("0s must be refused")
	}
}

package lint_test

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

// lintLimits lints src as a lone main.mh and returns every finding as
// "<line>: <severity> <message>".
func lintLimits(t *testing.T, src string) []string {
	t.Helper()
	main := filepath.Join(t.TempDir(), "main.mh")
	write(t, main, src+"\n")
	var out []string
	for _, f := range lint.File(main) {
		sev := "error"
		if f.Severity == lint.SeverityWarning {
			sev = "warning"
		}
		out = append(out, strconv.Itoa(f.Line)+": "+sev+" "+f.Message)
	}
	return out
}

// A valid policy, applied and referenced, is no finding; neither is a
// literal `timeout` overriding timeouts.default, nor a workflow without
// `loop` applying a policy that has iterations.
func TestLimitsValidProgramHasNoFindings(t *testing.T) {
	got := lintLimits(t, `limits Polling {
    iterations: env("MAX_CHECKS", 5)
    timeouts: {
        default: env("CHECK_TIMEOUT", 30s)
        deploy:  env("DEPLOY_TIMEOUT", "5m")
        smoke:   2m
    }
}

loop workflow Poll limits Polling {
    step Check { log("c") }
}

workflow Release limits Polling {
    step Build timeout 10m { log("b") }
    parallel Smoke timeout Polling.timeouts.smoke {
        step Api { log("a") }
        step Web { log("w") }
    }
    step Deploy timeout Polling.timeouts.deploy { log("d") }
}`)
	if len(got) != 0 {
		t.Fatalf("findings = %q, want none", got)
	}
}

// Each way a policy can be written wrong is reported, against the line that
// writes it.
func TestLimitsDeclarationProblems(t *testing.T) {
	got := strings.Join(lintLimits(t, `limits Polling {
    iterations: 0
    timeouts: {
        default: env("CHECK_TIMEOUT", "abc")
        deploy: 5m
        deploy: 6m
        named: env(name)
        computed: 1 + 2
        secret: env("T", 5s, sensitive: true)
    }
    tokens: 10
    iterations: 3
}

limits Bad {
    timeouts: 30s
}

workflow W {
    step S { log("s") }
}`), "\n")
	for _, want := range []string{
		`2: error limits "Polling": iterations must be a positive whole number (e.g. 5)`,
		`4: error limits "Polling": timeouts.default: the default of env("CHECK_TIMEOUT") must be a positive duration (e.g. 30s, 5m, 2h)`,
		`6: error limits "Polling": timeouts.deploy is declared twice`,
		`7: error limits "Polling": timeouts.named: the variable's name must be a string literal, as in env("NAME", default)`,
		`8: error limits "Polling": timeouts.computed must be a literal or env("NAME", default) — it is read before the run starts, so it cannot be computed`,
		`9: error limits "Polling": timeouts.secret: env() takes no sensitive: here — a limit is not a secret`,
		`11: error limits "Polling": unknown property "tokens" — a limits declaration takes iterations and timeouts`,
		`12: error limits "Polling": iterations is declared twice`,
		`16: error limits "Bad": timeouts must be an object of named durations, e.g. timeouts: { default: 30s, deploy: 5m }`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

// The header clause and each reference must name a declared policy and
// value; a reference to an entry the policy writes but cannot read is not a
// second problem.
func TestLimitsReferenceProblems(t *testing.T) {
	got := strings.Join(lintLimits(t, `limits Polling {
    timeouts: {
        default: 30s
        broken: 0s
    }
}

workflow W limits Nope {
    step A timeout Polling.timeouts.deplyo { log("a") }
    step B timeout Polling.iterations { log("b") }
    step C timeout Other.timeouts.x { log("c") }
    step D timeout Polling.timeouts.broken { log("d") }
    parallel G timeout Polling.timeouts.gone {
        step E { log("e") }
    }
}`), "\n")
	for _, want := range []string{
		`8: error workflow "W": limits "Nope" is not declared`,
		`9: error step "A": timeout Polling.timeouts.deplyo: limits "Polling" declares no timeouts.deplyo`,
		`10: error step "B": timeout Polling.iterations: Polling.iterations does not name a timeout — write Polling.timeouts.<name>`,
		`11: error step "C": timeout Other.timeouts.x: limits "Other" is not declared`,
		`13: error parallel group "G": timeout Polling.timeouts.gone: limits "Polling" declares no timeouts.gone`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, `step "D"`) {
		t.Errorf("a reference to an entry the policy writes but cannot read was reported again:\n%s", got)
	}
}

// A literal ceiling next to a policy with iterations is a warning (the
// literal wins); a policy with iterations is a way for a loop to stop.
func TestLimitsCeilingWarnings(t *testing.T) {
	policy := "limits P {\n    iterations: 5\n}\n"
	both := strings.Join(lintLimits(t, policy+`loop workflow W max 3 limits P {
    step S { log("s") }
}`), "\n")
	if !strings.Contains(both, "warning workflow \"W\": both `max 3` and `limits P` set the iteration ceiling — `max 3` wins; drop one") {
		t.Errorf("findings = %s, want the max/limits warning", both)
	}
	exits := strings.Join(lintLimits(t, policy+`loop workflow W limits P {
    step S { log("s") }
}`), "\n")
	if exits != "" {
		t.Errorf("findings = %s, want none: the policy's iterations stop the loop", exits)
	}
	noIterations := strings.Join(lintLimits(t, "limits P {\n    timeouts: { default: 1s }\n}\n"+`loop workflow W limits P {
    step S { log("s") }
}`), "\n")
	if !strings.Contains(noIterations, "has no way to stop") {
		t.Errorf("findings = %s, want the no-exit warning: this policy has no iterations", noIterations)
	}
}

// A policy may be shared: exported by one file, imported by name — under an
// alias too — and applied in another.
func TestLimitsImportedPolicy(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "limits.mh"), "export limits Polling {\n    iterations: 3\n    timeouts: { default: 30s, deploy: 5m }\n}\n")
	main := filepath.Join(dir, "main.mh")
	write(t, main, `import { Polling as P } from "./limits.mh"

loop workflow W limits P {
    step S timeout P.timeouts.deploy { log("s") }
}
`)
	if got := lint.File(main); len(got) != 0 {
		t.Fatalf("findings = %+v, want none", got)
	}
}

// Like `max`, the `limits` clause of a partial workflow is declared on one
// fragment only.
func TestLimitsOnOnePartialFragment(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "b.mh"), "partial workflow W limits P {\n    step B { log(\"b\") }\n}\n")
	main := filepath.Join(dir, "main.mh")
	write(t, main, `import "./b.mh"

limits P {
    timeouts: { default: 1s }
}

partial workflow W limits P {
    entry step A { log("a") }
}
`)
	var got []string
	for _, f := range lint.File(main) {
		got = append(got, f.Message)
	}
	if !strings.Contains(strings.Join(got, "\n"), "`limits` is declared on more than one fragment") {
		t.Fatalf("findings = %q, want the one-fragment error", got)
	}
}

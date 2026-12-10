package cli_test

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
)

const limitsProgram = `limits Polling {
    iterations: env("MHL_TEST_LIMITS_MAX", 3)
    timeouts: {
        default: env("MHL_TEST_LIMITS_TIMEOUT", 30s)
        slow: env("MHL_TEST_LIMITS_SLOW", 10s)
    }
}

loop workflow Poll limits Polling {
    mem n = 0
    step Check {
        n = n + 1
        log("check ${n}")
    }
}

workflow Slow limits Polling {
    step Wait timeout Polling.timeouts.slow {
        cmd.exec("sleep 2")
    }
}
`

func runLimits(t *testing.T, args ...string) (string, error) {
	t.Helper()
	chdirTemp(t)
	if err := os.WriteFile("p.mh", []byte(limitsProgram), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err := cli.Run(append([]string{"run", "p.mh"}, args...), &buf)
	return buf.String(), err
}

// The policy's iterations stop the loop: its env() default, or the
// variable's value when set.
func TestLimitsIterationsFromEnvironment(t *testing.T) {
	out, err := runLimits(t, "--workflow", "Poll")
	if err != nil || !strings.Contains(out, "ran 3 iteration(s), stopped: max_iterations") {
		t.Fatalf("default ceiling: err %v\n%s", err, out)
	}
	t.Setenv("MHL_TEST_LIMITS_MAX", "2")
	out, err = runLimits(t, "--workflow", "Poll")
	if err != nil || !strings.Contains(out, "ran 2 iteration(s), stopped: max_iterations") {
		t.Fatalf("MHL_TEST_LIMITS_MAX=2: err %v\n%s", err, out)
	}
}

// A timeout named by reference is enforced with the variable's value, and a
// variable that is not a valid value fails the run before any step runs.
func TestLimitsTimeoutFromEnvironment(t *testing.T) {
	t.Setenv("MHL_TEST_LIMITS_SLOW", "100ms")
	out, err := runLimits(t, "--workflow", "Slow")
	if err == nil || !strings.Contains(err.Error(), `step "Wait" exceeded its timeout`) {
		t.Fatalf("err = %v, want the step timeout\n%s", err, out)
	}
	t.Setenv("MHL_TEST_LIMITS_SLOW", "soon")
	out, err = runLimits(t, "--workflow", "Slow")
	if err == nil || !strings.Contains(err.Error(), `MHL_TEST_LIMITS_SLOW="soon" is not a positive duration`) {
		t.Fatalf("err = %v, want the invalid-value error\n%s", err, out)
	}
	if strings.Contains(out, "executed") {
		t.Fatalf("a step ran before the limits were resolved:\n%s", out)
	}
}

// A dry-run says where each value came from; a pipeline without limits gets
// no limits section at all.
func TestLimitsDryRunSources(t *testing.T) {
	t.Setenv("MHL_TEST_LIMITS_SLOW", "1s")
	out, err := runLimits(t, "--workflow", "Poll", "--dry-run")
	if err != nil {
		t.Fatalf("dry-run: %v\n%s", err, out)
	}
	for _, want := range []string{
		"1. Check  (timeout 30s)",
		"limits Polling:",
		"max iterations 3             Polling.iterations (MHL_TEST_LIMITS_MAX unset, default)",
		"Check: timeout 30s           Polling.timeouts.default (MHL_TEST_LIMITS_TIMEOUT unset, default)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run missing %q:\n%s", want, out)
		}
	}
	out, err = runLimits(t, "--workflow", "Slow", "--dry-run")
	if err != nil || !strings.Contains(out, "Wait: timeout 1s             Polling.timeouts.slow (MHL_TEST_LIMITS_SLOW)") {
		t.Fatalf("dry-run: %v\n%s", err, out)
	}

	plain, err := dryRun(t, "workflow W {\n    step S timeout 5s { log(\"s\") }\n}\n")
	if err != nil || strings.Contains(plain, "limits") {
		t.Fatalf("a pipeline without limits must not print a limits section: %v\n%s", err, plain)
	}
}

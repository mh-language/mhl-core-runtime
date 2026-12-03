package cli_test

import (
	"strings"
	"testing"
)

// TestRunRefusesAnUnreadableBlockLimit: `mhl run` does not lint, so
// runtime.FindPipeline refuses a deprecated `repeat:` / `spawn:` limit it
// cannot read before the run — whether the workflow runs itself or through
// an alias — instead of starting a loop with no ceiling. Nothing runs: the
// step's log line must not appear.
func TestRunRefusesAnUnreadableBlockLimit(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"computed ceiling", `
loop workflow W {
    repeat: { max_iterations: json.parse(env("MHL_TEST_UNSET_MAX", "2")) }
    step S { log("ran") }
}
`, "workflow \"W\": `repeat: { max_iterations }` must be a positive integer literal"},
		{"zero ceiling through an alias", `
workflow Pub = W

internal loop workflow W {
    repeat: { max_iterations: 0 }
    step S { log("ran") }
}
`, "workflow \"W\": `repeat: { max_iterations }` must be a positive integer literal"},
		{"computed concurrency", `
workflow W {
    spawn: { max_concurrency: json.parse(env("MHL_TEST_UNSET_N", "2")) }
    step S { log("ran") }
}
`, "workflow \"W\": `spawn: { max_concurrency }` must be a positive integer literal"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := run(t, c.src)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("expected an error containing %q, got %v (output %q)", c.want, err, out)
			}
			if strings.Contains(out, "ran") {
				t.Fatalf("a step ran before the refusal: %q", out)
			}
		})
	}
}

// TestRunHonoursALiteralBlockLimit: the deprecated block still works with a
// literal — the refusal is only for what the runtime cannot read.
func TestRunHonoursALiteralBlockLimit(t *testing.T) {
	out, err := run(t, `
loop workflow W {
    repeat: { max_iterations: 2 }
    step S { log("iteration") }
}
`)
	if err != nil {
		t.Fatalf("run: %v (output %q)", err, out)
	}
	if n := strings.Count(out, "iteration\n"); n != 2 {
		t.Fatalf("ran %d iterations, want 2 (output %q)", n, out)
	}
}

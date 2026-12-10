package runtime_test

import (
	"strings"
	"testing"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

// findPipeline parses src and resolves name as a run would.
func findPipeline(t *testing.T, src, name string) (runtime.Pipeline, error) {
	t.Helper()
	prog, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return runtime.FindPipeline(prog, name)
}

const limitsPolicySrc = `limits Polling {
    iterations: env("MHL_TEST_MAX_CHECKS", 4)
    timeouts: {
        default: env("MHL_TEST_CHECK_TIMEOUT", 30s)
        deploy:  env("MHL_TEST_DEPLOY_TIMEOUT", "5m")
        smoke:   2m
    }
}
`

// The literal clauses are unchanged by the policy's existence: a program
// that writes `max` / `timeout` and applies no policy projects exactly as
// before, and a literal written next to an applied policy wins over it.
func TestLimitsLiteralsWinOverPolicy(t *testing.T) {
	p, err := findPipeline(t, limitsPolicySrc+`
loop workflow Poll max 2 limits Polling {
    step Check timeout 10s { log("c") }
}`, "Poll")
	if err != nil {
		t.Fatal(err)
	}
	if p.MaxIterations != 2 {
		t.Errorf("MaxIterations = %d, want the literal 2", p.MaxIterations)
	}
	if got := p.StepTimeouts["Check"]; got != 10*time.Second {
		t.Errorf("Check timeout = %s, want the literal 10s", got)
	}
	if len(p.LimitSources) != 0 {
		t.Errorf("LimitSources = %+v, want none: every value is written literally", p.LimitSources)
	}
	if p.Limits != "Polling" {
		t.Errorf("Limits = %q, want Polling", p.Limits)
	}
}

// Applied with `limits Polling`, the policy's iterations become a loop's
// ceiling and timeouts.default caps every step without a clause of its own —
// a parallel group's branches included, the group's own barrier not; a
// reference names one entry.
func TestLimitsPolicyAppliesDefaultsAndReferences(t *testing.T) {
	p, err := findPipeline(t, limitsPolicySrc+`
loop workflow Poll limits Polling {
    step Check { log("c") }
    parallel Smoke timeout Polling.timeouts.smoke {
        step Api { log("a") }
        step Web timeout 1s { log("w") }
    }
    parallel Fan {
        step X { log("x") }
    }
    step Deploy timeout Polling.timeouts.deploy { log("d") }
}`, "Poll")
	if err != nil {
		t.Fatal(err)
	}
	if p.MaxIterations != 4 {
		t.Errorf("MaxIterations = %d, want 4 (the policy's default)", p.MaxIterations)
	}
	want := map[string]time.Duration{
		"Check": 30 * time.Second, "Smoke": 2 * time.Minute, "Api": 30 * time.Second,
		"Web": time.Second, "X": 30 * time.Second, "Deploy": 5 * time.Minute,
	}
	for name, d := range want {
		if got := p.StepTimeouts[name]; got != d {
			t.Errorf("%s timeout = %s, want %s", name, got, d)
		}
	}
	if _, ok := p.StepTimeouts["Fan"]; ok {
		t.Error("a parallel group's barrier must not take timeouts.default")
	}
	var refs []string
	for _, s := range p.LimitSources {
		refs = append(refs, s.Target+"="+s.Ref+"("+s.From+")")
	}
	if got := strings.Join(refs, " "); got != "=Polling.iterations(MHL_TEST_MAX_CHECKS unset, default) Check=Polling.timeouts.default(MHL_TEST_CHECK_TIMEOUT unset, default) Smoke=Polling.timeouts.smoke() Api=Polling.timeouts.default(MHL_TEST_CHECK_TIMEOUT unset, default) X=Polling.timeouts.default(MHL_TEST_CHECK_TIMEOUT unset, default) Deploy=Polling.timeouts.deploy(MHL_TEST_DEPLOY_TIMEOUT unset, default)" {
		t.Errorf("LimitSources = %s", got)
	}
}

// A value comes from its variable when it is set, and a variable that is set
// but not a valid value fails the resolution — never a silent default.
func TestLimitsReadTheEnvironment(t *testing.T) {
	src := limitsPolicySrc + `
loop workflow Poll limits Polling {
    step Check { log("c") }
}`
	t.Setenv("MHL_TEST_MAX_CHECKS", " 7 ")
	t.Setenv("MHL_TEST_CHECK_TIMEOUT", "90s")
	p, err := findPipeline(t, src, "Poll")
	if err != nil {
		t.Fatal(err)
	}
	if p.MaxIterations != 7 || p.StepTimeouts["Check"] != 90*time.Second {
		t.Fatalf("MaxIterations = %d, Check = %s; want 7 and 90s from the environment", p.MaxIterations, p.StepTimeouts["Check"])
	}
	if p.LimitSources[0].From != "MHL_TEST_MAX_CHECKS" {
		t.Errorf("From = %q, want the variable's name", p.LimitSources[0].From)
	}

	for _, tc := range []struct{ name, value, want string }{
		{"MHL_TEST_MAX_CHECKS", "abc", `iterations: MHL_TEST_MAX_CHECKS="abc" is not a positive whole number`},
		{"MHL_TEST_MAX_CHECKS", "0", `MHL_TEST_MAX_CHECKS="0" is not a positive whole number`},
		{"MHL_TEST_CHECK_TIMEOUT", "30", `timeouts.default: MHL_TEST_CHECK_TIMEOUT="30" is not a positive duration`},
	} {
		t.Run(tc.name+"="+tc.value, func(t *testing.T) {
			t.Setenv("MHL_TEST_MAX_CHECKS", "7")
			t.Setenv("MHL_TEST_CHECK_TIMEOUT", "90s")
			t.Setenv(tc.name, tc.value)
			if _, err := findPipeline(t, src, "Poll"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// A blank variable reads as unset, as env() does; env("X") without a default
// is required.
func TestLimitsBlankAndRequiredVariables(t *testing.T) {
	src := `limits L {
    timeouts: { default: env("MHL_TEST_REQUIRED_TIMEOUT") }
}
workflow W limits L {
    step S { log("s") }
}`
	t.Setenv("MHL_TEST_REQUIRED_TIMEOUT", "  ")
	if _, err := findPipeline(t, src, "W"); err == nil || !strings.Contains(err.Error(), `MHL_TEST_REQUIRED_TIMEOUT is not set and env("MHL_TEST_REQUIRED_TIMEOUT") has no default`) {
		t.Fatalf("err = %v, want a required-variable error", err)
	}
	t.Setenv("MHL_TEST_REQUIRED_TIMEOUT", "3s")
	p, err := findPipeline(t, src, "W")
	if err != nil || p.StepTimeouts["S"] != 3*time.Second {
		t.Fatalf("S timeout = %s, err = %v; want 3s", p.StepTimeouts["S"], err)
	}
}

// Only a value the pipeline uses is read: a workflow without `loop` ignores
// the policy's iterations, so an invalid ceiling variable does not stop it,
// and a pipeline that names no policy never reads one.
func TestLimitsReadOnlyWhatIsUsed(t *testing.T) {
	t.Setenv("MHL_TEST_MAX_CHECKS", "abc")
	p, err := findPipeline(t, limitsPolicySrc+`
workflow Once limits Polling {
    step S { log("s") }
}
workflow Plain {
    step S { log("s") }
}`, "Once")
	if err != nil {
		t.Fatalf("a workflow without loop must not read iterations: %v", err)
	}
	if p.MaxIterations != 0 {
		t.Errorf("MaxIterations = %d, want 0 without loop", p.MaxIterations)
	}
	plain, err := findPipeline(t, limitsPolicySrc+`
workflow Plain {
    step S { log("s") }
}`, "Plain")
	if err != nil || plain.StepTimeouts != nil || plain.LimitSources != nil || plain.Limits != "" {
		t.Fatalf("a pipeline that uses no limits must be untouched: %+v, %v", plain, err)
	}
}

// An unknown policy or entry is refused when the pipeline is resolved to run.
func TestLimitsUnknownReferencesFail(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`workflow W limits Nope { step S { log("s") } }`, `limits "Nope" is not declared`},
		{limitsPolicySrc + `workflow W { step S timeout Polling.timeouts.nope { log("s") } }`, `limits "Polling" declares no timeouts.nope`},
		{limitsPolicySrc + `workflow W { step S timeout Polling.iterations { log("s") } }`, `Polling.iterations does not name a timeout`},
	} {
		if _, err := findPipeline(t, tc.src, "W"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("err = %v, want %q", err, tc.want)
		}
	}
}

// A workflow alias runs its target's steps, with its target's limits.
func TestLimitsApplyThroughWorkflowAlias(t *testing.T) {
	p, err := findPipeline(t, limitsPolicySrc+`
internal workflow Base limits Polling {
    step S { log("s") }
}
workflow Pub = Base
`, "Pub")
	if err != nil {
		t.Fatal(err)
	}
	if p.StepTimeouts["S"] != 30*time.Second {
		t.Fatalf("S timeout = %s, want 30s through the alias", p.StepTimeouts["S"])
	}
}

// The `limits` declaration, the header clause and a timeout reference are
// omitzero in the AST: a program that uses none of them hashes exactly as the
// build before they existed (the pinned value), with `max` and literal
// `timeout` clauses included; using any of them changes the digest, while
// the value a variable holds never does.
func TestDefinitionDigestUnchangedByLimits(t *testing.T) {
	src := "loop workflow P max 3 {\n mem n = 0\n step A timeout 30s { n = n + 1 }\n parallel G timeout 1m {\n  step B timeout 5s { log(\"b\") }\n  step C { log(\"c\") }\n }\n}\n"
	const want = "e22c1938862b7855d6bfef00e7ade162b72ee3186b0798a94c27a181f4e6e159"
	if got := digestOfPipeline(t, src, "P"); got != want {
		t.Fatalf("digest = %s, want %s (the pre-limits value)", got, want)
	}
	policy := "limits L {\n timeouts: { default: env(\"MHL_TEST_T\", 1s), x: 2s }\n}\n"
	for name, variant := range map[string]string{
		"declaration": policy + src,
		"header":      policy + strings.Replace(src, "max 3 {", "max 3 limits L {", 1),
		"reference":   policy + strings.Replace(src, "timeout 5s", "timeout L.timeouts.x", 1),
	} {
		if digestOfPipeline(t, variant, "P") == want {
			t.Errorf("using a limits %s must change the digest", name)
		}
	}
	withPolicy := policy + src
	before := digestOfPipeline(t, withPolicy, "P")
	t.Setenv("MHL_TEST_T", "9s")
	if digestOfPipeline(t, withPolicy, "P") != before {
		t.Error("a variable's value must not change the digest")
	}
}

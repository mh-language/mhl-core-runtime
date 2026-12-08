package execsvc_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	mhlruntime "github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/execsvc"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const twoPipelines = `
pipeline First {
    input name: string
    var greeting = ""
    step Build { greeting = "hi " + name }
}

workflow Second {
    var n = 0
    step A { n = 1 }
    step B { if (n == 1) goto Done }
    step C { n = 99 }
    step Done { n = n + 1 }
}
`

// Request.Principal surfaces to a pipeline that declares a `context:` block as
// the read-only identifier context.principal; "" when unset.
func TestRunExposesPrincipal(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
pipeline P {
    context: {}
    var who = ""
    step S { who = context.principal }
}
`)
	got := func(principal string) any {
		res, err := execsvc.Run(execsvc.Request{Source: src, BaseDir: t.TempDir(), Principal: principal})
		if err != nil {
			t.Fatalf("run(%q): %v", principal, err)
		}
		return res.Vars["who"]
	}
	if v := got("alice@acme.com"); v != "alice@acme.com" {
		t.Errorf("context.principal = %v, want alice@acme.com", v)
	}
	if v := got(""); v != "" {
		t.Errorf("context.principal with no principal = %v, want empty", v)
	}
}

// Run from a source path returns the final variable state and the steps that
// executed, exactly as `mhl run` would drive it.
func TestRunFromSource(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", twoPipelines)

	res, err := execsvc.Run(execsvc.Request{
		Source:  src,
		Inputs:  map[string]any{"name": "ana"},
		BaseDir: dir,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.PipelineName != "First" {
		t.Errorf("PipelineName = %q, want First (the first declared)", res.PipelineName)
	}
	if got := res.Vars["greeting"]; got != "hi ana" {
		t.Errorf("Vars[greeting] = %v, want %q", got, "hi ana")
	}
	if len(res.Executed) != 1 || res.Executed[0] != "Build" {
		t.Errorf("Executed = %v, want [Build]", res.Executed)
	}
	if res.SessionID == "" {
		t.Error("expected a resolved SessionID")
	}
}

// An `output: { name: expr }` mapping is the sole projection a run exposes:
// only the mapped keys come back, never the workflow's internal vars, and a
// key can be renamed / computed from the final state. (P0-3 in PLANO.md.)
func TestRunProjectsDeclaredOutputsOnly(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
workflow Deploy {
    input env: string
    var url = ""
    var debug_token = ""
    var code = 0
    output: {
        endpoint: url,
        status: code,
        target: env,
    }
    step S {
        url = "https://" + env + ".example.com"
        debug_token = "SECRET-nonpublic"
        code = 200
    }
}
`)
	res, err := execsvc.Run(execsvc.Request{
		Source:  src,
		Inputs:  map[string]any{"env": "staging"},
		BaseDir: dir,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := map[string]any{
		"endpoint": "https://staging.example.com",
		"status":   float64(200),
		"target":   "staging",
	}
	if len(res.Vars) != len(want) {
		t.Fatalf("Vars = %#v, want exactly %#v", res.Vars, want)
	}
	for k, v := range want {
		if res.Vars[k] != v {
			t.Errorf("Vars[%q] = %v, want %v", k, res.Vars[k], v)
		}
	}
	if _, leaked := res.Vars["debug_token"]; leaked {
		t.Errorf("undeclared var debug_token leaked into the result: %#v", res.Vars)
	}
	if _, leaked := res.Vars["url"]; leaked {
		t.Errorf("internal var url leaked into the result: %#v", res.Vars)
	}
}

// Without an `output:` block, the legacy behaviour is unchanged: every
// non-internal var is returned.
func TestRunWithoutOutputReturnsAllVars(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
workflow Plain {
    var a = 0
    var b = 0
    step S { a = 1 b = 2 }
}
`)
	res, err := execsvc.Run(execsvc.Request{Source: src, BaseDir: dir})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Vars["a"] != float64(1) || res.Vars["b"] != float64(2) {
		t.Errorf("Vars = %#v, want a=1 b=2", res.Vars)
	}
}

// Workflow selects a declaration by name, and a workflow's `goto` still
// drives the step sequence.
func TestRunSelectsWorkflowByName(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", twoPipelines)

	res, err := execsvc.Run(execsvc.Request{
		Source:   src,
		Workflow: "Second",
		BaseDir:  dir,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.PipelineName != "Second" {
		t.Fatalf("PipelineName = %q, want Second", res.PipelineName)
	}
	// A -> B -> (goto Done), skipping C.
	if got := res.Vars["n"]; got != float64(2) {
		t.Errorf("Vars[n] = %v, want 2 (C skipped via goto)", got)
	}
}

// A pre-parsed program (the server preload path) runs without re-reading the
// file.
func TestRunFromPreparsedProgram(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", twoPipelines)
	prog, err := parser.Parse(twoPipelines)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	res, err := execsvc.Run(execsvc.Request{
		Program: prog,
		File:    src,
		Inputs:  map[string]any{"name": "bo"},
		BaseDir: dir,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Vars["greeting"] != "hi bo" {
		t.Errorf("Vars[greeting] = %v, want %q", res.Vars["greeting"], "hi bo")
	}
}

// A cancelled Request.Context stops the run at its first step boundary.
func TestRunHonorsCancelledContext(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
pipeline P {
    step A { log("a") }
    step B { log("b") }
}
`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := execsvc.Run(execsvc.Request{Source: src, BaseDir: dir, Context: ctx})
	if err == nil {
		t.Fatal("expected a cancellation error from a pre-cancelled context")
	}
}

// A run-level cancel aborts a blocking native op already in flight — not
// just at the next step boundary (increment 2b: ctx threads into RunStep
// and down to exec.CommandContext).
func TestRunCancelAbortsInFlightCmdExec(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("relies on POSIX `sleep`")
	}
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
pipeline P {
    step Slow { var r = cmd.exec(["sleep", "30"]) }
}
`)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := execsvc.Run(execsvc.Request{Source: src, BaseDir: dir, Context: ctx})
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected the cancelled cmd.exec to surface an error")
	}
	if elapsed > 10*time.Second {
		t.Fatalf("run took %s — the sleep was not aborted by the context", elapsed)
	}
}

// The same holds inside a tool method and a lambda: their bodies run under
// the step's context, so a step timeout aborts a cmd.exec there too.
func TestStepTimeoutReachesToolMethodsAndLambdas(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("relies on POSIX `sleep`")
	}
	for name, body := range map[string]string{
		"tool method": "var r = Slow.wait()",
		"lambda":      `var r = [1].filter((x) -> cmd.exec(["sleep", "30"]).exit_code == 0)`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src := writeFile(t, dir, "main.mh", `
tool Slow {
    wait(): number {
        return cmd.exec(["sleep", "30"]).exit_code
    }
}

pipeline P {
    step S timeout 200ms { `+body+` }
}
`)
			start := time.Now()
			_, err := execsvc.Run(execsvc.Request{Source: src, BaseDir: dir})
			if !errors.Is(err, mhlruntime.ErrStepTimeout) {
				t.Fatalf("err = %v, want the step timeout", err)
			}
			if elapsed := time.Since(start); elapsed > 10*time.Second {
				t.Fatalf("run took %s: the sleep was not aborted", elapsed)
			}
		})
	}
}

// A step that declares `timeout <dur>` self-terminates when it runs over,
// with no run-level cancel — the derived per-step context aborts the
// in-flight cmd.exec and Run surfaces runtime.ErrStepTimeout.
func TestRunStepTimeoutAbortsInFlightCmdExec(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("relies on POSIX `sleep`")
	}
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
pipeline P {
    step Slow timeout 200ms { var r = cmd.exec(["sleep", "30"]) }
}
`)

	start := time.Now()
	_, err := execsvc.Run(execsvc.Request{Source: src, BaseDir: dir})
	elapsed := time.Since(start)

	if !errors.Is(err, mhlruntime.ErrStepTimeout) {
		t.Fatalf("err = %v, want runtime.ErrStepTimeout", err)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("run took %s — the step timeout did not abort the sleep", elapsed)
	}
}

// A malformed input value is rejected before any step runs.
func TestRunRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
pipeline P {
    input count: number
    step S { count = count + 1 }
}
`)
	_, err := execsvc.Run(execsvc.Request{
		Source:  src,
		Inputs:  map[string]any{"count": "not-a-number"},
		BaseDir: dir,
	})
	if err == nil {
		t.Fatal("expected an error coercing count=not-a-number against `input count: number`")
	}
}

// Inspect (dry-run) and Run apply the same input value check: a type mismatch
// is an InvalidInputs entry in the plan and an error from Run; a valid value
// passes both. (R8 in PLANO.md.)
func TestInspectAndRunAgreeOnInputTypes(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
pipeline P {
    input count: number
    var total = 0
    step S { total = count + 1 }
}
`)

	badReq := execsvc.Request{Source: src, Inputs: map[string]any{"count": "abc"}, BaseDir: t.TempDir()}
	ins, err := execsvc.Inspect(badReq)
	if err != nil {
		t.Fatalf("Inspect errored instead of reporting the bad input: %v", err)
	}
	if len(ins.InvalidInputs) != 1 || !strings.Contains(ins.InvalidInputs[0], "count") {
		t.Fatalf("InvalidInputs = %v, want one entry naming count", ins.InvalidInputs)
	}
	if _, err := execsvc.Run(badReq); err == nil {
		t.Fatal("Run accepted count=abc for `input count: number`")
	}

	okReq := execsvc.Request{Source: src, Inputs: map[string]any{"count": "41"}, BaseDir: t.TempDir()}
	ins, err = execsvc.Inspect(okReq)
	if err != nil || len(ins.InvalidInputs) != 0 {
		t.Fatalf("Inspect(valid) = err:%v InvalidInputs:%v", err, ins.InvalidInputs)
	}
	res, err := execsvc.Run(okReq)
	if err != nil {
		t.Fatalf("Run(valid): %v", err)
	}
	if res.Vars["total"] != float64(42) {
		t.Errorf("total = %v, want 42 (count coerced to 41)", res.Vars["total"])
	}
}

// The pipeline's InputSchema is enforced before any step runs: a missing
// required input, or an undeclared one, is an *runtime.InvalidInputsError —
// never a silent no-op or a late "undefined variable".
func TestRunEnforcesInputSchema(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
pipeline P {
    input repo: string
    input approved: string
    step S { var x = repo + approved }
}
`)
	cases := []struct {
		name    string
		inputs  map[string]any
		missing []string
		unknown []string
	}{
		{"missing required", map[string]any{"approved": "yes"}, []string{"repo"}, nil},
		{"undeclared key", map[string]any{"repo": "r", "approved": "y", "extra": 1}, nil, []string{"extra"}},
		{"both", map[string]any{"nope": 1}, []string{"approved", "repo"}, []string{"nope"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := execsvc.Run(execsvc.Request{Source: src, Inputs: tc.inputs, BaseDir: dir})
			var ie *mhlruntime.InvalidInputsError
			if !errors.As(err, &ie) {
				t.Fatalf("err = %v, want *runtime.InvalidInputsError", err)
			}
			if !slicesEqual(ie.Missing, tc.missing) {
				t.Errorf("Missing = %v, want %v", ie.Missing, tc.missing)
			}
			if !slicesEqual(ie.Unknown, tc.unknown) {
				t.Errorf("Unknown = %v, want %v", ie.Unknown, tc.unknown)
			}
		})
	}
}

// A resume trusts the checkpoint for inputs, so schema admission is skipped:
// `mhl run --resume` with no --input flags must not trip "missing required".
func TestRunResumeSkipsInputSchema(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
pipeline P {
    input repo: string
    checkpoint: { strategy: "per_step" }
    step S { var x = repo }
}
`)
	// No prior checkpoint exists; Resume still must get past admission and
	// fail later (nothing to resume), not at the InputSchema check.
	_, err := execsvc.Run(execsvc.Request{Source: src, Inputs: nil, BaseDir: dir, Resume: true})
	var ie *mhlruntime.InvalidInputsError
	if errors.As(err, &ie) {
		t.Fatalf("resume tripped InputSchema admission: %v", err)
	}
}

// `input item_type: string = ""` lets a caller omit it: the run must not
// trip InputSchema admission, and the step must see the default value, not
// an undefined variable — MHL-Melhorias.md #8's WorkItem scenario (a
// multi-action workflow where only one action needs item_type).
func TestRunAppliesInputDefaultWhenOmitted(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
pipeline WorkItem {
    input action: string
    input item_type: string = "unspecified"
    var seen = ""
    step S { seen = item_type }
}
`)
	res, err := execsvc.Run(execsvc.Request{Source: src, Inputs: map[string]any{"action": "list"}, BaseDir: dir})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := res.Vars["seen"]; got != "unspecified" {
		t.Errorf("Vars[seen] = %v, want the default %q", got, "unspecified")
	}

	// A caller-supplied value still wins over the default.
	res, err = execsvc.Run(execsvc.Request{Source: src, Inputs: map[string]any{"action": "create", "item_type": "bug"}, BaseDir: dir})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := res.Vars["seen"]; got != "bug" {
		t.Errorf("Vars[seen] = %v, want the supplied %q", got, "bug")
	}
}

// A `break` is a clean early exit: it still hands back the variable state
// built up so far (Result.Vars), rather than discarding it like a failure.
func TestRunBreakKeepsVars(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
pipeline P {
    var stage = "start"
    var finished = false
    step Work {
        stage = "working"
        break "enough"
    }
    step Never { finished = true }
}
`)
	res, err := execsvc.Run(execsvc.Request{Source: src, BaseDir: dir})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Broke || res.BreakReason != "enough" {
		t.Fatalf("Broke=%v BreakReason=%v, want true/\"enough\"", res.Broke, res.BreakReason)
	}
	if res.Vars == nil {
		t.Fatal("break discarded the run's vars (Result.Vars == nil)")
	}
	if res.Vars["stage"] != "working" {
		t.Errorf("Vars[stage] = %v, want the value set before break", res.Vars["stage"])
	}
	if res.Vars["finished"] != false {
		t.Errorf("Vars[finished] = %v, want false (Never must not run)", res.Vars["finished"])
	}
}

// The same for a `loop pipeline`: break returns the state of the iteration it
// fired in.
func TestRunLoopBreakKeepsIterationVars(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
loop pipeline P {
    mem n = 0
    var mark = -1
    repeat: { max_iterations: 10 }
    step Tick {
        n = n + 1
        mark = n
        if (n == 2) break "stop at 2"
    }
}
`)
	res, err := execsvc.Run(execsvc.Request{Source: src, BaseDir: dir})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.TerminalReason != "break" {
		t.Fatalf("TerminalReason = %q, want break", res.TerminalReason)
	}
	if res.Vars == nil || res.Vars["mark"] != float64(2) {
		t.Errorf("Vars[mark] = %v, want 2 (the breaking iteration's state)", res.Vars)
	}
}

// pause(...) suspends the run (Result.Paused) and a Resume re-enters the
// pausing step, this time with the merged input taking it past the gate.
func TestRunPauseThenResume(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
pipeline Gate {
    input approved: string
    checkpoint: { enabled: true, strategy: "per_step" }
    var prepared = false
    var done = false
    step Prepare { prepared = true }
    step Gate {
        if (approved != "yes") { pause("awaiting approval") }
    }
    step Finish { done = true }
}
`)
	res, err := execsvc.Run(execsvc.Request{
		Source: src, Inputs: map[string]any{"approved": "no"}, BaseDir: dir,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !res.Paused || res.PauseReason != "awaiting approval" {
		t.Fatalf("Paused=%v PauseReason=%v, want true/\"awaiting approval\"", res.Paused, res.PauseReason)
	}
	if res.Vars["prepared"] != true || res.Vars["done"] != false {
		t.Errorf("Vars = %v, want prepared=true done=false at the pause point", res.Vars)
	}

	res2, err := execsvc.Run(execsvc.Request{
		Source: src, Inputs: map[string]any{"approved": "yes"}, BaseDir: dir, Resume: true,
	})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if res2.Paused {
		t.Fatalf("resumed run is still paused: %+v", res2)
	}
	if res2.Vars["done"] != true {
		t.Errorf("Vars[done] = %v, want true (Finish ran after resume)", res2.Vars)
	}
}

// A run that pauses before the vars its `output:` mapping reads are populated
// must report the suspension, not fail while evaluating a half-built
// projection. The resume that fills those vars then returns the real output.
// (R6 in PLANO.md.)
func TestRunPauseSkipsOutputProjection(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
workflow Ingest {
    input approved: string
    checkpoint: { enabled: true, strategy: "per_step" }
    var payload = ""
    var parsed = {}
    output: {
        parsed: json.parse(payload),
        note: "done",
    }
    step Gate {
        if (approved != "yes") { pause("need a go-ahead") }
    }
    step Load { payload = "{\"k\": 7}" }
}
`)
	res, err := execsvc.Run(execsvc.Request{
		Source: src, Inputs: map[string]any{"approved": "no"}, BaseDir: dir,
	})
	if err != nil {
		t.Fatalf("first run errored instead of pausing: %v", err)
	}
	if !res.Paused || res.PauseReason != "need a go-ahead" {
		t.Fatalf("Paused=%v PauseReason=%v, want true/\"need a go-ahead\"", res.Paused, res.PauseReason)
	}
	// Partial state comes back — not the output projection (which would have
	// failed on json.parse("")).
	if _, ok := res.Vars["note"]; ok {
		t.Errorf("paused run ran the output: projection: %#v", res.Vars)
	}
	if res.Vars["payload"] != "" {
		t.Errorf("Vars[payload] = %v, want \"\" at the pause point", res.Vars["payload"])
	}

	res2, err := execsvc.Run(execsvc.Request{
		Source: src, Inputs: map[string]any{"approved": "yes"}, BaseDir: dir, Resume: true,
	})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if res2.Paused {
		t.Fatalf("resumed run still paused: %+v", res2)
	}
	// Now the projection ran: only the declared keys, computed from the state
	// the resume completed.
	if res2.Vars["note"] != "done" {
		t.Errorf("Vars[note] = %v, want \"done\"", res2.Vars["note"])
	}
	parsed, ok := res2.Vars["parsed"].(map[string]any)
	if !ok || parsed["k"] != float64(7) {
		t.Errorf("Vars[parsed] = %#v, want {k:7}", res2.Vars["parsed"])
	}
	if _, leaked := res2.Vars["payload"]; leaked {
		t.Errorf("internal var payload leaked past the output: projection: %#v", res2.Vars)
	}
}

// pause() is a control signal, not a catchable error: try/catch around it
// does not swallow it — the run still suspends.
func TestRunPauseNotCaughtByTry(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
pipeline P {
    checkpoint: { enabled: true, strategy: "per_step" }
    var caught = false
    step S {
        try { pause("hold") } catch (e) { caught = true }
    }
}
`)
	res, err := execsvc.Run(execsvc.Request{Source: src, BaseDir: dir})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !res.Paused {
		t.Fatal("try/catch swallowed the pause — run did not suspend")
	}
	if res.Vars["caught"] == true {
		t.Error("catch block ran; pause() must bypass try/catch like break")
	}
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// An enum-typed input arrives as text (CLI flag, MCP/A2A JSON string) and is
// converted to the enum value — at the top level and inside a typed
// signature's object — so `==` and an exhaustive `match` see a real enum. An
// enum held in a `var` is still an enum after pause/resume.
func TestRunEnumInputsAndCheckpoint(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
enum Kind { brief, adr }
type Req = { kind: Kind, extra?: Kind[] }

workflow W(req: Req) {
    var picked = null
    var label = ""
    output: { label, same: picked == Kind.adr, kinds: req.extra }
    step Pick { self.picked = req.kind }
    step Gate {
        if (!context.resumed) pause("review")
    }
    step Done {
        self.label = match self.picked {
            Kind.brief -> "B"
            Kind.adr   -> "A"
        }
    }
}
`)
	res, err := execsvc.Run(execsvc.Request{
		Source: src, BaseDir: dir,
		Inputs: map[string]any{"kind": "adr", "extra": []any{"brief", "adr"}},
	})
	if err != nil || !res.Paused {
		t.Fatalf("first run: paused=%v err=%v", res != nil && res.Paused, err)
	}
	res, err = execsvc.Run(execsvc.Request{Source: src, BaseDir: dir, Resume: true})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	out := res.Vars
	if out["label"] != "A" || out["same"] != true {
		t.Fatalf("an enum var must survive the checkpoint as an enum, got output %v", out)
	}

	// The variant may be qualified as the program writes it (`Kind.adr`), at any depth.
	res, err = execsvc.Run(execsvc.Request{Source: src, BaseDir: t.TempDir(), Inputs: map[string]any{"kind": "Kind.adr", "extra": []any{"Kind.brief"}}})
	if err != nil || !res.Paused {
		t.Fatalf("a qualified variant: paused=%v err=%v", res != nil && res.Paused, err)
	}
	_, err = execsvc.Run(execsvc.Request{Source: src, BaseDir: t.TempDir(), Inputs: map[string]any{"kind": "Other.adr"}})
	if err == nil || !strings.Contains(err.Error(), `"Other.adr" is not a variant of enum Kind`) {
		t.Fatalf("another enum's qualifier must be rejected, got %v", err)
	}
	_, err = execsvc.Run(execsvc.Request{Source: src, BaseDir: t.TempDir(), Inputs: map[string]any{"kind": "bogus"}})
	if err == nil || !strings.Contains(err.Error(), `"bogus" is not a variant of enum Kind (use brief | adr)`) {
		t.Fatalf("an unknown variant must be rejected listing the valid ones, got %v", err)
	}
	_, err = execsvc.Run(execsvc.Request{Source: src, BaseDir: t.TempDir(), Inputs: map[string]any{"kind": "brief", "extra": []any{"nope"}}})
	if err == nil || !strings.Contains(err.Error(), `[0]: "nope" is not a variant`) {
		t.Fatalf("an enum nested in an array must be checked too, got %v", err)
	}
}

// Two pipelines in one program may share step names; each run executes its
// own pipeline's step bodies (steps used to be found by name across the whole
// program, so the second pipeline ran the first one's `A`).
func TestRunSameStepNamesInTwoPipelines(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
workflow First {
    var who = ""
    step A { self.who = "first" }
}
workflow Second {
    var who = ""
    step A { self.who = "second" }
}
`)
	res, err := execsvc.Run(execsvc.Request{Source: src, Workflow: "Second", BaseDir: dir})
	if err != nil || res.Vars["who"] != "second" {
		t.Fatalf("Second ran %v (err %v), want its own step A", res, err)
	}
}

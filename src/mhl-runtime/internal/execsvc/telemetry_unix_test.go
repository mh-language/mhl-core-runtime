//go:build !windows

package execsvc_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/engine/interpreter"
	"github.com/mh-language/mhl-core-runtime/internal/execsvc"
	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry/telemetrytest"
)

const (
	callerTrace = "4bf92f3577b34da6a3ce929d0e0e4736"
	callerSpan  = "00f067aa0ba902b7"
	callerTP    = "00-" + callerTrace + "-" + callerSpan + "-01"
)

// callerCtx is a context carrying a caller's span, as a TRACEPARENT would.
func callerCtx() context.Context {
	return telemetry.ExtractEnv(context.Background(), func(k string) string {
		if k == "TRACEPARENT" {
			return callerTP
		}
		return ""
	})
}

func attr(s telemetry.SpanData, key string) string {
	if v, ok := s.Attributes[key]; ok {
		return fmt.Sprint(v)
	}
	return ""
}

// A run is one span under its caller's, with a span per step, agent call,
// attempt and blocking op nested the way the run executed them; a child
// process gets the TRACEPARENT of the span that started it unless the call
// removes it.
func TestRunSpansAndTraceEnv(t *testing.T) {
	rec := telemetrytest.Record(t)
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
agent Probe {
    command: "sh"
    args: ["-c", "printf '%s' \"$TRACEPARENT\"", "sh"]
}

agent Blind {
    command: "sh"
    args: ["-c", "printf '[%s]' \"$TRACEPARENT\"", "sh"]
    env_remove: ["TRACEPARENT"]
}

workflow W {
    var seen = ""
    var hidden = ""
    var op = ""
    output: { seen: seen, hidden: hidden, op: op }
    step First {
        seen = Probe.run(prompt: "p")
        hidden = Blind.run(prompt: "p")
        op = cmd.exec(["sh", "-c", "printf '%s' \"$TRACEPARENT\""]).stdout
        goto Second
    }
    step Second { }
}
`)
	res, err := execsvc.Run(execsvc.Request{Context: callerCtx(), Source: src, BaseDir: dir})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	all := rec.Spans()
	spans := rec.Trace(callerTrace)
	for _, name := range []string{"mhl.run W", "mhl.step First", "mhl.step Second", "mhl.agent Probe", "mhl.agent Blind", "mhl.agent.attempt", "mhl.op cmd.exec"} {
		if _, ok := spans[name]; !ok {
			t.Fatalf("no %q span in the caller's trace; got %v", name, all)
		}
	}
	parentOf := func(name string) string { return spans[name].ParentSpanID }
	idOf := func(name string) string { return spans[name].SpanID }

	if parentOf("mhl.run W") != callerSpan {
		t.Error("the run span is not a child of the caller's span")
	}
	for _, child := range []string{"mhl.step First", "mhl.step Second"} {
		if parentOf(child) != idOf("mhl.run W") {
			t.Errorf("%s is not a child of the run span", child)
		}
	}
	for _, child := range []string{"mhl.agent Probe", "mhl.agent Blind", "mhl.op cmd.exec"} {
		if parentOf(child) != idOf("mhl.step First") {
			t.Errorf("%s is not a child of step First", child)
		}
	}

	run := spans["mhl.run W"]
	if attr(run, "mhl.workflow") != "W" || attr(run, "mhl.run.state") != "completed" {
		t.Errorf("run attributes = %v", run.Attributes)
	}
	first := spans["mhl.step First"]
	if attr(first, "mhl.step.status") != "goto" || attr(first, "mhl.step.goto") != "Second" {
		t.Errorf("step First attributes = %v", first.Attributes)
	}
	if attr(spans["mhl.op cmd.exec"], "mhl.op") != "cmd.exec" {
		t.Errorf("op attributes = %v", spans["mhl.op cmd.exec"].Attributes)
	}

	// Each attempt is a child of its agent call, and the process it ran saw
	// that attempt's span as its parent.
	attempts := map[string]telemetry.SpanData{}
	for _, s := range all {
		if s.Name == "mhl.agent.attempt" && s.TraceID == callerTrace {
			attempts[s.ParentSpanID] = s
		}
	}
	probe, ok := attempts[idOf("mhl.agent Probe")]
	if _, blind := attempts[idOf("mhl.agent Blind")]; !ok || !blind {
		t.Fatalf("missing an attempt span under an agent span")
	}
	if want := "00-" + callerTrace + "-" + probe.SpanID + "-01"; res.Vars["seen"] != want {
		t.Errorf("agent saw TRACEPARENT %q, want %q", res.Vars["seen"], want)
	}
	if res.Vars["hidden"] != "[]" {
		t.Errorf("agent with env_remove saw TRACEPARENT %q, want none", res.Vars["hidden"])
	}
	if want := "00-" + callerTrace + "-" + idOf("mhl.op cmd.exec") + "-01"; res.Vars["op"] != want {
		t.Errorf("cmd.exec saw TRACEPARENT %q, want %q", res.Vars["op"], want)
	}
}

// A failed step fails its span and the run's, with the error's message
// redacted on the way out.
func TestRunSpanFailureIsRedacted(t *testing.T) {
	rec := telemetrytest.Record(t)
	secret := "tele-s3cret-value"
	auth.Register(secret)
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
workflow W {
    input token: string
    step Boom { fail("bad token " + token) }
}
`)
	_, err := execsvc.Run(execsvc.Request{Context: callerCtx(), Source: src, BaseDir: dir, Inputs: map[string]any{"token": secret}})
	if err == nil {
		t.Fatal("run succeeded, want the fail() error")
	}
	spans := rec.Trace(callerTrace)
	for _, name := range []string{"mhl.run W", "mhl.step Boom"} {
		s, ok := spans[name]
		if !ok {
			t.Fatalf("no %q span; got %v", name, spans)
		}
		if s.Status != telemetry.StatusError || s.Error == "" {
			t.Errorf("%s status = %q %q, want an error", name, s.Status, s.Error)
		}
		if strings.Contains(fmt.Sprint(s), secret) {
			t.Errorf("%s leaks the secret: %+v", name, s)
		}
	}
	if got := attr(spans["mhl.run W"], "mhl.run.state"); got != "failed" {
		t.Errorf("run state = %q, want failed", got)
	}
	if got := attr(spans["mhl.step Boom"], "mhl.step.status"); got != "failed" {
		t.Errorf("step status = %q, want failed", got)
	}
}

// With no sink a run still hands an incoming trace context to the processes
// it starts: propagation does not depend on recording.
func TestTraceEnvPropagatesWithoutSink(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
workflow W {
    var op = ""
    output: { op: op }
    step S { op = cmd.exec(["sh", "-c", "printf '%s' \"$TRACEPARENT\""]).stdout }
}
`)
	res, err := execsvc.Run(execsvc.Request{Context: callerCtx(), Source: src, BaseDir: dir})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Vars["op"] != callerTP {
		t.Errorf("cmd.exec saw TRACEPARENT %q, want the caller's %q", res.Vars["op"], callerTP)
	}
}

// Work inside a tool method or a lambda belongs to the run: its spans join
// the step's trace instead of starting their own.
func TestToolMethodAndLambdaSpansJoinTheRun(t *testing.T) {
	rec := telemetrytest.Record(t)
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
tool Repo {
    head(): string {
        return cmd.exec(["sh", "-c", "printf in-tool"]).stdout
    }
}

agent Echo {
    command: "echo"
    before: () -> { return { got: cmd.exec(["sh", "-c", "printf in-hook"]).stdout } }
}

workflow W {
    var a = ""
    var b = ""
    step First {
        a = Repo.head()
        b = Echo.run(prompt: "p")
    }
}
`)
	if _, err := execsvc.Run(execsvc.Request{Context: callerCtx(), Source: src, BaseDir: dir}); err != nil {
		t.Fatalf("run: %v", err)
	}
	var ops []telemetry.SpanData
	for _, s := range rec.Spans() {
		if s.Name == "mhl.op cmd.exec" {
			ops = append(ops, s)
		}
	}
	if len(ops) != 2 {
		t.Fatalf("want 2 cmd.exec spans, got %d: %v", len(ops), ops)
	}
	spans := rec.Trace(callerTrace)
	step, agent := spans["mhl.step First"], spans["mhl.agent Echo"]
	for _, op := range ops {
		if op.TraceID != callerTrace {
			t.Errorf("a cmd.exec span started its own trace %s", op.TraceID)
			continue
		}
		if op.ParentSpanID != step.SpanID && op.ParentSpanID != agent.SpanID {
			t.Errorf("a cmd.exec span's parent %s is neither the step nor the agent call", op.ParentSpanID)
		}
	}
}

// Each guard check is an mhl.guard span under its agent call, carrying the
// phase, the check and whether it passed — never the text or the reason —
// and OnGuard reports it with the step it ran in.
func TestGuardSpansAndEvents(t *testing.T) {
	rec := telemetrytest.Record(t)
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
tool Policy {
    no_secrets(text: string) -> {
        if (text.contains("sk-")) {
            return { ok: false, reason: "quotes-a-key-reason" }
        }
        return true
    }
}
agent Echo {
    command: "echo"
    guard: { input: [(text) -> true], output: [Policy.no_secrets] }
}
workflow W {
    step S {
        try { Echo.run(prompt: "sk-guarded-text") } catch (e) { }
    }
}
`)
	var events []string
	_, err := execsvc.Run(execsvc.Request{Context: callerCtx(), Source: src, BaseDir: dir,
		OnGuard: func(step string, ev interpreter.GuardEvent) {
			events = append(events, fmt.Sprintf("%s %s %s %s %v %s", step, ev.Agent, ev.Phase, ev.Check, ev.Passed, ev.Reason))
		}})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if want := []string{"S Echo input #1 true ", "S Echo output Policy.no_secrets false quotes-a-key-reason"}; fmt.Sprint(events) != fmt.Sprint(want) {
		t.Errorf("events = %q, want %q", events, want)
	}

	var agentSpan telemetry.SpanData
	var guards []telemetry.SpanData
	for _, s := range rec.Spans() {
		switch s.Name {
		case "mhl.agent Echo":
			agentSpan = s
		case "mhl.guard":
			guards = append(guards, s)
		}
		// No span records the text checked; the guard's own span not even
		// the reason (the call's error, on its span, is the call's message).
		secret := []string{"sk-guarded"}
		if s.Name == "mhl.guard" {
			secret = append(secret, "quotes-a-key")
		}
		for _, text := range secret {
			for k, v := range s.Attributes {
				if strings.Contains(fmt.Sprint(v), text) {
					t.Errorf("span %s attribute %s records %q: %v", s.Name, k, text, v)
				}
			}
			if strings.Contains(s.Error, text) {
				t.Errorf("span %s error records %q: %q", s.Name, text, s.Error)
			}
		}
	}
	if len(guards) != 2 {
		t.Fatalf("guard spans = %d, want 2", len(guards))
	}
	for i, want := range []struct{ phase, check, passed, status string }{
		{"input", "#1", "true", telemetry.StatusOK},
		{"output", "Policy.no_secrets", "false", telemetry.StatusError},
	} {
		g := guards[i]
		if g.ParentSpanID != agentSpan.SpanID {
			t.Errorf("guard span %d is not a child of the agent call", i)
		}
		if attr(g, "mhl.guard.phase") != want.phase || attr(g, "mhl.guard.check") != want.check ||
			attr(g, "mhl.guard.passed") != want.passed || attr(g, "mhl.agent") != "Echo" || g.Status != want.status {
			t.Errorf("guard span %d = %v %s, want %+v", i, g.Attributes, g.Status, want)
		}
	}
}

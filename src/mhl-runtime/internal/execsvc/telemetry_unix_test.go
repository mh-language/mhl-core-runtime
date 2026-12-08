//go:build !windows

package execsvc_test

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/mh-language/mhl-core-runtime/internal/execsvc"
	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
)

// recordSpans installs a recording tracer provider for the test and starts a
// caller span, whose context a run is given so its spans can be told apart.
func recordSpans(t *testing.T) (context.Context, *tracetest.SpanRecorder) {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(noop.NewTracerProvider())
		_ = tp.Shutdown(context.Background())
	})
	ctx, caller := tp.Tracer("test").Start(context.Background(), "caller")
	t.Cleanup(func() { caller.End() })
	return ctx, rec
}

// spansOf indexes the ended spans of ctx's trace by name.
func spansOf(t *testing.T, ctx context.Context, rec *tracetest.SpanRecorder) map[string]sdktrace.ReadOnlySpan {
	t.Helper()
	id := trace.SpanContextFromContext(ctx).TraceID()
	byName := map[string]sdktrace.ReadOnlySpan{}
	for _, s := range rec.Ended() {
		if s.SpanContext().TraceID() == id {
			byName[s.Name()] = s
		}
	}
	return byName
}

func attr(s sdktrace.ReadOnlySpan, key string) string {
	for _, a := range s.Attributes() {
		if string(a.Key) == key {
			return a.Value.Emit()
		}
	}
	return ""
}

// A run is one span under its caller's, with a span per step, agent call,
// attempt and blocking op nested the way the run executed them; a child
// process gets the TRACEPARENT of the span that started it unless the call
// removes it.
func TestRunSpansAndTraceEnv(t *testing.T) {
	ctx, rec := recordSpans(t)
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
	res, err := execsvc.Run(execsvc.Request{Context: ctx, Source: src, BaseDir: dir})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	spans := spansOf(t, ctx, rec)
	for _, name := range []string{"mhl.run W", "mhl.step First", "mhl.step Second", "mhl.agent Probe", "mhl.agent Blind", "mhl.agent.attempt", "mhl.op cmd.exec"} {
		if spans[name] == nil {
			t.Fatalf("no %q span; got %v", name, spanNames(spans))
		}
	}
	parentOf := func(name string) trace.SpanID { return spans[name].Parent().SpanID() }
	idOf := func(name string) trace.SpanID { return spans[name].SpanContext().SpanID() }

	if parentOf("mhl.run W") != trace.SpanContextFromContext(ctx).SpanID() {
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
		t.Errorf("run attributes = %v", run.Attributes())
	}
	first := spans["mhl.step First"]
	if attr(first, "mhl.step.status") != "goto" || attr(first, "mhl.step.goto") != "Second" {
		t.Errorf("step First attributes = %v", first.Attributes())
	}
	if attr(spans["mhl.op cmd.exec"], "mhl.op") != "cmd.exec" {
		t.Errorf("op attributes = %v", spans["mhl.op cmd.exec"].Attributes())
	}

	// Each attempt is a child of its agent call, and the process it ran saw
	// that attempt's span as its parent.
	attempts := map[trace.SpanID]sdktrace.ReadOnlySpan{}
	for _, s := range rec.Ended() {
		if s.Name() == "mhl.agent.attempt" && s.SpanContext().TraceID() == trace.SpanContextFromContext(ctx).TraceID() {
			attempts[s.Parent().SpanID()] = s
		}
	}
	probe := attempts[idOf("mhl.agent Probe")]
	if probe == nil || attempts[idOf("mhl.agent Blind")] == nil {
		t.Fatalf("missing an attempt span under an agent span")
	}
	traceID := trace.SpanContextFromContext(ctx).TraceID().String()
	if want := "00-" + traceID + "-" + probe.SpanContext().SpanID().String() + "-01"; res.Vars["seen"] != want {
		t.Errorf("agent saw TRACEPARENT %q, want %q", res.Vars["seen"], want)
	}
	if res.Vars["hidden"] != "[]" {
		t.Errorf("agent with env_remove saw TRACEPARENT %q, want none", res.Vars["hidden"])
	}
	if want := "00-" + traceID + "-" + idOf("mhl.op cmd.exec").String() + "-01"; res.Vars["op"] != want {
		t.Errorf("cmd.exec saw TRACEPARENT %q, want %q", res.Vars["op"], want)
	}
}

// A failed step fails its span and the run's, with the error's message
// redacted on the way out.
func TestRunSpanFailureIsRedacted(t *testing.T) {
	ctx, rec := recordSpans(t)
	secret := "tele-s3cret-value"
	auth.Register(secret)
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
workflow W {
    input token: string
    step Boom { fail("bad token " + token) }
}
`)
	_, err := execsvc.Run(execsvc.Request{Context: ctx, Source: src, BaseDir: dir, Inputs: map[string]any{"token": secret}})
	if err == nil {
		t.Fatal("run succeeded, want the fail() error")
	}
	spans := spansOf(t, ctx, rec)
	for _, name := range []string{"mhl.run W", "mhl.step Boom"} {
		s := spans[name]
		if s == nil {
			t.Fatalf("no %q span; got %v", name, spanNames(spans))
		}
		if s.Status().Code != codes.Error {
			t.Errorf("%s status = %v, want Error", name, s.Status())
		}
		if strings.Contains(s.Status().Description, secret) {
			t.Errorf("%s status leaks the secret: %q", name, s.Status().Description)
		}
		for _, a := range s.Attributes() {
			if strings.Contains(a.Value.Emit(), secret) {
				t.Errorf("%s attribute %s leaks the secret", name, a.Key)
			}
		}
	}
	if got := attr(spans["mhl.run W"], "mhl.run.state"); got != "failed" {
		t.Errorf("run state = %q, want failed", got)
	}
	if got := attr(spans["mhl.step Boom"], "mhl.step.status"); got != "failed" {
		t.Errorf("step status = %q, want failed", got)
	}
}

// Without a recording provider a run still hands an incoming trace context
// to the processes it starts: propagation does not depend on exporting.
func TestTraceEnvPropagatesWithoutExport(t *testing.T) {
	otel.SetTracerProvider(noop.NewTracerProvider())
	const parent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	ctx := propagation.TraceContext{}.Extract(context.Background(), propagation.MapCarrier{"traceparent": parent})
	dir := t.TempDir()
	src := writeFile(t, dir, "main.mh", `
workflow W {
    var op = ""
    output: { op: op }
    step S { op = cmd.exec(["sh", "-c", "printf '%s' \"$TRACEPARENT\""]).stdout }
}
`)
	res, err := execsvc.Run(execsvc.Request{Context: ctx, Source: src, BaseDir: dir})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Vars["op"] != parent {
		t.Errorf("cmd.exec saw TRACEPARENT %q, want the caller's %q", res.Vars["op"], parent)
	}
}

func spanNames(m map[string]sdktrace.ReadOnlySpan) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

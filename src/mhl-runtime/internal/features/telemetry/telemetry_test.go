package telemetry

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
)

const (
	parent  = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	spanID  = "00f067aa0ba902b7"
)

// memSink keeps what it is given; fail makes Export fail.
type memSink struct {
	mu     sync.Mutex
	spans  []SpanData
	fail   error
	closed bool
}

func (m *memSink) Export(_ context.Context, spans []SpanData) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	m.spans = append(m.spans, spans...)
	return nil
}

func (m *memSink) Close(context.Context) error { m.closed = true; return nil }

func (m *memSink) byName() map[string]SpanData {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]SpanData{}
	for _, s := range m.spans {
		out[s.Name] = s
	}
	return out
}

func install(t *testing.T, sink Sink, errw io.Writer) *Exporter {
	t.Helper()
	e := Install(sink, errw)
	t.Cleanup(func() { _ = e.Shutdown(context.Background()) })
	return e
}

func TestParseTraceparent(t *testing.T) {
	cases := []struct {
		in      string
		ok      bool
		sampled bool
	}{
		{parent, true, true},
		{"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00", true, false},
		{"01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-future", true, true}, // a later version, by its 00 prefix
		{"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-extra", false, false},
		{"ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", false, false},
		{"00-00000000000000000000000000000000-00f067aa0ba902b7-01", false, false},
		{"00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01", false, false},
		{"00-4BF92F3577B34DA6A3CE929D0E0E4736-00f067aa0ba902b7-01", false, false},
		{"garbage", false, false},
		{"", false, false},
	}
	for _, tc := range cases {
		sc, ok := parseTraceparent(tc.in)
		if ok != tc.ok || (ok && sc.Sampled != tc.sampled) {
			t.Errorf("parseTraceparent(%q) = %+v, %v; want ok=%v sampled=%v", tc.in, sc, ok, tc.ok, tc.sampled)
		}
	}
	sc, _ := parseTraceparent(parent)
	if got := formatTraceparent(sc); got != parent {
		t.Errorf("round trip = %q", got)
	}
}

// With no sink, nothing is recorded and a caller's trace context passes
// through to child processes unchanged.
func TestNoSinkPassesThrough(t *testing.T) {
	ctx := ExtractEnv(context.Background(), func(k string) string {
		return map[string]string{"TRACEPARENT": parent, "TRACESTATE": "k=v"}[k]
	})
	got, span := Start(ctx, "mhl.step S")
	if span != nil || got != ctx {
		t.Fatal("Start without a sink recorded a span")
	}
	vars := InjectEnv(got)
	if vars["TRACEPARENT"] != parent || vars["TRACESTATE"] != "k=v" {
		t.Errorf("InjectEnv = %v, want the caller's context back", vars)
	}
	if InjectEnv(context.Background()) != nil {
		t.Error("InjectEnv without a trace returned variables")
	}
	End(span, errors.New("nil span")) // must not panic
	span.SetAttributes(Step.String("x"))
	Annotate(got, "renamed", Step.String("x"))
}

// Spans nest under the caller's, end up at the sink with their parents, and
// the env a child gets names the innermost one.
func TestSpansReachSink(t *testing.T) {
	sink := &memSink{}
	e := install(t, sink, io.Discard)
	h := http.Header{}
	h.Set("Traceparent", parent)
	ctx := ExtractHTTP(context.Background(), h)

	runCtx, run := Start(ctx, "mhl.run", Resumed.Bool(false))
	Annotate(runCtx, "mhl.run W", Workflow.String("W"))
	stepCtx, step := Start(runCtx, "mhl.step S", StepIndex.Int(1))
	env := InjectEnv(stepCtx)
	End(step, nil)
	End(run, errors.New("boom"))
	if err := e.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	got := sink.byName()
	r, s := got["mhl.run W"], got["mhl.step S"]
	if r.TraceID != traceID || r.ParentSpanID != spanID {
		t.Errorf("run = %+v, want a child of the caller's span", r)
	}
	if s.TraceID != traceID || s.ParentSpanID != r.SpanID {
		t.Errorf("step = %+v, want a child of the run", s)
	}
	if env["TRACEPARENT"] != "00-"+traceID+"-"+s.SpanID+"-01" {
		t.Errorf("env = %v, want the step's span", env)
	}
	if r.Attributes["mhl.workflow"] != "W" || r.Attributes["mhl.resumed"] != false || s.Attributes["mhl.step.index"] != 1 {
		t.Errorf("attributes = %v / %v", r.Attributes, s.Attributes)
	}
	if r.Status != StatusError || r.Error != "boom" || s.Status != StatusOK || s.Error != "" {
		t.Errorf("status = %s %q / %s %q", r.Status, r.Error, s.Status, s.Error)
	}
	if r.End < r.Start || s.Start < r.Start {
		t.Errorf("times: run %d..%d, step from %d", r.Start, r.End, s.Start)
	}
}

// A root span starts a trace of its own; a caller that did not sample its
// trace gets no spans, and its context passes through.
func TestRootAndUnsampled(t *testing.T) {
	sink := &memSink{}
	e := install(t, sink, io.Discard)

	_, root := Start(context.Background(), "root")
	End(root, nil)

	unsampled := ExtractEnv(context.Background(), func(k string) string {
		if k == "TRACEPARENT" {
			return "00-" + traceID + "-" + spanID + "-00"
		}
		return ""
	})
	got, span := Start(unsampled, "child")
	if span != nil || got != unsampled {
		t.Error("an unsampled caller's trace was recorded")
	}
	_ = e.Flush(context.Background())
	r := sink.byName()["root"]
	if len(r.TraceID) != 32 || len(r.SpanID) != 16 || r.ParentSpanID != "" {
		t.Errorf("root span = %+v", r)
	}
}

func TestEndRedactsAndIsIdempotent(t *testing.T) {
	sink := &memSink{}
	e := install(t, sink, io.Discard)
	secret := "s3cr3t-telemetry-value"
	auth.Register(secret)
	_, span := Start(context.Background(), "op")
	End(span, errors.New("call failed with "+secret))
	End(span, nil)
	span.SetAttributes(Step.String("late"))
	_ = e.Flush(context.Background())
	if len(sink.spans) != 1 {
		t.Fatalf("spans = %d, want 1", len(sink.spans))
	}
	if d := sink.spans[0]; strings.Contains(d.Error, secret) || !strings.Contains(d.Error, "[REDACTED]") || d.Attributes["mhl.step"] != nil {
		t.Errorf("span = %+v", d)
	}
}

func TestInherit(t *testing.T) {
	h := http.Header{}
	h.Set("Traceparent", parent)
	reqCtx := ExtractHTTP(context.Background(), h)
	runCtx, cancel := context.WithCancel(context.Background())
	got := Inherit(runCtx, reqCtx)
	if SpanContextFrom(got).TraceID.String() != traceID {
		t.Error("Inherit dropped the trace context")
	}
	cancel()
	if got.Err() == nil {
		t.Error("Inherit lost the destination's cancellation")
	}
	if Inherit(runCtx, context.Background()) != runCtx {
		t.Error("Inherit without a trace context should return ctx unchanged")
	}
}

func TestExtractHTTPRejectsAmbiguous(t *testing.T) {
	h := http.Header{}
	h.Add("Traceparent", parent)
	h.Add("Traceparent", "00-"+strings.Repeat("1", 32)+"-"+strings.Repeat("2", 16)+"-01")
	if SpanContextFrom(ExtractHTTP(context.Background(), h)).IsValid() {
		t.Error("two traceparent headers were accepted")
	}
}

// A failing sink is reported once until it recovers, and Shutdown closes
// the sink, stops recording and reports drops.
func TestExporterFailureAndShutdown(t *testing.T) {
	sink := &memSink{fail: errors.New("collector down")}
	var errw strings.Builder
	e := Install(sink, &errw)
	for range 2 {
		_, s := Start(context.Background(), "x")
		End(s, nil)
		_ = e.Flush(context.Background())
	}
	if n := strings.Count(errw.String(), "collector down"); n != 1 {
		t.Errorf("failure reported %d times, want once:\n%s", n, errw.String())
	}
	sink.mu.Lock()
	sink.fail = nil
	sink.mu.Unlock()
	_, s := Start(context.Background(), "y")
	End(s, nil)
	e.dropped.Add(3)
	if err := e.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !sink.closed || len(sink.byName()) != 1 {
		t.Errorf("closed=%v spans=%v", sink.closed, sink.byName())
	}
	if !strings.Contains(errw.String(), "exporting again") || !strings.Contains(errw.String(), "dropped 3 span(s)") {
		t.Errorf("errw = %s", errw.String())
	}
	if _, after := Start(context.Background(), "after"); after != nil {
		t.Error("a span started after Shutdown is recording")
	}
}

// Shutdown is bounded by its ctx when the sink hangs.
func TestShutdownBounded(t *testing.T) {
	e := Install(hangSink{}, io.Discard)
	_, s := Start(context.Background(), "x")
	End(s, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := e.Shutdown(ctx); err == nil {
		t.Error("Shutdown of a hanging sink returned no error")
	}
	if time.Since(start) > 2*time.Second {
		t.Error("Shutdown waited past its ctx")
	}
}

type hangSink struct{}

func (hangSink) Export(ctx context.Context, _ []SpanData) error { <-ctx.Done(); return ctx.Err() }
func (hangSink) Close(context.Context) error                    { return nil }

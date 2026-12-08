// Package telemetry traces mhl runs: a span per run, step, agent call and
// attempt, blocking native op and extension call (the callers in execsvc and
// the interpreter decide what to wrap). It knows no tracing backend. Finished
// spans are plain records (SpanData) handed in batches to a Sink — in the CLI
// an extension of kind "telemetry", such as the official mhl.otel, which
// translates them for its backend. Changing backend, or tracing standard,
// means another extension, not another runtime.
//
// What the package does fix is how trace context travels, because callers
// and child processes must agree on it: W3C Trace Context, in a `traceparent`
// HTTP header or a TRACEPARENT environment variable, both ways. Propagation
// works with no sink installed: a run then records nothing and hands its
// caller's trace context on unchanged, so the processes it starts still join
// the caller's trace.
package telemetry

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
)

// TraceID identifies a trace; SpanID a span within it. The zero value of
// each is invalid.
type (
	TraceID [16]byte
	SpanID  [8]byte
)

// String is id in lower-case hex.
func (id TraceID) String() string { return hexString(id[:]) }

// String is id in lower-case hex.
func (id SpanID) String() string { return hexString(id[:]) }

// SpanContext is what a span hands to its children and to other processes.
type SpanContext struct {
	TraceID TraceID
	SpanID  SpanID
	// Sampled is the W3C trace-flags sampled bit: a caller that did not
	// sample its trace gets no spans from this one either.
	Sampled bool
	// State is the W3C tracestate list, carried along untouched.
	State string
}

// IsValid reports whether sc names a span.
func (sc SpanContext) IsValid() bool { return sc.TraceID != TraceID{} && sc.SpanID != SpanID{} }

// Span is a span being recorded. A nil *Span is a span that records nothing
// (no sink, or a caller that did not sample): every method accepts it.
type Span struct {
	exp    *Exporter
	sc     SpanContext
	parent SpanID
	start  time.Time

	mu    sync.Mutex
	name  string
	attrs map[string]any
	ended bool
}

type ctxKey struct{}

// ctxVal is what a context carries: the current span context, and the span
// itself when this process is recording it.
type ctxVal struct {
	sc   SpanContext
	span *Span
}

func fromContext(ctx context.Context) ctxVal {
	v, _ := ctx.Value(ctxKey{}).(ctxVal)
	return v
}

// SpanContextFrom returns the span context ctx carries, if any.
func SpanContextFrom(ctx context.Context) SpanContext { return fromContext(ctx).sc }

// withRemote returns ctx carrying sc as a span this process does not record:
// the caller's, received in a header or the environment.
func withRemote(ctx context.Context, sc SpanContext) context.Context {
	return context.WithValue(ctx, ctxKey{}, ctxVal{sc: sc})
}

// Start starts a span named name under the span in ctx, if any, and returns
// ctx carrying it. With no sink installed, or under a caller that did not
// sample its trace, it records nothing: ctx comes back unchanged and the span
// is nil.
func Start(ctx context.Context, name string, attrs ...Attr) (context.Context, *Span) {
	exp := current.Load()
	parent := fromContext(ctx).sc
	if exp == nil || (parent.IsValid() && !parent.Sampled) {
		return ctx, nil
	}
	sc := SpanContext{TraceID: parent.TraceID, SpanID: newSpanID(), Sampled: true, State: parent.State}
	if !parent.IsValid() {
		sc.TraceID = newTraceID()
	}
	s := &Span{exp: exp, sc: sc, parent: parent.SpanID, start: time.Now(), name: name}
	s.SetAttributes(attrs...)
	return context.WithValue(ctx, ctxKey{}, ctxVal{sc: sc, span: s}), s
}

// SetAttributes adds attrs to s, replacing any of the same key. After End it
// does nothing.
func (s *Span) SetAttributes(attrs ...Attr) {
	if s == nil || len(attrs) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended { // the record is out: its map is the sink's now
		return
	}
	if s.attrs == nil {
		s.attrs = make(map[string]any, len(attrs))
	}
	for _, a := range attrs {
		s.attrs[string(a.Key)] = a.Value
	}
}

// SetName renames s.
func (s *Span) SetName(name string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.name = name
	s.mu.Unlock()
}

// Annotate renames the span in ctx, when name is not "", and adds attrs to it:
// for what a span learns only after it started (a run's workflow and session).
func Annotate(ctx context.Context, name string, attrs ...Attr) {
	s := fromContext(ctx).span
	if name != "" {
		s.SetName(name)
	}
	s.SetAttributes(attrs...)
}

// End ends span and hands it to the sink it started under. A non-nil err
// marks it failed, with err's message redacted the way run output is, so a
// resolved credential never leaves the process. Ending a span twice, or a nil
// one, does nothing.
func End(span *Span, err error) {
	if span == nil {
		return
	}
	end := time.Now()
	span.mu.Lock()
	if span.ended {
		span.mu.Unlock()
		return
	}
	span.ended = true
	d := SpanData{
		TraceID:    hexString(span.sc.TraceID[:]),
		SpanID:     hexString(span.sc.SpanID[:]),
		TraceState: span.sc.State,
		Name:       span.name,
		Start:      span.start.UnixNano(),
		End:        end.UnixNano(),
		Attributes: span.attrs,
		Status:     StatusOK,
	}
	span.mu.Unlock()
	if span.parent != (SpanID{}) {
		d.ParentSpanID = hexString(span.parent[:])
	}
	if err != nil {
		d.Status, d.Error = StatusError, auth.Redact(err.Error())
	}
	span.exp.enqueue(d)
}

// Inherit returns ctx carrying the trace context of from: for work that
// outlives the request that started it (an async run), which must not inherit
// the request's cancellation but still belongs to its trace. ctx comes back
// unchanged when from carries no valid trace context.
func Inherit(ctx, from context.Context) context.Context {
	sc := fromContext(from).sc
	if !sc.IsValid() {
		return ctx
	}
	return withRemote(ctx, sc)
}

func newTraceID() TraceID {
	var id TraceID
	for id == (TraceID{}) {
		putUint64(id[:8], rand.Uint64())
		putUint64(id[8:], rand.Uint64())
	}
	return id
}

func newSpanID() SpanID {
	var id SpanID
	for id == (SpanID{}) {
		putUint64(id[:], rand.Uint64())
	}
	return id
}

func putUint64(b []byte, v uint64) {
	for i := range 8 {
		b[i] = byte(v >> (56 - 8*i))
	}
}

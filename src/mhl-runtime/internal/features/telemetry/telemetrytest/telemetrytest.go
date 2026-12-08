// Package telemetrytest records the spans a test's code makes, in memory.
package telemetrytest

import (
	"context"
	"io"
	"sync"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
)

// Recorder is a telemetry.Sink keeping every span it is given.
type Recorder struct {
	exp   *telemetry.Exporter
	mu    sync.Mutex
	spans []telemetry.SpanData
}

// Record installs a Recorder as the span sink until t ends.
func Record(t testing.TB) *Recorder {
	t.Helper()
	r := &Recorder{}
	r.exp = telemetry.Install(r, io.Discard)
	t.Cleanup(func() { _ = r.exp.Shutdown(context.Background()) })
	return r
}

func (r *Recorder) Export(_ context.Context, spans []telemetry.SpanData) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.spans = append(r.spans, spans...)
	return nil
}

func (r *Recorder) Close(context.Context) error { return nil }

// Spans flushes the spans ended so far and returns every span recorded.
func (r *Recorder) Spans() []telemetry.SpanData {
	_ = r.exp.Flush(context.Background())
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]telemetry.SpanData(nil), r.spans...)
}

// Trace returns the recorded spans of one trace, by name (the last span of
// each name wins).
func (r *Recorder) Trace(traceID string) map[string]telemetry.SpanData {
	out := map[string]telemetry.SpanData{}
	for _, s := range r.Spans() {
		if s.TraceID == traceID {
			out[s.Name] = s
		}
	}
	return out
}

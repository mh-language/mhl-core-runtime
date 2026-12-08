package mcpserver_test

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"
)

// A traceparent header makes the run a request starts a child of the
// caller's span: a synchronous tools/call, and a run/start whose run
// outlives the request.
func TestHTTPRunJoinsCallerTrace(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(noop.NewTracerProvider())
		_ = tp.Shutdown(context.Background())
	})

	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	header := func(parent string) map[string]string {
		return map[string]string{"Traceparent": "00-" + traceID + "-" + parent + "-01"}
	}
	ts := newHTTPServer(t, "", nil)
	sid := initHTTPSession(t, ts.URL)

	_, body := postMCP(t, ts.URL, sid, rpcMap(2, "tools/call", map[string]any{
		"name": "Greet", "arguments": map[string]any{"name": "ana"},
	}), header("1111111111111111"))
	if body["error"] != nil {
		t.Fatalf("tools/call: %v", body["error"])
	}

	_, body = postMCP(t, ts.URL, sid, rpcMap(3, "run/start", map[string]any{
		"name": "Greet", "arguments": map[string]any{"name": "bo"},
	}), header("2222222222222222"))
	runID, _ := body["result"].(map[string]any)["runId"].(string)
	if final := pollRun(t, ts.URL, sid, runID); final["state"] != "completed" {
		t.Fatalf("run/start ended %v", final["state"])
	}

	parents := map[string]bool{}
	for _, s := range rec.Ended() {
		if s.Name() == "mhl.run Greet" && s.SpanContext().TraceID().String() == traceID {
			parents[s.Parent().SpanID().String()] = true
		}
	}
	for _, want := range []string{"1111111111111111", "2222222222222222"} {
		if !parents[want] {
			t.Errorf("no run span under the caller span %s; parents seen: %v", want, parents)
		}
	}
}

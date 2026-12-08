package a2aserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"
)

// A message/send carrying a traceparent header runs its task as a child of
// the caller's span, though the task outlives the request.
func TestMessageSendJoinsCallerTrace(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(noop.NewTracerProvider())
		_ = tp.Shutdown(context.Background())
	})

	ts := newTestServer(t, map[string]string{"g.mh": greet})
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "message/send",
		"params": map[string]any{
			"message":       map[string]any{"metadata": map[string]any{"skill": "Greet", "input": map[string]any{"name": "bo"}}},
			"configuration": map[string]any{"blocking": true},
		},
	})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	for _, s := range rec.Ended() {
		if s.Name() != "mhl.run Greet" {
			continue
		}
		if got := s.SpanContext().TraceID().String(); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
			t.Errorf("run trace id = %s, want the caller's", got)
		}
		if got := s.Parent().SpanID().String(); got != "00f067aa0ba902b7" {
			t.Errorf("run parent span = %s, want the caller's", got)
		}
		return
	}
	t.Fatal("no mhl.run Greet span recorded")
}

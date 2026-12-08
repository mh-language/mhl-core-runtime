package telemetry

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
)

const (
	parent  = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
)

func envOf(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func TestConfigured(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"nothing set", nil, false},
		{"endpoint", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://c:4318"}, true},
		{"traces endpoint", map[string]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://c:4318/v1/traces"}, true},
		{"sdk disabled", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://c:4318", "OTEL_SDK_DISABLED": "TRUE"}, false},
		{"exporter none", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://c:4318", "OTEL_TRACES_EXPORTER": "none"}, false},
		{"exporter otlp", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://c:4318", "OTEL_TRACES_EXPORTER": "otlp"}, true},
		{"exporter alone", map[string]string{"OTEL_TRACES_EXPORTER": "otlp"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := configured(envOf(tc.env)); got != tc.want {
				t.Errorf("configured = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestProtocol(t *testing.T) {
	cases := []struct {
		env  map[string]string
		want string
	}{
		{nil, ""},
		{map[string]string{"OTEL_EXPORTER_OTLP_PROTOCOL": "grpc"}, "grpc"},
		{map[string]string{"OTEL_EXPORTER_OTLP_PROTOCOL": "grpc", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL": "HTTP/Protobuf"}, "http/protobuf"},
	}
	for _, tc := range cases {
		if got := protocol(envOf(tc.env)); got != tc.want {
			t.Errorf("protocol(%v) = %q, want %q", tc.env, got, tc.want)
		}
	}
}

// Init refuses an OTLP protocol it does not export and leaves things as
// they were; with no endpoint it is a no-op.
func TestInitProtocolAndNoop(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	shutdown, err := Init(context.Background(), "test", &strings.Builder{})
	if err != nil {
		t.Fatalf("Init without an endpoint: %v", err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Errorf("no-op shutdown: %v", err)
	}

	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "grpc")
	if _, err := Init(context.Background(), "test", &strings.Builder{}); err == nil || !strings.Contains(err.Error(), `"grpc"`) {
		t.Errorf("Init with grpc: err = %v, want one naming the protocol", err)
	}
}

// A TRACEPARENT read from the environment comes back out as the same trace,
// and a context with no trace context injects nothing.
func TestEnvRoundTrip(t *testing.T) {
	ctx := ExtractEnv(context.Background(), envOf(map[string]string{"TRACEPARENT": parent, "TRACESTATE": "k=v"}))
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() || !sc.IsRemote() || sc.TraceID().String() != traceID {
		t.Fatalf("extracted span context = %+v, want remote trace %s", sc, traceID)
	}
	vars := InjectEnv(ctx)
	if vars["TRACEPARENT"] != parent || vars["TRACESTATE"] != "k=v" {
		t.Errorf("InjectEnv = %v, want the variables back", vars)
	}

	if got := InjectEnv(context.Background()); got != nil {
		t.Errorf("InjectEnv without a trace = %v, want nil", got)
	}
	bad := ExtractEnv(context.Background(), envOf(map[string]string{"TRACEPARENT": "garbage"}))
	if trace.SpanContextFromContext(bad).IsValid() {
		t.Error("an invalid TRACEPARENT produced a span context")
	}
}

func TestExtractHTTPAndInherit(t *testing.T) {
	h := http.Header{}
	h.Set("Traceparent", parent)
	reqCtx := ExtractHTTP(context.Background(), h)
	if got := trace.SpanContextFromContext(reqCtx).TraceID().String(); got != traceID {
		t.Fatalf("trace id = %s, want %s", got, traceID)
	}

	// The run context keeps its own cancellation and takes only the trace.
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := Inherit(runCtx, reqCtx)
	if trace.SpanContextFromContext(got).TraceID().String() != traceID {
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

// End marks the span failed with the error's message redacted.
func TestEndRedactsError(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	defer func() { _ = tp.Shutdown(context.Background()) }()

	secret := "s3cr3t-telemetry-value"
	auth.Register(secret)
	_, span := tp.Tracer("t").Start(context.Background(), "op")
	End(span, errors.New("call failed with "+secret))

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(spans))
	}
	desc := spans[0].Status().Description
	if strings.Contains(desc, secret) || !strings.Contains(desc, "[REDACTED]") {
		t.Errorf("status description = %q, want the secret redacted", desc)
	}
	for _, ev := range spans[0].Events() {
		for _, a := range ev.Attributes {
			if strings.Contains(a.Value.Emit(), secret) {
				t.Errorf("event %s attribute %s leaks the secret", ev.Name, a.Key)
			}
		}
	}
}

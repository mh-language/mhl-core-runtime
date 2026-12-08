// Package telemetry traces mhl runs with OpenTelemetry: a span per run, step,
// agent call and attempt, blocking native op and extension call (the callers
// in execsvc and the interpreter decide what to wrap; this package only starts
// and ends spans and moves trace context in and out of the process).
//
// Exporting is off unless the standard OTLP endpoint variables are set (see
// Init), and then goes over OTLP/HTTP. Trace context is W3C Trace Context: it
// arrives in a `traceparent` HTTP header or a TRACEPARENT environment
// variable, and leaves the same two ways. Propagation works whether or not
// exporting is on, so an mhl process that exports nothing still hands its
// caller's trace on to the processes it starts.
package telemetry

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
)

// instrumentation names the tracer every mhl span comes from.
const instrumentation = "github.com/mh-language/mhl-core-runtime"

// propagator reads and writes W3C trace context. It is this package's own,
// not the OpenTelemetry global, so propagation does not depend on Init.
var propagator = propagation.TraceContext{}

// Init turns exporting on when OTEL_EXPORTER_OTLP_ENDPOINT or
// OTEL_EXPORTER_OTLP_TRACES_ENDPOINT is set, unless OTEL_SDK_DISABLED is
// "true" or OTEL_TRACES_EXPORTER names an exporter other than "otlp". The
// exporter reads the other OTEL_EXPORTER_OTLP_* variables (headers, timeout,
// compression, TLS: see otlpClient), the sampler follows OTEL_TRACES_SAMPLER
// and the batcher OTEL_BSP_*, and the resource
// takes OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES over the defaults
// service.name "mhl" and service.version = version.
//
// An export that fails later (a collector down mid-run) is reported on errw,
// redacted, and never fails the run. shutdown flushes the spans still
// buffered; bound it with its ctx, so an unreachable collector cannot hold the
// process open. Without the variables Init changes nothing and shutdown does
// nothing. A protocol other than http/protobuf is an error, and exporting
// stays off.
func Init(ctx context.Context, version string, errw io.Writer) (shutdown func(context.Context) error, err error) {
	shutdown = func(context.Context) error { return nil }
	if !configured(os.Getenv) {
		return shutdown, nil
	}
	if p := protocol(os.Getenv); p != "" && p != "http/protobuf" {
		return shutdown, fmt.Errorf("telemetry: OTLP protocol %q is not supported: mhl exports traces over http/protobuf", p)
	}
	client, err := newOTLPClient(os.Getenv, version)
	if err != nil {
		return shutdown, fmt.Errorf("telemetry: %w", err)
	}
	exporter, err := otlptrace.New(ctx, client)
	if err != nil {
		return shutdown, fmt.Errorf("telemetry: %w", err)
	}
	res, err := resource.New(ctx,
		resource.WithAttributes(
			attribute.String("service.name", "mhl"),
			attribute.String("service.version", version),
		),
		// Later options win: the environment overrides the defaults above.
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
	)
	if res == nil {
		_ = exporter.Shutdown(ctx)
		return shutdown, fmt.Errorf("telemetry: resource: %w", err)
	}
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		fmt.Fprintf(errw, "mhl: telemetry: %s\n", auth.Redact(err.Error()))
	}))
	provider := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter), sdktrace.WithResource(res))
	otel.SetTracerProvider(provider)
	return provider.Shutdown, nil
}

// configured reports whether the environment asks for OTLP trace export.
func configured(getenv func(string) string) bool {
	if strings.EqualFold(strings.TrimSpace(getenv("OTEL_SDK_DISABLED")), "true") {
		return false
	}
	if e := strings.TrimSpace(getenv("OTEL_TRACES_EXPORTER")); e != "" && !strings.EqualFold(e, "otlp") {
		return false
	}
	return getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != "" || getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != ""
}

// protocol is the OTLP protocol the environment asks for, the traces-specific
// variable first; "" means the default, http/protobuf.
func protocol(getenv func(string) string) string {
	if p := strings.TrimSpace(getenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL")); p != "" {
		return strings.ToLower(p)
	}
	return strings.ToLower(strings.TrimSpace(getenv("OTEL_EXPORTER_OTLP_PROTOCOL")))
}

// Start starts a span named name under the span in ctx, if any.
func Start(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	return otel.Tracer(instrumentation).Start(ctx, name, trace.WithAttributes(attrs...))
}

// Annotate renames the span in ctx, when name is not "", and adds attrs to it:
// for what a span learns only after it started (a run's workflow and session).
func Annotate(ctx context.Context, name string, attrs ...attribute.KeyValue) {
	span := trace.SpanFromContext(ctx)
	if name != "" {
		span.SetName(name)
	}
	span.SetAttributes(attrs...)
}

// End ends span. A non-nil err marks it failed, with err's message redacted
// the way run output is, so a resolved credential never reaches a collector.
func End(span trace.Span, err error) {
	if err != nil {
		msg := auth.Redact(err.Error())
		span.SetStatus(codes.Error, msg)
		span.AddEvent("exception", trace.WithAttributes(attribute.String("exception.message", msg)))
	}
	span.End()
}

// ExtractHTTP returns ctx carrying the trace context of h's traceparent and
// tracestate headers, or ctx itself when h has none (or an invalid one).
func ExtractHTTP(ctx context.Context, h http.Header) context.Context {
	return propagator.Extract(ctx, propagation.HeaderCarrier(h))
}

// ExtractEnv returns ctx carrying the trace context of the TRACEPARENT and
// TRACESTATE variables getenv reads, or ctx itself when there is none.
func ExtractEnv(ctx context.Context, getenv func(string) string) context.Context {
	carrier := envCarrier{}
	for _, name := range envNames {
		if v := getenv(name); v != "" {
			carrier.Set(name, v)
		}
	}
	return propagator.Extract(ctx, carrier)
}

// Inherit returns ctx carrying the trace context of from: for work that
// outlives the request that started it (an async run), which must not inherit
// the request's cancellation but still belongs to its trace. ctx comes back
// unchanged when from carries no valid trace context.
func Inherit(ctx, from context.Context) context.Context {
	sc := trace.SpanContextFromContext(from)
	if !sc.IsValid() {
		return ctx
	}
	return trace.ContextWithSpanContext(ctx, sc)
}

// InjectEnv returns the TRACEPARENT (and TRACESTATE, when there is one) a
// child process should see so its spans join the trace in ctx, or nil when
// ctx carries no valid trace context.
func InjectEnv(ctx context.Context) map[string]string {
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return nil
	}
	carrier := envCarrier{}
	propagator.Inject(ctx, carrier)
	out := make(map[string]string, len(carrier))
	for k, v := range carrier {
		out[strings.ToUpper(k)] = v
	}
	return out
}

// envNames are the environment variables that carry trace context, as the
// OpenTelemetry specification names them for process environments.
var envNames = []string{"TRACEPARENT", "TRACESTATE"}

// envCarrier adapts the W3C header names the propagator uses (lower case) to
// a set of variables; keys are stored lower case.
type envCarrier map[string]string

func (c envCarrier) Get(key string) string { return c[strings.ToLower(key)] }

func (c envCarrier) Set(key, value string) { c[strings.ToLower(key)] = value }

func (c envCarrier) Keys() []string {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	return keys
}

package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
)

// defaultTimeout is how long one export may take, retries included, when
// OTEL_EXPORTER_OTLP_[TRACES_]TIMEOUT does not say.
const defaultTimeout = 10 * time.Second

// exporter sends span batches with an OTLP client chosen by the protocol
// variables. The client reads the other OTEL_EXPORTER_OTLP_* variables
// itself (endpoint, headers, timeout, compression, TLS).
type exporter struct {
	getenv func(string) string

	mu          sync.Mutex // one export at a time, and the fields below
	hostVersion string
	client      otlptrace.Client
	started     bool
	res         *resourcepb.Resource
}

func newExporter(getenv func(string) string) *exporter { return &exporter{getenv: getenv} }

func (e *exporter) setHostVersion(v string) {
	e.mu.Lock()
	e.hostVersion = v
	e.mu.Unlock()
}

// env reads the traces-specific variable for name, else the general one.
func (e *exporter) env(name string) string {
	if v := strings.TrimSpace(e.getenv("OTEL_EXPORTER_OTLP_TRACES_" + name)); v != "" {
		return v
	}
	return strings.TrimSpace(e.getenv("OTEL_EXPORTER_OTLP_" + name))
}

// disabled reports whether the environment turns trace export off.
func (e *exporter) disabled() bool {
	if strings.EqualFold(strings.TrimSpace(e.getenv("OTEL_SDK_DISABLED")), "true") {
		return true
	}
	x := strings.TrimSpace(e.getenv("OTEL_TRACES_EXPORTER"))
	return x != "" && !strings.EqualFold(x, "otlp")
}

// timeout is the bound of one export call.
func (e *exporter) timeout() time.Duration {
	if ms, err := strconv.Atoi(e.env("TIMEOUT")); err == nil && ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	return defaultTimeout
}

// newClient picks the OTLP client for the configured protocol.
func (e *exporter) newClient() (otlptrace.Client, error) {
	switch p := strings.ToLower(e.env("PROTOCOL")); p {
	case "", "http/protobuf":
		return otlptracehttp.NewClient(), nil
	case "grpc":
		return otlptracegrpc.NewClient(), nil
	default:
		return nil, fmt.Errorf("OTLP protocol %q is not supported: use http/protobuf or grpc", p)
	}
}

func (e *exporter) export(ctx context.Context, spans []span) error {
	if e.disabled() || len(spans) == 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.started {
		client, err := e.newClient()
		if err != nil {
			return err
		}
		if err := client.Start(ctx); err != nil {
			return fmt.Errorf("starting the OTLP client: %w", err)
		}
		e.client, e.started = client, true
		e.res = resource(e.getenv, e.hostVersion)
	}
	rs, skipped := toOTLP(spans, e.res, e.hostVersion)
	var err error
	if len(rs) > 0 {
		err = e.client.UploadTraces(ctx, rs)
	}
	if skipped > 0 {
		err = errors.Join(err, fmt.Errorf("%d span record(s) with invalid ids were dropped", skipped))
	}
	return err
}

func (e *exporter) stop(ctx context.Context) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.started {
		if err := e.client.Stop(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "mhl-otel: stopping the OTLP client: %v\n", err)
		}
		e.started = false
	}
}

// resource describes the process the spans come from: service.name from
// OTEL_SERVICE_NAME, else OTEL_RESOURCE_ATTRIBUTES, else "mhl";
// service.version the runtime's version unless OTEL_RESOURCE_ATTRIBUTES sets
// it; and every other OTEL_RESOURCE_ATTRIBUTES entry.
func resource(getenv func(string) string, hostVersion string) *resourcepb.Resource {
	attrs := map[string]string{"service.name": "mhl"}
	if hostVersion != "" {
		attrs["service.version"] = hostVersion
	}
	for _, pair := range strings.Split(getenv("OTEL_RESOURCE_ATTRIBUTES"), ",") {
		k, v, ok := strings.Cut(pair, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			continue
		}
		if dv, err := url.PathUnescape(strings.TrimSpace(v)); err == nil {
			attrs[k] = dv
		}
	}
	if name := strings.TrimSpace(getenv("OTEL_SERVICE_NAME")); name != "" {
		attrs["service.name"] = name
	}
	res := &resourcepb.Resource{}
	for _, k := range slices.Sorted(maps.Keys(attrs)) {
		res.Attributes = append(res.Attributes, stringKV(k, attrs[k]))
	}
	res.Attributes = append(res.Attributes,
		stringKV("telemetry.sdk.name", "mhl"),
		stringKV("telemetry.sdk.language", "go"),
	)
	return res
}

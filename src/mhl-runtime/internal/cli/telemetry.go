package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/extension/external"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
)

// telemetryEnv names the extension a run's spans go to: the id of an
// installed (or bundled) extension of kind telemetryKind, such as the
// official mhl.otel. Unset, nothing is recorded; trace context still passes
// through to child processes.
const telemetryEnv = "MHL_TELEMETRY"

// telemetryKind is the extension kind that receives spans. Its one operation,
// `export(spans)`, gets a batch of telemetry.SpanData.
const telemetryKind = "telemetry"

// telemetryFlush bounds how long a command waits, on its way out, for the
// spans still queued to reach the extension.
const telemetryFlush = 5 * time.Second

// startTelemetry sends spans to the extension MHL_TELEMETRY names, found the
// way a run finds its extensions (the project lock in the working directory,
// then the bundle), and returns the func that flushes and stops it, to defer.
// A missing or failing extension is reported on errw and leaves tracing off:
// a run never fails for want of its traces.
func startTelemetry(errw io.Writer) (flush func()) {
	id := strings.TrimSpace(os.Getenv(telemetryEnv))
	if id == "" {
		return func() {}
	}
	set, err := external.Discover(".")
	if err != nil {
		fmt.Fprintf(errw, "mhl: tracing off: reading %s: %v\n", external.LockPath, err)
		return func() {}
	}
	for _, p := range append(set.Problems(), set.Load(extension.Use{Kind: telemetryKind, Provider: id})...) {
		if p.ID == id {
			fmt.Fprintf(errw, "mhl: tracing off: %s=%s: %s\n", telemetryEnv, id, p.Message)
			return func() {}
		}
	}
	reg := extension.NewBuiltinRegistry(serveHost{client: http.DefaultClient, log: func(s string) { fmt.Fprintln(errw, s) }})
	for _, ext := range set.Extensions() {
		if err := reg.TryRegister(ext); err != nil {
			fmt.Fprintf(errw, "warning: extension %q not loaded: %v\n", ext.ID(), err)
		}
	}
	sink, err := telemetrySink(reg, id)
	if err != nil {
		set.CloseAll()
		fmt.Fprintf(errw, "mhl: tracing off: %s=%s: %v\n", telemetryEnv, id, err)
		return func() {}
	}
	exp := telemetry.Install(sink, errw)
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), telemetryFlush)
		defer cancel()
		if err := exp.Shutdown(ctx); err != nil {
			fmt.Fprintf(errw, "mhl: telemetry: flushing traces: %v\n", err)
		}
		set.CloseAll()
	}
}

// telemetrySink binds the extension id, of kind telemetryKind, from reg.
func telemetrySink(reg *extension.Registry, id string) (telemetry.Sink, error) {
	if _, err := reg.Lookup(telemetryKind, id); err != nil {
		var le *extension.LookupError
		if errors.As(err, &le) && le.Code == "unknown-extension-provider" {
			return nil, fmt.Errorf("extension %q is not installed (mhl extension install %s)", id, id)
		}
		return nil, err
	}
	decl := extension.Declaration{Kind: telemetryKind, Provider: id, Name: "telemetry"}
	inst, err := reg.Resolve(decl)
	if err != nil {
		return nil, fmt.Errorf("binding %q: %w", id, err)
	}
	return &extSink{inst: inst, decl: decl}, nil
}

// extSink hands span batches to a bound telemetry extension.
type extSink struct {
	inst extension.Instance
	decl extension.Declaration
}

func (s *extSink) Export(ctx context.Context, spans []telemetry.SpanData) error {
	_, err := s.inst.Call(ctx, extension.CallRequest{
		Declaration: s.decl,
		Method:      "export",
		NamedArgs:   map[string]extension.Value{"spans": spans},
	})
	return err
}

// Close does nothing: the extension process is stopped with the rest of the
// set startTelemetry discovered, after the last export.
func (s *extSink) Close(context.Context) error { return nil }

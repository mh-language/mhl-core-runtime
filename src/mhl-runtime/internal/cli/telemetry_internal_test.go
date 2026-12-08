package cli

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
)

// fakeSink is an in-process extension of kind "telemetry" keeping the spans
// its export method receives, as JSON would carry them.
type fakeSink struct {
	mu    sync.Mutex
	spans []map[string]any
}

func (f *fakeSink) ID() string      { return "test.sink" }
func (f *fakeSink) Version() string { return "0.0.1" }
func (f *fakeSink) Declarations() []extension.DeclarationSpec {
	return []extension.DeclarationSpec{{Kind: telemetryKind, Methods: []extension.MethodSpec{{Name: "export"}}}}
}
func (f *fakeSink) Validate(extension.Declaration) []extension.Diagnostic { return nil }
func (f *fakeSink) Bind(extension.Declaration, extension.HostContext) (extension.Instance, error) {
	return f, nil
}
func (f *fakeSink) Methods() []extension.MethodSpec { return f.Declarations()[0].Methods }
func (f *fakeSink) Call(_ context.Context, req extension.CallRequest) (extension.Value, error) {
	if req.Method != "export" || req.Declaration.Kind != telemetryKind {
		return nil, nil
	}
	b, err := json.Marshal(req.NamedArgs["spans"])
	if err != nil {
		return nil, err
	}
	var spans []map[string]any
	if err := json.Unmarshal(b, &spans); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.spans = append(f.spans, spans...)
	f.mu.Unlock()
	return nil, nil
}

// The extension a run's spans go to receives them through `export`, as the
// JSON records the wire carries.
func TestTelemetrySinkExportsThroughExtension(t *testing.T) {
	fake := &fakeSink{}
	reg := extension.NewRegistry(serveHost{})
	reg.Register(fake)
	sink, err := telemetrySink(reg, "test.sink")
	if err != nil {
		t.Fatal(err)
	}
	exp := telemetry.Install(sink, &strings.Builder{})
	_, span := telemetry.Start(context.Background(), "mhl.run W", telemetry.Workflow.String("W"))
	telemetry.End(span, nil)
	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.spans) != 1 {
		t.Fatalf("export received %d span(s), want 1", len(fake.spans))
	}
	got := fake.spans[0]
	attrs, _ := got["attributes"].(map[string]any)
	if got["name"] != "mhl.run W" || got["status"] != "ok" || attrs["mhl.workflow"] != "W" || len(got["trace_id"].(string)) != 32 {
		t.Errorf("span = %v", got)
	}
}

func TestTelemetrySinkErrors(t *testing.T) {
	reg := extension.NewRegistry(serveHost{})
	if _, err := telemetrySink(reg, "nope.otel"); err == nil || !strings.Contains(err.Error(), "mhl extension install nope.otel") {
		t.Errorf("unknown id: err = %v", err)
	}
	reg.Register(&otherKind{})
	if _, err := telemetrySink(reg, "test.other"); err == nil || !strings.Contains(err.Error(), `does not serve kind "telemetry"`) {
		t.Errorf("wrong kind: err = %v", err)
	}
}

// An MHL_TELEMETRY naming nothing installed is reported and leaves tracing
// off; the command goes on.
func TestStartTelemetryMissingExtension(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv(telemetryEnv, "nope.otel")
	t.Setenv("MHL_BUNDLED_EXTENSIONS", "")
	var errw strings.Builder
	startTelemetry(&errw)()
	if !strings.Contains(errw.String(), "tracing off") || !strings.Contains(errw.String(), "nope.otel") {
		t.Errorf("errw = %q", errw.String())
	}
	if _, span := telemetry.Start(context.Background(), "x"); span != nil {
		t.Error("tracing is on after a failed start")
	}
}

type otherKind struct{ fakeSink }

func (o *otherKind) ID() string { return "test.other" }
func (o *otherKind) Declarations() []extension.DeclarationSpec {
	return []extension.DeclarationSpec{{Kind: "queue"}}
}

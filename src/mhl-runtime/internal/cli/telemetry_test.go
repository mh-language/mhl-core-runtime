package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry/telemetrytest"
)

// `mhl run` started with a TRACEPARENT runs as a child of that span.
func TestRunJoinsTraceparentFromEnv(t *testing.T) {
	rec := telemetrytest.Record(t)
	t.Setenv("TRACEPARENT", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	// No MHL_TELEMETRY: the command must leave the recorder in place.
	t.Setenv("MHL_TELEMETRY", "")

	dir := t.TempDir()
	file := filepath.Join(dir, "p.mh")
	if err := os.WriteFile(file, []byte("workflow W {\n    step S { }\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := cli.Run([]string{"run", file, "--state-dir", dir}, &out); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	for _, s := range rec.Spans() {
		if s.Name == "mhl.run W" {
			if s.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || s.ParentSpanID != "00f067aa0ba902b7" {
				t.Errorf("run span trace/parent = %s/%s, want the TRACEPARENT's", s.TraceID, s.ParentSpanID)
			}
			return
		}
	}
	t.Fatal("no mhl.run W span recorded")
}

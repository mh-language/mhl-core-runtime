package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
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

// A router call is one mhl.router span naming the agent chosen and who chose
// it; the agent's own call is its child.
func TestRouterSpanParentsTheAgentCall(t *testing.T) {
	rec := telemetrytest.Record(t)
	t.Setenv("MHL_TELEMETRY", "")

	dir := t.TempDir()
	file := filepath.Join(dir, "p.mh")
	src := `
agent Billing { command: "echo" args: ["billing:", "${prompt}"] }
agent Support { command: "echo" args: ["support:", "${prompt}"] }

router Frontdesk {
    agents: [Billing, Support]
    on select(prompt) { return nameof(Billing) }
}

workflow W {
    step S { log(Frontdesk.run(prompt: "invoice")) }
}
`
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := cli.Run([]string{"run", file, "--state-dir", dir}, &out); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	var router, agent *telemetry.SpanData
	for _, s := range rec.Spans() {
		switch s.Name {
		case "mhl.router Frontdesk":
			router = &s
		case "mhl.agent Billing":
			agent = &s
		}
	}
	if router == nil || agent == nil {
		t.Fatalf("missing spans: router=%v agent=%v", router, agent)
	}
	if agent.ParentSpanID != router.SpanID {
		t.Errorf("agent span parent = %s, want the router span %s", agent.ParentSpanID, router.SpanID)
	}
	if router.Attributes["mhl.router.agent"] != "Billing" || router.Attributes["mhl.router.by"] != "select" {
		t.Errorf("router span attributes = %v", router.Attributes)
	}
}

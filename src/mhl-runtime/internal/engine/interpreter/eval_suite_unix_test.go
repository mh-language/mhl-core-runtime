//go:build !windows

package interpreter

import (
	"context"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry/telemetrytest"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

// An eval is one span, with one child per run of a case; whatever a run and
// its scorers call — the workflow's agent, a judge — nests under that run.
func TestEvalSpans(t *testing.T) {
	rec := telemetrytest.Record(t)
	prog, err := parser.Parse(`
agent Echo { command: "echo" }
agent Judge {
    command: "echo"
    args: ["good"]
}
workflow W {
    input text: string
    var said = ""
    output: { said: said }
    step S { said = Echo.run(prompt: text) }
}
eval E {
    workflow: W
    cases: [{ input: { text: "a" } }, { input: { text: "b" } }]
    repeat: 2
    concurrency: 2
    score: { judged: (c, run) -> Judge.run(prompt: run.output.said).contains("good") }
}
`)
	if err != nil {
		t.Fatal(err)
	}
	results, err := RunEvals(context.Background(), prog, "main.mh", EvalOptions{})
	if err != nil || len(results) != 1 || len(results[0].Runs) != 4 {
		t.Fatalf("results = %+v, err = %v", results, err)
	}
	var eval telemetry.SpanData
	runs := map[string]telemetry.SpanData{}
	agents := map[string]int{}
	spans := rec.Spans()
	for _, s := range spans {
		switch s.Name {
		case "mhl.eval E":
			eval = s
		case "mhl.eval.run":
			runs[s.SpanID] = s
		}
	}
	if eval.SpanID == "" || eval.Attributes["mhl.eval"] != "E" || eval.Attributes["mhl.workflow"] != "W" {
		t.Fatalf("eval span = %+v", eval)
	}
	if len(runs) != 4 {
		t.Fatalf("run spans = %d, want 4", len(runs))
	}
	for _, r := range runs {
		if r.ParentSpanID != eval.SpanID {
			t.Errorf("run span %v is not a child of the eval span", r.Attributes)
		}
	}
	for _, s := range spans {
		if s.Name == "mhl.agent Echo" || s.Name == "mhl.agent Judge" {
			if _, ok := runs[s.ParentSpanID]; !ok {
				t.Errorf("%s is not a child of a run span", s.Name)
			}
			agents[s.Name]++
		}
	}
	if agents["mhl.agent Echo"] != 4 || agents["mhl.agent Judge"] != 4 {
		t.Errorf("agent spans = %v, want 4 of each", agents)
	}
}

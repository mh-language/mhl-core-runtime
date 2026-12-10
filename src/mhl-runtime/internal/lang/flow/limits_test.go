package flow

import "testing"

// A workflow's `limits` clause is projected, and a timeout written as a
// reference keeps its text in Timeout with a TimeoutSpan over the whole
// clause, so an editor that rewrites the clause replaces all of it. A
// literal clause projects exactly as before.
func TestLimitsProjection(t *testing.T) {
	src := `limits Polling {
    timeouts: { default: 30s, deploy: 5m }
}

loop workflow Poll max 2 limits Polling {
    step Literal timeout 5m { log("a") }
    step Ref timeout Polling.timeouts.deploy { log("b") }
    parallel G timeout Polling.timeouts.deploy {
        step Branch { log("c") }
    }
}
`
	g := build(t, src)
	var w *Workflow
	for i := range g.Workflows {
		if g.Workflows[i].Name == "Poll" {
			w = &g.Workflows[i]
		}
	}
	if w == nil {
		t.Fatal("workflow Poll not projected")
	}
	if w.Limits != "Polling" || w.Max != "2" {
		t.Fatalf("limits %q, max %q", w.Limits, w.Max)
	}
	want := map[string][2]string{
		"Literal": {"5m", "timeout 5m"},
		"Ref":     {"Polling.timeouts.deploy", "timeout Polling.timeouts.deploy"},
		"G":       {"Polling.timeouts.deploy", "timeout Polling.timeouts.deploy"},
	}
	for _, n := range w.Nodes {
		exp, ok := want[n.ID]
		if !ok {
			if n.TimeoutSpan != nil || n.Timeout != "" {
				t.Errorf("%s: timeout %q, span %v; want none", n.ID, n.Timeout, n.TimeoutSpan)
			}
			continue
		}
		if n.Timeout != exp[0] || n.TimeoutSpan == nil || slice(src, *n.TimeoutSpan) != exp[1] {
			t.Errorf("%s: timeout %q, span %v; want %q over %q", n.ID, n.Timeout, n.TimeoutSpan, exp[0], exp[1])
		}
	}
}

package mcpserver_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/mcpserver"
)

const progressWorkflow = `
workflow Triage {
    input kind: string
    var seen = ""
    entry step Classify {
        seen = kind
        if (kind == "big") { goto Escalate }
    }
    step Reply { seen = "replied" }
    step Escalate { seen = "escalated" complete() }
}
`

func serveProgress(t *testing.T, call string) []map[string]any {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "wf.mh"), []byte(progressWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}
	in := strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		call,
	}, "\n") + "\n")
	var out bytes.Buffer
	if err := mcpserver.Serve(context.Background(), dir, in, &out, io.Discard); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	return decodeLines(t, out.String())[1:]
}

// A tools/call that carries _meta.progressToken is told each step as it
// starts and ends, before its response.
func TestToolCallReportsStepsAsProgress(t *testing.T) {
	msgs := serveProgress(t, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"Triage","arguments":{"kind":"big"},"_meta":{"progressToken":"tok-1"}}}`)
	if len(msgs) != 5 {
		t.Fatalf("got %d messages, want 4 notifications and the response: %v", len(msgs), msgs)
	}
	type want struct{ kind, step, status, target string }
	wants := []want{
		{"step_start", "Classify", "", ""},
		{"step_end", "Classify", "goto", "Escalate"},
		{"step_start", "Escalate", "", ""},
		{"step_end", "Escalate", "complete", ""},
	}
	for i, w := range wants {
		m := msgs[i]
		if m["method"] != "notifications/progress" || m["id"] != nil {
			t.Fatalf("message %d is not a progress notification: %v", i, m)
		}
		p := m["params"].(map[string]any)
		if p["progressToken"] != "tok-1" {
			t.Errorf("message %d: progressToken = %v", i, p["progressToken"])
		}
		if p["progress"] != float64(i+1) || p["total"] != float64(6) {
			t.Errorf("message %d: progress %v of %v, want %d of 6", i, p["progress"], p["total"], i+1)
		}
		if msg, _ := p["message"].(string); !strings.Contains(msg, w.step) {
			t.Errorf("message %d: message %q does not name %s", i, msg, w.step)
		}
		ev := p["_meta"].(map[string]any)["mhl.run"].(map[string]any)
		if ev["type"] != w.kind || ev["step"] != w.step {
			t.Errorf("message %d: event %v, want %s %s", i, ev, w.kind, w.step)
		}
		if w.kind == "step_end" && (ev["status"] != w.status || (w.target != "" && ev["target"] != w.target)) {
			t.Errorf("message %d: event %v, want status %s target %q", i, ev, w.status, w.target)
		}
		if _, has := ev["error"]; has {
			t.Errorf("message %d carries an error text: %v", i, ev)
		}
	}
	last := msgs[4]
	if last["id"] != float64(7) || last["result"] == nil {
		t.Errorf("the response is not last: %v", last)
	}
}

// Without a token nothing but the response is written, and a token of a kind
// the protocol does not allow is ignored. An integer token is echoed as one.
func TestToolCallProgressNeedsAToken(t *testing.T) {
	for _, meta := range []string{``, `,"_meta":{}`, `,"_meta":{"progressToken":{"a":1}}`, `,"_meta":{"progressToken":true}`} {
		msgs := serveProgress(t, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"Triage","arguments":{"kind":"small"}`+meta+`}}`)
		if len(msgs) != 1 || msgs[0]["result"] == nil {
			t.Errorf("meta %q: got %v, want the response alone", meta, msgs)
		}
	}
	msgs := serveProgress(t, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"Triage","arguments":{"kind":"small"},"_meta":{"progressToken":42}}}`)
	if len(msgs) != 7 {
		t.Fatalf("got %d messages, want 6 notifications and the response", len(msgs))
	}
	if tok := msgs[0]["params"].(map[string]any)["progressToken"]; tok != float64(42) {
		t.Errorf("progressToken = %v, want 42", tok)
	}
}

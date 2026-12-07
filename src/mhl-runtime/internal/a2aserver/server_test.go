package a2aserver_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/a2aserver"
)

func newTestServer(t *testing.T, files map[string]string) *httptest.Server {
	t.Helper()
	return newTestServerLog(t, files, io.Discard)
}

// newTestServerLog is newTestServer with the server's output going to logw.
func newTestServerLog(t *testing.T, files map[string]string, logw io.Writer) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h, err := a2aserver.Handler(dir, "http://test/", logw)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func rpc(t *testing.T, url, method string, params any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": method, "params": params,
	})
	resp, err := http.Post(url, "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("POST %s: %v", method, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode %s response: %v", method, err)
	}
	return out
}

const greet = `
pipeline Greet {
    input name: string
    var message = ""
    step Build { message = "hi " + name }
}
`

func TestAgentCard(t *testing.T) {
	ts := newTestServer(t, map[string]string{"g.mh": greet})

	for _, path := range []string{"/.well-known/agent-card.json", "/.well-known/agent.json"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		var card map[string]any
		json.NewDecoder(resp.Body).Decode(&card)
		resp.Body.Close()

		if card["protocolVersion"] != "0.2" {
			t.Errorf("%s: protocolVersion = %v, want \"0.2\" (Major.Minor)", path, card["protocolVersion"])
		}
		if resp.Header.Get("A2A-Version") != "0.2" {
			t.Errorf("%s: A2A-Version header = %q", path, resp.Header.Get("A2A-Version"))
		}
		for _, req := range []string{"name", "description", "url", "version", "capabilities", "defaultInputModes", "defaultOutputModes", "skills"} {
			if _, ok := card[req]; !ok {
				t.Errorf("%s: Agent Card missing required field %q", path, req)
			}
		}
		skills := card["skills"].([]any)
		if len(skills) != 1 || skills[0].(map[string]any)["id"] != "Greet" {
			t.Fatalf("%s: skills = %v, want one skill id=Greet", path, skills)
		}
	}
}

func TestMessageSendTaskLifecycle(t *testing.T) {
	ts := newTestServer(t, map[string]string{"g.mh": greet})

	send := rpc(t, ts.URL+"/", "message/send", map[string]any{
		"message": map[string]any{
			"role":  "user",
			"parts": []map[string]any{{"kind": "text", "text": "go"}},
			"metadata": map[string]any{
				"skill": "Greet",
				"input": map[string]any{"name": "ana"},
			},
		},
	})
	task := send["result"].(map[string]any)
	id := task["id"].(string)
	if id == "" || task["kind"] != "task" {
		t.Fatalf("message/send returned %v", task)
	}

	// Poll tasks/get until terminal.
	var got map[string]any
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got = rpc(t, ts.URL+"/", "tasks/get", map[string]any{"id": id})["result"].(map[string]any)
		state := got["status"].(map[string]any)["state"].(string)
		if state == "completed" || state == "failed" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	status := got["status"].(map[string]any)
	if status["state"] != "completed" {
		t.Fatalf("final state = %v (%v)", status["state"], status)
	}
	arts := got["artifacts"].([]any)
	text := arts[0].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "hi ana") {
		t.Errorf("artifact text = %q, want it to contain %q", text, "hi ana")
	}
}

func TestMessageSendUnknownSkill(t *testing.T) {
	ts := newTestServer(t, map[string]string{
		"a.mh": greet,
		"b.mh": "pipeline Other {\n    step S { var x = 1 }\n}\n",
	})

	// No skill + multiple workflows → error.
	r := rpc(t, ts.URL+"/", "message/send", map[string]any{"message": map[string]any{}})
	if r["error"] == nil {
		t.Fatalf("expected an error when no skill is named and there are 2 skills: %v", r)
	}

	// Named skill that doesn't exist → error.
	r = rpc(t, ts.URL+"/", "message/send", map[string]any{
		"message": map[string]any{"metadata": map[string]any{"skill": "Nope"}},
	})
	if r["error"] == nil {
		t.Fatalf("expected an unknown-skill error: %v", r)
	}
}

// message/send enforces the skill's advertised inputSchema before a task is
// created: a missing required input, or an undeclared one, is a -32602 error.
func TestMessageSendEnforcesInputSchema(t *testing.T) {
	ts := newTestServer(t, map[string]string{"g.mh": greet})

	// Missing the required `name` input.
	r := rpc(t, ts.URL+"/", "message/send", map[string]any{
		"message": map[string]any{"metadata": map[string]any{"skill": "Greet"}},
	})
	e, ok := r["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected a -32602 error for the missing input, got %v", r)
	}
	if e["code"].(float64) != -32602 {
		t.Errorf("code = %v, want -32602", e["code"])
	}

	// Undeclared input.
	r = rpc(t, ts.URL+"/", "message/send", map[string]any{
		"message": map[string]any{"metadata": map[string]any{
			"skill": "Greet", "input": map[string]any{"name": "ana", "extra": 1},
		}},
	})
	if r["error"] == nil {
		t.Fatalf("expected a -32602 error for the undeclared input, got %v", r)
	}
}

// configuration.blocking:true holds the response until the task is terminal.
func TestMessageSendBlocking(t *testing.T) {
	ts := newTestServer(t, map[string]string{"g.mh": greet})

	r := rpc(t, ts.URL+"/", "message/send", map[string]any{
		"message":       map[string]any{"metadata": map[string]any{"skill": "Greet", "input": map[string]any{"name": "bo"}}},
		"configuration": map[string]any{"blocking": true},
	})
	task := r["result"].(map[string]any)
	if s := task["status"].(map[string]any)["state"]; s != "completed" {
		t.Fatalf("blocking message/send returned state %v, want \"completed\"", s)
	}
	text := task["artifacts"].([]any)[0].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "hi bo") {
		t.Errorf("artifact text = %q", text)
	}
}

// A completed task's result artifact carries the run's output twice: as JSON
// text (parts[0], unchanged) and as a data part, both redacted the same way.
func TestCompletedTaskCarriesResultAsData(t *testing.T) {
	t.Setenv("MHL_A2A_DATA_TOKEN", "s3cret-data-token-7f3a")
	ts := newTestServer(t, map[string]string{"r.mh": `
workflow Register {
    input notification_id: string
    input issue_number: number
    var answer = {status: ""}
    step Answer {
        answer = {status: "registered", issue: issue_number, token: env("MHL_A2A_DATA_TOKEN", sensitive: true)}
    }
    output: answer
}
`})
	r := rpc(t, ts.URL+"/", "message/send", map[string]any{
		"message":       map[string]any{"metadata": map[string]any{"skill": "Register", "input": map[string]any{"notification_id": "n-1", "issue_number": 42}}},
		"configuration": map[string]any{"blocking": true},
	})
	task := r["result"].(map[string]any)
	if s := task["status"].(map[string]any)["state"]; s != "completed" {
		t.Fatalf("state = %v (%v)", s, task)
	}
	parts := task["artifacts"].([]any)[0].(map[string]any)["parts"].([]any)
	if len(parts) != 2 {
		t.Fatalf("parts = %v, want a text part and a data part", parts)
	}
	textPart, dataPart := parts[0].(map[string]any), parts[1].(map[string]any)
	if textPart["kind"] != "text" || dataPart["kind"] != "data" {
		t.Fatalf("part kinds = %v, %v; want text, then data", textPart["kind"], dataPart["kind"])
	}
	want := map[string]any{"status": "registered", "issue": 42.0, "token": "[REDACTED]"}
	data, _ := dataPart["data"].(map[string]any)
	if len(data) != len(want) || data["status"] != want["status"] || data["issue"] != want["issue"] || data["token"] != want["token"] {
		t.Fatalf("data = %v, want %v", dataPart["data"], want)
	}
	var fromText map[string]any
	if err := json.Unmarshal([]byte(textPart["text"].(string)), &fromText); err != nil {
		t.Fatalf("text part is not JSON: %v", err)
	}
	if fromText["token"] != "[REDACTED]" || fromText["issue"] != 42.0 {
		t.Fatalf("text part = %v", fromText)
	}
}

// lockedBuffer is a bytes.Buffer safe to read while the server writes to it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

const echo = `
type EchoInput = { label: string }
type EchoOutput = { label: string }

workflow Echo(req: EchoInput): EchoOutput {
    output: {
        label: req.label
    }

    step Answer {
        log("via-log ${req.label}")
        log.info("via-log-info ${req.label}")
        log("token ${env("MHL_A2A_PROBE_TOKEN", sensitive: true)}")
    }
}
`

// A served skill's log() and log.* lines reach the server's log writer, each
// prefixed with the skill and the task id, and redacted as under `mhl run`.
func TestTaskOutputReachesServerLog(t *testing.T) {
	t.Setenv("MHL_A2A_PROBE_TOKEN", "probe-s3cret-91c4")
	logw := &lockedBuffer{}
	ts := newTestServerLog(t, map[string]string{"echo.mh": echo}, logw)

	r := rpc(t, ts.URL+"/", "message/send", map[string]any{
		"message":       map[string]any{"metadata": map[string]any{"skill": "Echo", "input": map[string]any{"label": "one"}}},
		"configuration": map[string]any{"blocking": true},
	})
	task := r["result"].(map[string]any)
	if s := task["status"].(map[string]any)["state"]; s != "completed" {
		t.Fatalf("state = %v (%v)", s, task)
	}
	prefix := "[Echo task=" + task["id"].(string) + "] "

	got := logw.String()
	for _, want := range []string{
		prefix + "via-log one\n",
		prefix + "[INFO] via-log-info one\n",
		prefix + "token [REDACTED]\n",
		prefix + "step: Answer\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("server log lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "probe-s3cret-91c4") {
		t.Errorf("server log leaks the sensitive value:\n%s", got)
	}
	for _, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
		if !strings.HasPrefix(line, prefix) {
			t.Errorf("line without the task prefix: %q", line)
		}
	}
}

// The lines of two tasks running at once each name their own task.
func TestConcurrentTaskOutputNamesEachTask(t *testing.T) {
	t.Setenv("MHL_A2A_PROBE_TOKEN", "unused")
	logw := &lockedBuffer{}
	ts := newTestServerLog(t, map[string]string{"echo.mh": echo}, logw)

	ids := map[string]string{} // label → task id
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, label := range []string{"one", "two"} {
		wg.Go(func() {
			r := rpc(t, ts.URL+"/", "message/send", map[string]any{
				"message":       map[string]any{"metadata": map[string]any{"skill": "Echo", "input": map[string]any{"label": label}}},
				"configuration": map[string]any{"blocking": true},
			})
			task := r["result"].(map[string]any)
			if s := task["status"].(map[string]any)["state"]; s != "completed" {
				t.Errorf("%s: state = %v", label, s)
			}
			mu.Lock()
			ids[label] = task["id"].(string)
			mu.Unlock()
		})
	}
	wg.Wait()
	if ids["one"] == ids["two"] {
		t.Fatalf("both tasks have id %q", ids["one"])
	}

	got := logw.String()
	for label, id := range ids {
		for _, want := range []string{
			"[Echo task=" + id + "] via-log " + label + "\n",
			"[Echo task=" + id + "] [INFO] via-log-info " + label + "\n",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("server log lacks %q:\n%s", want, got)
			}
		}
	}
}

// tasks/cancel on an already-terminal task is -32002 (TaskNotCancelableError).
func TestTasksCancelTerminal(t *testing.T) {
	ts := newTestServer(t, map[string]string{"g.mh": greet})

	send := rpc(t, ts.URL+"/", "message/send", map[string]any{
		"message":       map[string]any{"metadata": map[string]any{"skill": "Greet", "input": map[string]any{"name": "x"}}},
		"configuration": map[string]any{"blocking": true},
	})
	id := send["result"].(map[string]any)["id"].(string)

	c := rpc(t, ts.URL+"/", "tasks/cancel", map[string]any{"id": id})
	e, ok := c["error"].(map[string]any)
	if !ok {
		t.Fatalf("cancel of a completed task should error, got %v", c)
	}
	if e["code"].(float64) != -32002 {
		t.Errorf("cancel-terminal code = %v, want -32002", e["code"])
	}
}

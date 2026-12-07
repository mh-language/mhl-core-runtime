package main

// send's skill:/input:/metadata:/wait: options, on_error: "result" on every
// operation, and the data field of a normalized result (mhl.a2a 1.1.0).

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// call runs operation(args...) with named against a declaration of url.
func call(t *testing.T, ctx context.Context, url, op string, named map[string]any, args ...any) (any, error) {
	t.Helper()
	p := declared(t, "Raven", map[string]any{"url": url, "poll_interval": "5ms", "poll_timeout": "50ms"}, op, args...)
	p.NamedArgs = named
	return operation(ctx, newClient(nil), p)
}

// recorder is a fake A2A agent: it answers each method with reply[method]
// and keeps every request's params.
type recorder struct {
	mu     sync.Mutex
	reply  map[string]string
	params map[string][]map[string]any
}

func newRecorder(t *testing.T, reply map[string]string) (*recorder, *httptest.Server) {
	rec := &recorder{reply: reply, params: map[string][]map[string]any{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := decodeRPC(t, r)
		var params map[string]any
		_ = json.Unmarshal(req.Params, &params)
		rec.mu.Lock()
		rec.params[req.Method] = append(rec.params[req.Method], params)
		body, ok := rec.reply[req.Method]
		rec.mu.Unlock()
		if !ok {
			t.Errorf("unexpected method %q", req.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return rec, srv
}

func (r *recorder) calls(method string) []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.params[method]
}

const completedWithData = `{"jsonrpc":"2.0","id":1,"result":{"kind":"task","id":"t1","status":{"state":"completed"},
	"artifacts":[{"artifactId":"result","parts":[{"kind":"text","text":"{\"issue\": 42}"},{"kind":"data","data":{"status":"registered","issue":42}}]}]}}`

func TestSendCarriesSkillInputAndMetadata(t *testing.T) {
	rec, srv := newRecorder(t, map[string]string{"message/send": completedWithData})
	got, err := call(t, context.Background(), srv.URL, "send", map[string]any{
		"skill":    "Register",
		"input":    map[string]any{"notification_id": "n-1", "issue_number": 42.0},
		"metadata": map[string]any{"trace": "abc"},
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	sent := rec.calls("message/send")[0]
	msg := sent["message"].(map[string]any)
	wantMeta := map[string]any{"skill": "Register", "input": map[string]any{"notification_id": "n-1", "issue_number": 42.0}, "trace": "abc"}
	if !reflect.DeepEqual(msg["metadata"], wantMeta) {
		t.Fatalf("metadata = %v, want %v", msg["metadata"], wantMeta)
	}
	// With no message, the skill's name is the text part.
	if text := msg["parts"].([]any)[0].(map[string]any)["text"]; text != "Register" {
		t.Fatalf("text part = %v, want the skill name", text)
	}
	if blocking := sent["configuration"].(map[string]any)["blocking"]; blocking != true {
		t.Fatalf("blocking = %v, want true by default", blocking)
	}
	obj := got.(map[string]any)
	if !reflect.DeepEqual(obj["data"], map[string]any{"status": "registered", "issue": 42.0}) {
		t.Fatalf("data = %v, want the typed result", obj["data"])
	}
	if obj["text"] != `{"issue": 42}` {
		t.Fatalf("text = %q: the text part is unchanged", obj["text"])
	}
}

func TestSendWithoutMetadataSendsNone(t *testing.T) {
	rec, srv := newRecorder(t, map[string]string{"message/send": completedWithData})
	if _, err := call(t, context.Background(), srv.URL, "send", nil, "hello"); err != nil {
		t.Fatalf("send: %v", err)
	}
	msg := rec.calls("message/send")[0]["message"].(map[string]any)
	if _, ok := msg["metadata"]; ok {
		t.Fatalf("a plain send carries metadata: %v", msg["metadata"])
	}
	if text := msg["parts"].([]any)[0].(map[string]any)["text"]; text != "hello" {
		t.Fatalf("text = %v", text)
	}
}

func TestSendWaitFalseReturnsTheSubmittedTask(t *testing.T) {
	rec, srv := newRecorder(t, map[string]string{
		"message/send": `{"jsonrpc":"2.0","id":1,"result":{"kind":"task","id":"t9","contextId":"t9","status":{"state":"submitted"}}}`,
	})
	start := time.Now()
	got, err := call(t, context.Background(), srv.URL, "send", map[string]any{"skill": "Wait", "wait": false})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("send took %s", elapsed)
	}
	if obj := got.(map[string]any); obj["state"] != "submitted" || obj["task_id"] != "t9" || obj["data"] != nil {
		t.Fatalf("task = %v", obj)
	}
	if blocking := rec.calls("message/send")[0]["configuration"].(map[string]any)["blocking"]; blocking != false {
		t.Fatalf("blocking = %v, want false", blocking)
	}
	if n := len(rec.calls("tasks/get")); n != 0 {
		t.Fatalf("wait: false polled tasks/get %d time(s)", n)
	}
}

func TestOnErrorResult(t *testing.T) {
	_, rpcSrv := newRecorder(t, map[string]string{"tasks/get": `{"jsonrpc":"2.0","id":1,"error":{"code":-32001,"message":"task \"x\" not found"}}`})
	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusUnauthorized)
	}))
	defer unauthorized.Close()
	down := httptest.NewServer(http.NotFoundHandler())
	downURL := down.URL
	down.Close()
	_, working := newRecorder(t, map[string]string{
		"message/send": `{"jsonrpc":"2.0","id":1,"result":{"kind":"task","id":"t2","status":{"state":"working"}}}`,
		"tasks/get":    `{"jsonrpc":"2.0","id":1,"result":{"kind":"task","id":"t2","status":{"state":"working"}}}`,
	})
	_, input := newRecorder(t, map[string]string{
		"message/send": `{"jsonrpc":"2.0","id":1,"result":{"kind":"task","id":"t3","status":{"state":"input-required"}}}`,
	})
	notJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<html>") }))
	defer notJSON.Close()

	cases := []struct {
		name, url, op string
		args          []any
		want          map[string]any
	}{
		{"rpc", rpcSrv.URL, "get_task", []any{"x"}, map[string]any{"method": "tasks/get", "reason": "rpc", "code": -32001, "http_status": 200, "task_id": nil, "state": nil}},
		{"http", unauthorized.URL, "cancel", []any{"x"}, map[string]any{"method": "tasks/cancel", "reason": "http", "code": 401, "http_status": 401}},
		{"transport", downURL, "send", []any{"hi"}, map[string]any{"method": "message/send", "reason": "transport", "code": 0, "http_status": 0}},
		{"agent card transport", downURL, "agent_card", nil, map[string]any{"method": "agent_card", "reason": "transport", "code": 0}},
		{"poll timeout", working.URL, "send", []any{"hi"}, map[string]any{"method": "tasks/get", "reason": "poll_timeout", "code": 0, "task_id": "t2", "state": "working"}},
		{"interrupted", input.URL, "send", []any{"hi"}, map[string]any{"method": "message/send", "reason": "interrupted", "task_id": "t3", "state": "input-required"}},
		{"invalid response", notJSON.URL, "get_task", []any{"x"}, map[string]any{"reason": "invalid_response", "code": 0, "http_status": 200}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// By default the same failure raises, with the text the value carries.
			_, raised := call(t, context.Background(), c.url, c.op, nil, c.args...)
			if raised == nil {
				t.Fatal("without on_error the failure must raise")
			}
			got, err := call(t, context.Background(), c.url, c.op, map[string]any{"on_error": "result"}, c.args...)
			if err != nil {
				t.Fatalf("on_error: \"result\" raised: %v", err)
			}
			obj := got.(map[string]any)
			for _, k := range []string{"kind", "method", "reason", "code", "http_status", "message", "task_id", "state"} {
				if _, ok := obj[k]; !ok {
					t.Errorf("error value is missing %q: %v", k, obj)
				}
			}
			if obj["kind"] != "error" || obj["message"] != raised.Error() {
				t.Errorf("kind/message = %v / %q, want error / %q", obj["kind"], obj["message"], raised.Error())
			}
			for k, want := range c.want {
				if obj[k] != want {
					t.Errorf("%s = %#v, want %#v", k, obj[k], want)
				}
			}
		})
	}
}

// Only a failure the agent or the network caused becomes a value: an argument
// or declaration mistake, and a call the host cancelled, still raise.
func TestOnErrorResultStillRaises(t *testing.T) {
	result := map[string]any{"on_error": "result"}
	if _, err := call(t, context.Background(), "", "get_task", result, "x"); err == nil || !strings.Contains(err.Error(), "no url configured") {
		t.Errorf("no url: err = %v", err)
	}
	if _, err := call(t, context.Background(), "http://127.0.0.1:1", "get_task", result); err == nil || !strings.Contains(err.Error(), "requires a string task id") {
		t.Errorf("missing id: err = %v", err)
	}

	_, srv := newRecorder(t, map[string]string{
		"message/send": `{"jsonrpc":"2.0","id":1,"result":{"kind":"task","id":"t1","status":{"state":"working"}}}`,
		"tasks/get":    `{"jsonrpc":"2.0","id":1,"result":{"kind":"task","id":"t1","status":{"state":"working"}}}`,
	})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	p := declared(t, "Raven", map[string]any{"url": srv.URL, "poll_interval": "5ms", "poll_timeout": "1h"}, "send", "hi")
	p.NamedArgs = result
	if _, err := operation(ctx, newClient(nil), p); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled call: err = %v, want context.Canceled raised", err)
	}
}

func TestOptionArgumentErrors(t *testing.T) {
	url := "http://127.0.0.1:1"
	cases := []struct {
		op    string
		named map[string]any
		args  []any
		want  string
	}{
		{"send", map[string]any{"wiat": false}, []any{"hi"}, `unknown argument "wiat"; it takes message, context, skill, input, metadata, wait, timeout, on_error`},
		{"send", nil, []any{"hi", "ctx", "Register"}, "takes at most 2 positional argument(s) (message, context); pass skill, input, metadata, wait, timeout, on_error by name"},
		{"get_task", map[string]any{"wait": false}, []any{"t"}, `unknown argument "wait"`},
		{"agent_card", map[string]any{"history_length": 1.0}, nil, `unknown argument "history_length"`},
		{"send", map[string]any{"on_error": "ignore"}, []any{"hi"}, `on_error must be "error" or "result", got "ignore"`},
		{"cancel", map[string]any{"on_error": true}, []any{"t"}, `on_error must be "error" or "result", got bool`},
		{"send", map[string]any{"wait": "no"}, []any{"hi"}, "wait must be a bool, got string"},
		{"send", map[string]any{"skill": 3.0}, nil, "skill must be a non-empty string"},
		{"send", map[string]any{"skill": "S", "input": "x"}, nil, "input must be an object, got string"},
		{"send", map[string]any{"metadata": []any{}}, []any{"hi"}, "metadata must be an object, got array"},
		{"send", map[string]any{"skill": "S", "metadata": map[string]any{"skill": "T"}}, nil, "skill is given twice"},
		{"send", map[string]any{"input": map[string]any{}, "metadata": map[string]any{"input": nil}}, []any{"hi"}, "input is given twice"},
		{"send", map[string]any{"input": map[string]any{"a": 1.0}}, nil, "requires a non-empty string message"},
	}
	for _, c := range cases {
		_, err := call(t, context.Background(), url, c.op, c.named, c.args...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s(%v, %v): err = %v, want %q", c.op, c.args, c.named, err, c.want)
		}
	}
	// on_error: "error" and null are the default.
	for _, v := range []any{"error", nil} {
		if _, err := call(t, context.Background(), "", "get_task", map[string]any{"on_error": v}, "t"); err == nil || !strings.Contains(err.Error(), "no url configured") {
			t.Errorf("on_error %v: err = %v", v, err)
		}
	}
}

func TestNormalizeData(t *testing.T) {
	cases := []struct {
		name, raw string
		want      any
	}{
		{"message", `{"kind":"message","parts":[{"kind":"text","text":"x"},{"kind":"data","data":{"a":1}},{"kind":"data","data":{"b":2}}]}`, map[string]any{"a": 1.0}},
		{"task artifact", `{"kind":"task","id":"t","status":{"state":"completed"},"artifacts":[{"parts":[{"kind":"text","text":"x"}]},{"parts":[{"kind":"data","data":[1,2]}]}]}`, []any{1.0, 2.0}},
		{"task status message", `{"kind":"task","id":"t","status":{"state":"failed","message":{"parts":[{"kind":"data","data":{"why":"no"}}]}}}`, map[string]any{"why": "no"}},
		{"none", `{"kind":"task","id":"t","status":{"state":"completed"},"artifacts":[{"parts":[{"kind":"text","text":"x"}]}]}`, nil},
	}
	for _, c := range cases {
		got, err := normalizeResult(json.RawMessage(c.raw))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		obj := got.(map[string]any)
		if _, ok := obj["data"]; !ok {
			t.Errorf("%s: data key missing", c.name)
		}
		if !reflect.DeepEqual(obj["data"], c.want) {
			t.Errorf("%s: data = %#v, want %#v", c.name, obj["data"], c.want)
		}
	}
}

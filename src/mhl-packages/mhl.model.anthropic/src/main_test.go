package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAPI is a Messages API: each request is recorded and answered by reply,
// which gets the request's number (from 1) and body.
type fakeAPI struct {
	mu       sync.Mutex
	requests []apiRequest
	reply    func(n int, body map[string]any) (status int, resp any)
	srv      *httptest.Server
}

type apiRequest struct {
	path   string
	header http.Header
	body   map[string]any
}

func newFakeAPI(t *testing.T, reply func(n int, body map[string]any) (int, any)) *fakeAPI {
	f := &fakeAPI{reply: reply}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.requests = append(f.requests, apiRequest{path: r.URL.String(), header: r.Header.Clone(), body: body})
		n := len(f.requests)
		f.mu.Unlock()
		status, resp := f.reply(n, body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) request(t *testing.T, n int) apiRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if n > len(f.requests) {
		t.Fatalf("the API got %d request(s), want at least %d", len(f.requests), n)
	}
	return f.requests[n-1]
}

// message is a Messages API reply.
func message(stop string, content ...map[string]any) map[string]any {
	return map[string]any{
		"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
		"content": content, "stop_reason": stop, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 10, "output_tokens": 5, "cache_read_input_tokens": 2, "cache_creation_input_tokens": 1},
	}
}

func text(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func toolUse(id, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}
}

// session drives serve as the runtime does, and plays the host's side of
// tool.call with tool.
type session struct {
	t     *testing.T
	inMu  sync.Mutex
	in    *io.PipeWriter
	done  chan struct{}
	tool  func(name string, args map[string]any) (any, *wireErr)
	mu    sync.Mutex
	calls []map[string]any // the tool.call params the extension sent
	resp  chan inMsg
}

func newSession(t *testing.T, tool func(string, map[string]any) (any, *wireErr)) *session {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &session{t: t, in: inW, done: make(chan struct{}), tool: tool, resp: make(chan inMsg, 16)}
	go func() {
		serve(inR, outW, newAPI)
		outW.Close()
		close(s.done)
	}()
	go func() {
		dec := json.NewDecoder(outR)
		for {
			var m inMsg
			if dec.Decode(&m) != nil {
				return
			}
			if m.Method == "tool.call" {
				var p map[string]any
				_ = json.Unmarshal(m.Params, &p)
				s.mu.Lock()
				s.calls = append(s.calls, p)
				s.mu.Unlock()
				args, _ := p["arguments"].(map[string]any)
				v, err := s.tool(p["name"].(string), args)
				if err != nil {
					s.send(map[string]any{"id": json.RawMessage(m.ID), "error": err})
				} else {
					s.send(map[string]any{"id": json.RawMessage(m.ID), "result": v})
				}
				continue
			}
			s.resp <- m
		}
	}()
	s.send(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{"api_version": "1", "host": "mhl"}})
	if init := s.next(); init.Error != nil {
		t.Fatalf("initialize: %v", init.Error)
	}
	t.Cleanup(s.close)
	return s
}

func (s *session) send(m map[string]any) {
	b, _ := json.Marshal(m)
	s.inMu.Lock()
	defer s.inMu.Unlock()
	_, _ = s.in.Write(append(b, '\n'))
}

func (s *session) next() inMsg {
	s.t.Helper()
	select {
	case m := <-s.resp:
		return m
	case <-time.After(10 * time.Second):
		s.t.Fatal("no reply from the extension")
		return inMsg{}
	}
}

func (s *session) close() {
	s.send(map[string]any{"method": "shutdown"})
	s.in.Close()
	<-s.done
}

// generateCall sends a generate call on a declaration with props, and
// returns its reply.
func (s *session) generate(id int, props map[string]any, named map[string]any) inMsg {
	s.t.Helper()
	var list []map[string]any
	for k, v := range props {
		list = append(list, map[string]any{"name": k, "value": v})
	}
	s.send(map[string]any{"id": id, "method": "call", "params": map[string]any{
		"declaration": map[string]any{"kind": "model", "name": "Claude", "props": list},
		"operation":   "generate",
		"named_args":  named,
	}})
	return s.next()
}

func noTools(string, map[string]any) (any, *wireErr) { return nil, &wireErr{Message: "no tools here"} }

func result(t *testing.T, m inMsg) map[string]any {
	t.Helper()
	if m.Error != nil {
		t.Fatalf("generate failed: %s", m.Error.Message)
	}
	var r map[string]any
	if err := json.Unmarshal(m.Result, &r); err != nil {
		t.Fatalf("result %s: %v", m.Result, err)
	}
	return r
}

func TestGenerateRunsTheToolLoop(t *testing.T) {
	api := newFakeAPI(t, func(n int, body map[string]any) (int, any) {
		if n == 1 {
			return 200, message("tool_use", text("Looking."),
				toolUse("tu_1", "Repo-read", map[string]any{"path": "a.txt"}),
				toolUse("tu_2", "Math-add", map[string]any{"a": 1, "b": 2}))
		}
		return 200, message("end_turn", text("all "), text("done"))
	})
	s := newSession(t, func(name string, args map[string]any) (any, *wireErr) {
		if name == "Math-add" {
			return nil, &wireErr{Code: "tool_error", Message: "Math.add: boom"}
		}
		return "contents of " + args["path"].(string), nil
	})
	tools := []map[string]any{
		{"name": "Repo-read", "description": "Reads a file.", "input_schema": map[string]any{
			"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}},
			"required": []string{"path"}, "additionalProperties": false}},
		{"name": "Math-add", "input_schema": map[string]any{"type": "object", "properties": map[string]any{}}},
	}
	r := result(t, s.generate(2, map[string]any{"api_key": "sk-test", "base_url": api.srv.URL},
		map[string]any{"prompt": "read a.txt", "tools": tools}))

	if r["text"] != "all done" || r["turns"] != float64(2) {
		t.Errorf("result = %v, want text \"all done\" after 2 turns", r)
	}
	usage, _ := r["usage"].(map[string]any)
	if usage["input_tokens"] != float64(26) || usage["output_tokens"] != float64(10) || usage["cache_read_input_tokens"] != float64(4) {
		t.Errorf("usage = %v, want the sum of both turns (input counting cached tokens)", usage)
	}
	s.mu.Lock()
	calls := s.calls
	s.mu.Unlock()
	if len(calls) != 2 || calls[0]["name"] != "Repo-read" || calls[0]["call"] != float64(2) || calls[1]["name"] != "Math-add" {
		t.Errorf("tool.call requests = %v, want Repo-read then Math-add, both for call 2", calls)
	}

	first := api.request(t, 1)
	if !strings.HasPrefix(first.path, "/v1/messages") {
		t.Errorf("path = %s", first.path)
	}
	if first.header.Get("Authorization") != "Bearer sk-test" || first.header.Get("Anthropic-Version") == "" {
		t.Errorf("headers = %v", first.header)
	}
	if !strings.Contains(first.header.Get("Anthropic-Beta"), "server-side-fallback-2026-07-01") || first.body["fallbacks"] != "default" {
		t.Errorf("refusal fallbacks are not on for the default model: beta %q, fallbacks %v", first.header.Get("Anthropic-Beta"), first.body["fallbacks"])
	}
	if first.body["model"] != defaultModel || first.body["max_tokens"] != float64(defaultMaxTokens) {
		t.Errorf("model/max_tokens = %v/%v", first.body["model"], first.body["max_tokens"])
	}
	if _, ok := first.body["cache_control"]; !ok {
		t.Error("no top-level cache_control")
	}
	if _, ok := first.body["system"]; ok {
		t.Errorf("system sent without a system prompt or schema: %v", first.body["system"])
	}
	sent, _ := json.Marshal(first.body["tools"])
	for _, want := range []string{`"name":"Repo-read"`, `"description":"Reads a file."`, `"required":["path"]`, `"additionalProperties":false`, `"type":"object"`} {
		if !strings.Contains(string(sent), want) {
			t.Errorf("tools sent lack %s: %s", want, sent)
		}
	}

	second := api.request(t, 2)
	msgs, _ := second.body["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("second request has %d messages, want user, assistant, user(tool results)", len(msgs))
	}
	last, _ := json.Marshal(msgs[2])
	for _, want := range []string{
		`"tool_use_id":"tu_1"`, `contents of a.txt`,
		`"tool_use_id":"tu_2"`, `Math.add: boom`, `"is_error":true`,
	} {
		if !strings.Contains(string(last), want) {
			t.Errorf("tool results lack %s: %s", want, last)
		}
	}
	if strings.Count(string(last), `"type":"tool_result"`) != 2 {
		t.Errorf("both results must go back in one user message: %s", last)
	}
}

func TestGenerateSchemaSystemAndEffort(t *testing.T) {
	api := newFakeAPI(t, func(int, map[string]any) (int, any) { return 200, message("end_turn", text(`{"ok":true}`)) })
	s := newSession(t, noTools)
	r := result(t, s.generate(2, map[string]any{
		"api_key": "sk-test", "base_url": api.srv.URL, "model": "claude-haiku-5-5",
		"system": "You review code.", "effort": "low", "max_tokens": 512,
	}, map[string]any{"prompt": "review", "schema": map[string]any{"type": "object"}}))
	if r["text"] != `{"ok":true}` {
		t.Errorf("text = %v", r["text"])
	}
	req := api.request(t, 1)
	system, _ := json.Marshal(req.body["system"])
	for _, want := range []string{"You review code.", "Reply with only a JSON value", `{\"type\":\"object\"}`} {
		if !strings.Contains(string(system), want) {
			t.Errorf("system lacks %q: %s", want, system)
		}
	}
	if oc, _ := req.body["output_config"].(map[string]any); oc["effort"] != "low" {
		t.Errorf("output_config = %v", req.body["output_config"])
	}
	if req.body["max_tokens"] != float64(512) || req.body["model"] != "claude-haiku-5-5" {
		t.Errorf("max_tokens/model = %v/%v", req.body["max_tokens"], req.body["model"])
	}
	if _, ok := req.body["fallbacks"]; ok || req.header.Get("Anthropic-Beta") != "" {
		t.Errorf("fallbacks on for a model without them: %v %q", req.body["fallbacks"], req.header.Get("Anthropic-Beta"))
	}
}

func TestGenerateFailures(t *testing.T) {
	tests := []struct {
		name  string
		props map[string]any
		reply func(n int, body map[string]any) (int, any)
		want  string
	}{
		{"refusal", nil, func(int, map[string]any) (int, any) {
			m := message("refusal")
			m["stop_details"] = map[string]any{"type": "refusal", "category": "cyber", "explanation": "not this"}
			return 200, m
		}, "the model declined the request (cyber): not this"},
		{"max_tokens", nil, func(int, map[string]any) (int, any) { return 200, message("max_tokens", text("par")) },
			"cut off at max_tokens (16000)"},
		{"max_turns", map[string]any{"max_turns": 2}, func(int, map[string]any) (int, any) {
			return 200, message("tool_use", toolUse("tu", "Repo-read", map[string]any{}))
		}, "still calling tools after 2 turns"},
		{"api error", nil, func(int, map[string]any) (int, any) {
			return 400, map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "message": "bad model"}}
		}, "claude api:"},
		{"no api_key", map[string]any{"api_key": ""}, nil, `api_key is required: api_key: env("ANTHROPIC_API_KEY")`},
		{"bad effort", map[string]any{"effort": "huge"}, nil, `effort must be one of low, medium, high, xhigh, max, not "huge"`},
		{"bad max_tokens", map[string]any{"max_tokens": 0}, nil, "max_tokens must be a positive whole number"},
		{"unknown property", map[string]any{"temperature": 0.2}, nil, `unknown property "temperature"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reply := tc.reply
			if reply == nil {
				reply = func(int, map[string]any) (int, any) { return 200, message("end_turn", text("x")) }
			}
			api := newFakeAPI(t, reply)
			props := map[string]any{"api_key": "sk-test", "base_url": api.srv.URL}
			for k, v := range tc.props {
				props[k] = v
			}
			s := newSession(t, func(string, map[string]any) (any, *wireErr) { return "x", nil })
			m := s.generate(2, props, map[string]any{"prompt": "go"})
			if m.Error == nil || !strings.Contains(m.Error.Message, tc.want) {
				t.Fatalf("error = %v, want it to contain %q", m.Error, tc.want)
			}
		})
	}
}

// The host's $/cancel aborts the call: its request to the API, and a
// tool.call it waits on.
func TestGenerateCancel(t *testing.T) {
	release := make(chan struct{})
	api := newFakeAPI(t, func(int, map[string]any) (int, any) {
		<-release
		return 200, message("end_turn", text("late"))
	})
	// After newFakeAPI's: cleanups run last first, and closing the server
	// waits for this handler.
	t.Cleanup(func() { close(release) })
	s := newSession(t, noTools)
	var list []map[string]any
	for k, v := range map[string]any{"api_key": "sk-test", "base_url": api.srv.URL} {
		list = append(list, map[string]any{"name": k, "value": v})
	}
	s.send(map[string]any{"id": 7, "method": "call", "params": map[string]any{
		"declaration": map[string]any{"kind": "model", "name": "Claude", "props": list},
		"operation":   "generate", "named_args": map[string]any{"prompt": "go"},
	}})
	deadline := time.Now().Add(5 * time.Second)
	for {
		api.mu.Lock()
		n := len(api.requests)
		api.mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.send(map[string]any{"method": "$/cancel", "params": map[string]any{"id": 7}})
	m := s.next()
	if m.Error == nil || !strings.Contains(m.Error.Message, "context canceled") {
		t.Fatalf("reply = %+v, want the call cancelled", m)
	}
}

func TestUnknownOperation(t *testing.T) {
	s := newSession(t, noTools)
	s.send(map[string]any{"id": 2, "method": "call", "params": map[string]any{
		"declaration": map[string]any{"kind": "model", "name": "Claude"}, "operation": "chat"}})
	if m := s.next(); m.Error == nil || !strings.Contains(m.Error.Message, fmt.Sprintf("unknown operation %q", "chat")) {
		t.Fatalf("reply = %+v", m)
	}
}

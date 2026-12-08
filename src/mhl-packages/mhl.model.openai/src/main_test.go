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

// response is a Responses API reply: status "completed" unless the test
// changes it, and usage of 10 input (2 cached) and 5 output (1 reasoning).
func response(id string, output ...map[string]any) map[string]any {
	if output == nil {
		output = []map[string]any{}
	}
	return map[string]any{
		"id": id, "object": "response", "created_at": 1, "model": "gpt-test", "status": "completed",
		"output": output, "error": nil, "incomplete_details": nil,
		"usage": map[string]any{
			"input_tokens": 10, "input_tokens_details": map[string]any{"cached_tokens": 2},
			"output_tokens": 5, "output_tokens_details": map[string]any{"reasoning_tokens": 1},
			"total_tokens": 15,
		},
	}
}

func message(phase string, content ...map[string]any) map[string]any {
	m := map[string]any{"type": "message", "id": "msg_1", "role": "assistant", "status": "completed", "content": content}
	if phase != "" {
		m["phase"] = phase
	}
	return m
}

func text(s string) map[string]any {
	return map[string]any{"type": "output_text", "text": s, "annotations": []any{}}
}

func functionCall(callID, name, args string) map[string]any {
	return map[string]any{"type": "function_call", "id": "fc_" + callID, "call_id": callID, "name": name, "arguments": args, "status": "completed"}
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
		"declaration": map[string]any{"kind": "model", "name": "GPT", "props": list},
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

// props are a declaration's properties: the fake API's URL and a test key
// and model, then extra.
func props(api *fakeAPI, extra map[string]any) map[string]any {
	p := map[string]any{"api_key": "sk-test", "base_url": api.srv.URL, "model": "gpt-test"}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func TestGenerateRunsTheToolLoop(t *testing.T) {
	api := newFakeAPI(t, func(n int, body map[string]any) (int, any) {
		if n == 1 {
			return 200, response("resp_1",
				message("commentary", text("Looking.")),
				functionCall("call_1", "Repo-read", `{"path":"a.txt"}`),
				functionCall("call_2", "Math-add", `{"a":1,"b":2}`))
		}
		return 200, response("resp_2", message("final_answer", text("all "), text("done")))
	})
	s := newSession(t, func(name string, args map[string]any) (any, *wireErr) {
		switch name {
		case "Math-add":
			return nil, &wireErr{Code: "tool_error", Message: "Math.add: boom"}
		case "Repo-read":
			return "contents of " + args["path"].(string), nil
		}
		return nil, &wireErr{Message: "unexpected tool " + name}
	})
	tools := []map[string]any{
		{"name": "Repo-read", "description": "Reads a file.", "input_schema": map[string]any{
			"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}},
			"required": []string{"path"}, "additionalProperties": false}},
		{"name": "Math-add", "input_schema": map[string]any{"type": "object", "properties": map[string]any{}}},
	}
	r := result(t, s.generate(2, props(api, nil), map[string]any{"prompt": "read a.txt", "tools": tools}))

	if r["text"] != "all done" || r["turns"] != float64(2) {
		t.Errorf("result = %v, want text \"all done\" after 2 turns", r)
	}
	usage, _ := r["usage"].(map[string]any)
	if usage["input_tokens"] != float64(20) || usage["output_tokens"] != float64(10) ||
		usage["cache_read_input_tokens"] != float64(4) || usage["reasoning_tokens"] != float64(2) {
		t.Errorf("usage = %v, want the sum of both turns", usage)
	}
	s.mu.Lock()
	calls := s.calls
	s.mu.Unlock()
	if len(calls) != 2 || calls[0]["name"] != "Repo-read" || calls[0]["call"] != float64(2) || calls[1]["name"] != "Math-add" {
		t.Errorf("tool.call requests = %v, want Repo-read then Math-add, both for call 2", calls)
	}

	first := api.request(t, 1)
	if first.path != "/responses" {
		t.Errorf("path = %s, want /responses under base_url", first.path)
	}
	if first.header.Get("Authorization") != "Bearer sk-test" {
		t.Errorf("Authorization = %q", first.header.Get("Authorization"))
	}
	if first.body["model"] != "gpt-test" || first.body["input"] != "read a.txt" {
		t.Errorf("model/input = %v/%v", first.body["model"], first.body["input"])
	}
	for _, key := range []string{"instructions", "previous_response_id", "max_output_tokens", "reasoning"} {
		if _, ok := first.body[key]; ok {
			t.Errorf("%s sent though nothing set it: %v", key, first.body[key])
		}
	}
	sent, _ := json.Marshal(first.body["tools"])
	for _, want := range []string{`"type":"function"`, `"name":"Repo-read"`, `"description":"Reads a file."`, `"required":["path"]`, `"strict":false`} {
		if !strings.Contains(string(sent), want) {
			t.Errorf("tools sent lack %s: %s", want, sent)
		}
	}

	second := api.request(t, 2)
	if second.body["previous_response_id"] != "resp_1" {
		t.Errorf("previous_response_id = %v, want resp_1", second.body["previous_response_id"])
	}
	if _, ok := second.body["tools"]; !ok {
		t.Error("the second request does not send the tools again")
	}
	input, _ := second.body["input"].([]any)
	if len(input) != 2 {
		t.Fatalf("second input = %v, want the two function_call_output items", second.body["input"])
	}
	got, _ := json.Marshal(input)
	for _, want := range []string{
		`"type":"function_call_output"`, `"call_id":"call_1"`, `"output":"contents of a.txt"`,
		`"call_id":"call_2"`, `"output":"error: Math.add: boom"`,
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("function outputs lack %s: %s", want, got)
		}
	}
}

func TestGenerateSchemaSystemAndEffort(t *testing.T) {
	api := newFakeAPI(t, func(int, map[string]any) (int, any) {
		return 200, response("resp_1", message("", text(`{"ok":true}`)))
	})
	s := newSession(t, noTools)
	r := result(t, s.generate(2, props(api, map[string]any{
		"system": "You review code.", "effort": "low", "max_tokens": 512,
	}), map[string]any{"prompt": "review", "schema": map[string]any{"type": "object"}}))
	if r["text"] != `{"ok":true}` {
		t.Errorf("text = %v", r["text"])
	}
	req := api.request(t, 1)
	instructions, _ := req.body["instructions"].(string)
	for _, want := range []string{"You review code.", "Reply with only a JSON value", `{"type":"object"}`} {
		if !strings.Contains(instructions, want) {
			t.Errorf("instructions lack %q: %s", want, instructions)
		}
	}
	if reasoning, _ := req.body["reasoning"].(map[string]any); reasoning["effort"] != "low" {
		t.Errorf("reasoning = %v", req.body["reasoning"])
	}
	if req.body["max_output_tokens"] != float64(512) {
		t.Errorf("max_output_tokens = %v", req.body["max_output_tokens"])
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
			return 200, response("r", message("final_answer", map[string]any{"type": "refusal", "refusal": "not this"}))
		}, "the model declined the request: not this"},
		{"max_output_tokens", map[string]any{"max_tokens": 64}, func(int, map[string]any) (int, any) {
			r := response("r", message("final_answer", text("par")))
			r["status"], r["incomplete_details"] = "incomplete", map[string]any{"reason": "max_output_tokens"}
			return 200, r
		}, "cut off at max_output_tokens (64)"},
		{"content_filter", nil, func(int, map[string]any) (int, any) {
			r := response("r")
			r["status"], r["incomplete_details"] = "incomplete", map[string]any{"reason": "content_filter"}
			return 200, r
		}, "the response is incomplete: content_filter"},
		{"failed", nil, func(int, map[string]any) (int, any) {
			r := response("r")
			r["status"], r["error"] = "failed", map[string]any{"code": "server_error", "message": "boom"}
			return 200, r
		}, "the response failed: boom"},
		{"max_turns", map[string]any{"max_turns": 2}, func(n int, _ map[string]any) (int, any) {
			return 200, response(fmt.Sprintf("r%d", n), functionCall("c", "Repo-read", `{}`))
		}, "still calling tools after 2 turns"},
		{"host failure", nil, func(int, map[string]any) (int, any) {
			return 200, response("r", functionCall("c", "Gone-tool", `{}`))
		}, "tool Gone-tool: unexpected tool"},
		{"api error", nil, func(int, map[string]any) (int, any) {
			return 400, map[string]any{"error": map[string]any{"type": "invalid_request_error", "message": "bad model"}}
		}, "openai api:"},
		{"plain http off loopback", map[string]any{"base_url": "http://192.0.2.1/v1"}, nil, "authenticated requests require HTTPS"},
		{"no api_key", map[string]any{"api_key": ""}, nil, `api_key is required: api_key: env("OPENAI_API_KEY")`},
		{"no model", map[string]any{"model": ""}, nil, "model is required"},
		{"bad effort", map[string]any{"effort": "huge"}, nil, `effort must be one of none, minimal, low, medium, high, xhigh, max, not "huge"`},
		{"bad max_tokens", map[string]any{"max_tokens": 0}, nil, "max_tokens must be a positive whole number"},
		{"unknown property", map[string]any{"temperature": 0.2}, nil, `unknown property "temperature"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reply := tc.reply
			if reply == nil {
				reply = func(int, map[string]any) (int, any) { return 200, response("r", message("", text("x"))) }
			}
			api := newFakeAPI(t, reply)
			s := newSession(t, func(name string, _ map[string]any) (any, *wireErr) {
				if name == "Repo-read" {
					return "x", nil
				}
				return nil, &wireErr{Code: "unknown_call", Message: "unexpected tool " + name}
			})
			m := s.generate(2, props(api, tc.props), map[string]any{"prompt": "go"})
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
		return 200, response("r", message("", text("late")))
	})
	// After newFakeAPI's: cleanups run last first, and closing the server
	// waits for this handler.
	t.Cleanup(func() { close(release) })
	s := newSession(t, noTools)
	var list []map[string]any
	for k, v := range props(api, nil) {
		list = append(list, map[string]any{"name": k, "value": v})
	}
	s.send(map[string]any{"id": 7, "method": "call", "params": map[string]any{
		"declaration": map[string]any{"kind": "model", "name": "GPT", "props": list},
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
		"declaration": map[string]any{"kind": "model", "name": "GPT"}, "operation": "chat"}})
	if m := s.next(); m.Error == nil || !strings.Contains(m.Error.Message, fmt.Sprintf("unknown operation %q", "chat")) {
		t.Fatalf("reply = %+v", m)
	}
}

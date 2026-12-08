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

// response is a generateContent reply with one candidate, the model's turn
// of parts, finished with finish; usage of 10 prompt (2 cached), 5 reply and
// 1 thought tokens.
func response(finish string, parts ...map[string]any) map[string]any {
	return map[string]any{
		"candidates": []any{map[string]any{
			"content":      map[string]any{"role": "model", "parts": parts},
			"finishReason": finish,
		}},
		"usageMetadata": map[string]any{
			"promptTokenCount": 10, "cachedContentTokenCount": 2,
			"candidatesTokenCount": 5, "thoughtsTokenCount": 1, "totalTokenCount": 16,
		},
	}
}

func text(s string) map[string]any { return map[string]any{"text": s} }

func functionCall(id, name string, args map[string]any) map[string]any {
	return map[string]any{"functionCall": map[string]any{"id": id, "name": name, "args": args}, "thoughtSignature": "c2lnbmF0dXJl"}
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
		"declaration": map[string]any{"kind": "model", "name": "Gemini", "props": list},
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
	p := map[string]any{"api_key": "gm-test", "base_url": api.srv.URL, "model": "gemini-test"}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func TestGenerateRunsTheToolLoop(t *testing.T) {
	api := newFakeAPI(t, func(n int, body map[string]any) (int, any) {
		if n == 1 {
			return 200, response("STOP",
				map[string]any{"text": "Planning.", "thought": true},
				text("Looking."),
				functionCall("c1", "Repo-read", map[string]any{"path": "a.txt"}),
				functionCall("c2", "Math-add", map[string]any{"a": 1, "b": 2}))
		}
		return 200, response("STOP", map[string]any{"text": "hmm", "thought": true}, text("all "), text("done"))
	})
	s := newSession(t, func(name string, args map[string]any) (any, *wireErr) {
		switch name {
		case "Math-add":
			return nil, &wireErr{Code: "tool_error", Message: "Math.add: boom"}
		case "Repo-read":
			return map[string]any{"path": args["path"], "size": 3}, nil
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
		t.Errorf("result = %v, want text \"all done\" (no thought) after 2 turns", r)
	}
	usage, _ := r["usage"].(map[string]any)
	if usage["input_tokens"] != float64(20) || usage["output_tokens"] != float64(12) ||
		usage["cache_read_input_tokens"] != float64(4) || usage["thoughts_tokens"] != float64(2) {
		t.Errorf("usage = %v, want the sum of both turns (output counting thoughts)", usage)
	}
	s.mu.Lock()
	calls := s.calls
	s.mu.Unlock()
	if len(calls) != 2 || calls[0]["name"] != "Repo-read" || calls[0]["call"] != float64(2) || calls[1]["name"] != "Math-add" {
		t.Errorf("tool.call requests = %v, want Repo-read then Math-add, both for call 2", calls)
	}

	first := api.request(t, 1)
	if !strings.HasSuffix(first.path, "/models/gemini-test:generateContent") {
		t.Errorf("path = %s", first.path)
	}
	if first.header.Get("X-Goog-Api-Key") != "gm-test" {
		t.Errorf("x-goog-api-key = %q", first.header.Get("X-Goog-Api-Key"))
	}
	if _, ok := first.body["systemInstruction"]; ok {
		t.Errorf("systemInstruction sent without a system prompt or schema: %v", first.body["systemInstruction"])
	}
	sent, _ := json.Marshal(first.body["tools"])
	for _, want := range []string{`"functionDeclarations"`, `"name":"Repo-read"`, `"description":"Reads a file."`, `"parametersJsonSchema"`, `"required":["path"]`} {
		if !strings.Contains(string(sent), want) {
			t.Errorf("tools sent lack %s: %s", want, sent)
		}
	}

	second := api.request(t, 2)
	contents, _ := second.body["contents"].([]any)
	if len(contents) != 3 {
		t.Fatalf("second request has %d contents, want user, model, user(function responses)", len(contents))
	}
	model, _ := json.Marshal(contents[1])
	for _, want := range []string{`"role":"model"`, `"thoughtSignature":"c2lnbmF0dXJl"`, `"thought":true`, `"id":"c1"`} {
		if !strings.Contains(string(model), want) {
			t.Errorf("the model's turn does not go back as it came, lacks %s: %s", want, model)
		}
	}
	last, _ := json.Marshal(contents[2])
	for _, want := range []string{
		`"role":"user"`, `"functionResponse"`,
		`"id":"c1"`, `"name":"Repo-read"`, `"output":{"path":"a.txt","size":3}`,
		`"id":"c2"`, `"error":"Math.add: boom"`,
	} {
		if !strings.Contains(string(last), want) {
			t.Errorf("function responses lack %s: %s", want, last)
		}
	}
}

func TestGenerateSchemaSystemAndEffort(t *testing.T) {
	api := newFakeAPI(t, func(int, map[string]any) (int, any) { return 200, response("STOP", text(`{"ok":true}`)) })
	s := newSession(t, noTools)
	r := result(t, s.generate(2, props(api, map[string]any{
		"system": "You review code.", "effort": "low", "max_tokens": 512,
	}), map[string]any{"prompt": "review", "schema": map[string]any{"type": "object"}}))
	if r["text"] != `{"ok":true}` {
		t.Errorf("text = %v", r["text"])
	}
	req := api.request(t, 1)
	system, _ := json.Marshal(req.body["systemInstruction"])
	for _, want := range []string{"You review code.", "Reply with only a JSON value", `{\"type\":\"object\"}`} {
		if !strings.Contains(string(system), want) {
			t.Errorf("systemInstruction lacks %q: %s", want, system)
		}
	}
	gen, _ := json.Marshal(req.body["generationConfig"])
	for _, want := range []string{`"maxOutputTokens":512`, `"thinkingLevel":"LOW"`} {
		if !strings.Contains(string(gen), want) {
			t.Errorf("generationConfig lacks %s: %s", want, gen)
		}
	}
}

func TestGenerateFailures(t *testing.T) {
	tests := []struct {
		name  string
		props map[string]any
		reply func(n int, body map[string]any) (int, any)
		want  string
	}{
		{"blocked prompt", nil, func(int, map[string]any) (int, any) {
			return 200, map[string]any{"promptFeedback": map[string]any{"blockReason": "SAFETY", "blockReasonMessage": "not this"}}
		}, "the prompt was blocked (safety): not this"},
		{"safety", nil, func(int, map[string]any) (int, any) { return 200, response("SAFETY") },
			"the model declined the request (safety)"},
		{"max_tokens", map[string]any{"max_tokens": 64}, func(int, map[string]any) (int, any) { return 200, response("MAX_TOKENS", text("par")) },
			"cut off at max_output_tokens (64)"},
		{"malformed call", nil, func(int, map[string]any) (int, any) {
			r := response("MALFORMED_FUNCTION_CALL")
			r["candidates"].([]any)[0].(map[string]any)["finishMessage"] = "bad args"
			return 200, r
		}, "the reply did not finish (malformed_function_call): bad args"},
		{"no candidate", nil, func(int, map[string]any) (int, any) { return 200, map[string]any{"candidates": []any{}} },
			"the model returned no candidate"},
		{"max_turns", map[string]any{"max_turns": 2}, func(int, map[string]any) (int, any) {
			return 200, response("STOP", functionCall("c", "Repo-read", map[string]any{}))
		}, "still calling tools after 2 turns"},
		{"host failure", nil, func(int, map[string]any) (int, any) {
			return 200, response("STOP", functionCall("c", "Gone-tool", map[string]any{}))
		}, "tool Gone-tool: unexpected tool"},
		{"api error", nil, func(int, map[string]any) (int, any) {
			return 400, map[string]any{"error": map[string]any{"code": 400, "message": "bad model", "status": "INVALID_ARGUMENT"}}
		}, "gemini api:"},
		{"no api_key", map[string]any{"api_key": ""}, nil, `api_key is required: api_key: env("GEMINI_API_KEY")`},
		{"no model", map[string]any{"model": ""}, nil, "model is required"},
		{"bad effort", map[string]any{"effort": "max"}, nil, `effort must be one of minimal, low, medium, high, xhigh, not "max"`},
		{"bad max_tokens", map[string]any{"max_tokens": 0}, nil, "max_tokens must be a positive whole number"},
		{"unknown property", map[string]any{"temperature": 0.2}, nil, `unknown property "temperature"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reply := tc.reply
			if reply == nil {
				reply = func(int, map[string]any) (int, any) { return 200, response("STOP", text("x")) }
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
		return 200, response("STOP", text("late"))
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
		"declaration": map[string]any{"kind": "model", "name": "Gemini", "props": list},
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
		"declaration": map[string]any{"kind": "model", "name": "Gemini"}, "operation": "chat"}})
	if m := s.next(); m.Error == nil || !strings.Contains(m.Error.Message, fmt.Sprintf("unknown operation %q", "chat")) {
		t.Fatalf("reply = %+v", m)
	}
}

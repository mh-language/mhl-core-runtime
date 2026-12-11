package main

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

// embedCall sends an embed call on a declaration with props, and returns
// its reply.
func (s *session) embed(id int, props map[string]any, args []any, named map[string]any) inMsg {
	s.t.Helper()
	var list []map[string]any
	for k, v := range props {
		list = append(list, map[string]any{"name": k, "value": v})
	}
	params := map[string]any{
		"declaration": map[string]any{"kind": "model", "name": "GPT", "props": list},
		"operation":   "embed",
	}
	if args != nil {
		params["args"] = args
	}
	if named != nil {
		params["named_args"] = named
	}
	s.send(map[string]any{"id": id, "method": "call", "params": params})
	return s.next()
}

func (f *fakeAPI) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// embedProps is a declaration that only embeds: no model.
func embedProps(api *fakeAPI, extra map[string]any) map[string]any {
	p := map[string]any{"api_key": "sk-test", "base_url": api.srv.URL, "embedding_model": "embed-test"}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

// fakeVector is the fake API's embedding of a text: its length, then 1/3.
func fakeVector(s string) []any { return []any{len(s), 1.0 / 3} }

// embeddings answers an embeddings request with fakeVector of each input,
// listed last first: the order is the index's to give.
func embeddings(body map[string]any) map[string]any {
	inputs, _ := body["input"].([]any)
	data := []any{}
	for i := len(inputs) - 1; i >= 0; i-- {
		s, _ := inputs[i].(string)
		data = append(data, map[string]any{"object": "embedding", "index": i, "embedding": fakeVector(s)})
	}
	return map[string]any{"object": "list", "data": data, "model": body["model"],
		"usage": map[string]any{"prompt_tokens": 3, "total_tokens": 3}}
}

func embedResult(t *testing.T, m inMsg) any {
	t.Helper()
	if m.Error != nil {
		t.Fatalf("embed failed: %s", m.Error.Message)
	}
	var r any
	if err := json.Unmarshal(m.Result, &r); err != nil {
		t.Fatalf("result %s: %v", m.Result, err)
	}
	return r
}

func TestEmbedOneAndMany(t *testing.T) {
	api := newFakeAPI(t, func(_ int, body map[string]any) (int, any) { return 200, embeddings(body) })
	s := newSession(t, noTools)

	one := s.embed(2, embedProps(api, nil), []any{"hello"}, nil)
	if got := embedResult(t, one); !reflect.DeepEqual(got, []any{5.0, 0.33333334}) {
		t.Errorf("embed(\"hello\") = %v, want [5, 1/3 as a float32]", got)
	}
	// The shortest text of the float32, not the float64's 17 digits.
	if !strings.Contains(string(one.Result), "0.33333334") || strings.Contains(string(one.Result), "0.3333333333") {
		t.Errorf("vector sent as %s, want the float32's shortest text", one.Result)
	}
	req := api.request(t, 1)
	if req.path != "/embeddings" || req.header.Get("Authorization") != "Bearer sk-test" {
		t.Errorf("request = %s, Authorization %q", req.path, req.header.Get("Authorization"))
	}
	if req.body["model"] != "embed-test" || !reflect.DeepEqual(req.body["input"], []any{"hello"}) {
		t.Errorf("body = %v", req.body)
	}
	for _, key := range []string{"dimensions", "encoding_format"} {
		if _, ok := req.body[key]; ok {
			t.Errorf("%s sent though nothing set it: %v", key, req.body[key])
		}
	}

	many := embedResult(t, s.embed(3, embedProps(api, map[string]any{"embedding_dimensions": 256}),
		nil, map[string]any{"input": []any{"a", "bb", "ccc"}, "task": "query"}))
	third := 0.33333334
	if want := []any{[]any{1.0, third}, []any{2.0, third}, []any{3.0, third}}; !reflect.DeepEqual(many, want) {
		t.Errorf("embed([a, bb, ccc]) = %v, want the vectors in input's order", many)
	}
	if req := api.request(t, 2); req.body["dimensions"] != float64(256) {
		t.Errorf("dimensions = %v, want 256", req.body["dimensions"])
	}
}

func TestEmbedEmptyArrayMakesNoRequest(t *testing.T) {
	api := newFakeAPI(t, func(_ int, body map[string]any) (int, any) { return 200, embeddings(body) })
	s := newSession(t, noTools)
	m := s.embed(2, embedProps(api, nil), []any{[]any{}}, nil)
	if got := embedResult(t, m); !reflect.DeepEqual(got, []any{}) {
		t.Errorf("embed([]) = %v, want []", got)
	}
	if n := api.count(); n != 0 {
		t.Errorf("the API got %d request(s), want none", n)
	}
}

func TestEmbedSplitsBatches(t *testing.T) {
	defer func(n, b int) { embedBatchInputs, embedBatchBytes = n, b }(embedBatchInputs, embedBatchBytes)
	embedBatchInputs, embedBatchBytes = 2, 6

	api := newFakeAPI(t, func(_ int, body map[string]any) (int, any) { return 200, embeddings(body) })
	s := newSession(t, noTools)
	texts := []any{"a", "b", "c", "dddddddd", "ee", "f"}
	got := embedResult(t, s.embed(2, embedProps(api, nil), []any{texts}, nil)).([]any)
	if len(got) != len(texts) {
		t.Fatalf("got %d vectors for %d texts", len(got), len(texts))
	}
	for i, v := range got {
		if n := v.([]any)[0]; n != float64(len(texts[i].(string))) {
			t.Errorf("vector %d = %v, want the one of %q", i, v, texts[i])
		}
	}
	// Two texts at most, six bytes at most, a longer text alone.
	want := [][]any{{"a", "b"}, {"c"}, {"dddddddd"}, {"ee", "f"}}
	if n := api.count(); n != len(want) {
		t.Fatalf("the API got %d requests, want %d", n, len(want))
	}
	for i, w := range want {
		if got := api.request(t, i+1).body["input"]; !reflect.DeepEqual(got, w) {
			t.Errorf("request %d input = %v, want %v", i+1, got, w)
		}
	}
}

// A call whose vectors would not fit in one reply stops after the request
// that shows it, and says how many texts fit.
func TestEmbedReplyLimit(t *testing.T) {
	defer func(n, l int) { embedBatchInputs, embedReplyLimit = n, l }(embedBatchInputs, embedReplyLimit)
	embedBatchInputs, embedReplyLimit = 2, 100

	api := newFakeAPI(t, func(_ int, body map[string]any) (int, any) { return 200, embeddings(body) })
	s := newSession(t, noTools)
	texts := []any{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}
	m := s.embed(2, embedProps(api, nil), []any{texts}, nil)
	// Each vector is [1,0.33333334] and a comma: 15 bytes, so 6 fit in 100.
	if m.Error == nil || !strings.Contains(m.Error.Message, "embed at most 6 texts per call") {
		t.Fatalf("reply = %+v, want the reply limit", m)
	}
	if n := api.count(); n != 1 {
		t.Errorf("the API got %d requests, want 1: the rest are not paid for", n)
	}
}

// An OpenAI-compatible server may send each embedding as base64 float32s.
func TestEmbedBase64(t *testing.T) {
	api := newFakeAPI(t, func(_ int, body map[string]any) (int, any) {
		b := make([]byte, 8)
		binary.LittleEndian.PutUint32(b, math.Float32bits(1))
		binary.LittleEndian.PutUint32(b[4:], math.Float32bits(-2.5))
		return 200, map[string]any{"object": "list", "model": "m", "usage": map[string]any{},
			"data": []any{map[string]any{"object": "embedding", "index": 0, "embedding": base64.StdEncoding.EncodeToString(b)}}}
	})
	s := newSession(t, noTools)
	if got := embedResult(t, s.embed(2, embedProps(api, nil), []any{"x"}, nil)); !reflect.DeepEqual(got, []any{1.0, -2.5}) {
		t.Errorf("embed = %v, want [1, -2.5]", got)
	}
}

func TestEmbedFailures(t *testing.T) {
	ok := func(_ int, body map[string]any) (int, any) { return 200, embeddings(body) }
	tests := []struct {
		name  string
		props map[string]any
		args  []any
		named map[string]any
		reply func(n int, body map[string]any) (int, any)
		want  string
	}{
		{"no embedding_model", map[string]any{"embedding_model": "", "model": "gpt-test"}, []any{"x"}, nil, nil,
			`GPT: embedding_model is required to embed, e.g. embedding_model: "text-embedding-3-small"`},
		{"no api_key", map[string]any{"api_key": ""}, []any{"x"}, nil, nil, "api_key is required"},
		{"bad embedding_dimensions", map[string]any{"embedding_dimensions": 1.5}, []any{"x"}, nil, nil,
			"embedding_dimensions must be a positive whole number"},
		{"no input", nil, nil, nil, nil, "embed: input is required"},
		{"null input", nil, []any{nil}, nil, nil, "embed: input is required"},
		{"input a number", nil, []any{3}, nil, nil, "embed: input must be a string or an array of strings"},
		{"item not a string", nil, []any{[]any{"a", 2}}, nil, nil, "embed: input[1] is not a string"},
		{"empty string", nil, []any{" "}, nil, nil, "embed: input is empty"},
		{"empty item", nil, []any{[]any{"a", ""}}, nil, nil, "embed: input[1] is empty"},
		{"bad task", nil, []any{"x"}, map[string]any{"task": "search"}, nil, `embed: task must be one of document, query, not "search"`},
		{"unknown argument", nil, []any{"x"}, map[string]any{"model": "m"}, nil, `embed: unknown argument "model"`},
		{"input twice", nil, []any{"x"}, map[string]any{"input": "y"}, nil, "embed: input is given twice"},
		{"too many arguments", nil, []any{"x", "query", 3}, nil, nil, "embed: takes input and task, not 3 arguments"},
		{"api error", nil, []any{"x"}, nil, func(int, map[string]any) (int, any) {
			return 400, map[string]any{"error": map[string]any{"type": "invalid_request_error", "message": "bad model"}}
		}, "openai api:"},
		{"too few embeddings", nil, []any{[]any{"a", "b"}}, nil, func(int, map[string]any) (int, any) {
			return 200, embeddings(map[string]any{"input": []any{"a"}})
		}, "openai api: 1 embeddings for 2 inputs"},
		{"index twice", nil, []any{[]any{"a", "b"}}, nil, func(int, map[string]any) (int, any) {
			r := embeddings(map[string]any{"input": []any{"a", "b"}})
			for _, d := range r["data"].([]any) {
				d.(map[string]any)["index"] = 0
			}
			return 200, r
		}, "openai api: embedding index 0 for 2 inputs"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reply := tc.reply
			if reply == nil {
				reply = ok
			}
			api := newFakeAPI(t, reply)
			s := newSession(t, noTools)
			m := s.embed(2, embedProps(api, tc.props), tc.args, tc.named)
			if m.Error == nil || !strings.Contains(m.Error.Message, tc.want) {
				t.Fatalf("error = %v, want it to contain %q", m.Error, tc.want)
			}
		})
	}
}

// generate still needs model: a declaration that only embeds cannot be an
// agent's engine.
func TestGenerateOnAnEmbeddingDeclaration(t *testing.T) {
	api := newFakeAPI(t, func(int, map[string]any) (int, any) { return 200, response("r", message("", text("x"))) })
	s := newSession(t, noTools)
	m := s.generate(2, embedProps(api, nil), map[string]any{"prompt": "go"})
	if m.Error == nil || !strings.Contains(m.Error.Message, `GPT: model is required, e.g. model: "gpt-6.2-sol"`) {
		t.Fatalf("error = %v, want model required", m.Error)
	}
}

package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// embed sends an embed call on a declaration with props, and returns its
// reply.
func (s *session) embed(id int, props map[string]any, args []any, named map[string]any) inMsg {
	s.t.Helper()
	var list []map[string]any
	for k, v := range props {
		list = append(list, map[string]any{"name": k, "value": v})
	}
	params := map[string]any{
		"declaration": map[string]any{"kind": "model", "name": "Gemini", "props": list},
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
	p := map[string]any{"api_key": "gm-test", "base_url": api.srv.URL, "embedding_model": "embed-test"}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

// requestTexts is the text of each request of a batchEmbedContents body.
func requestTexts(body map[string]any) []any {
	texts := []any{}
	reqs, _ := body["requests"].([]any)
	for _, r := range reqs {
		content, _ := r.(map[string]any)["content"].(map[string]any)
		parts, _ := content["parts"].([]any)
		if len(parts) > 0 {
			texts = append(texts, parts[0].(map[string]any)["text"])
		}
	}
	return texts
}

// embeddings answers a batchEmbedContents request: for each text, its
// length, then 1/3.
func embeddings(body map[string]any) map[string]any {
	list := []any{}
	for _, t := range requestTexts(body) {
		list = append(list, map[string]any{"values": []any{len(t.(string)), 1.0 / 3}})
	}
	return map[string]any{"embeddings": list}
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
	if !strings.Contains(string(one.Result), "0.33333334") || strings.Contains(string(one.Result), "0.3333333333") {
		t.Errorf("vector sent as %s, want the float32's shortest text", one.Result)
	}
	req := api.request(t, 1)
	if !strings.HasSuffix(req.path, "/models/embed-test:batchEmbedContents") {
		t.Errorf("path = %s", req.path)
	}
	if req.header.Get("X-Goog-Api-Key") != "gm-test" {
		t.Errorf("x-goog-api-key = %q", req.header.Get("X-Goog-Api-Key"))
	}
	if got := requestTexts(req.body); !reflect.DeepEqual(got, []any{"hello"}) {
		t.Errorf("texts = %v", got)
	}
	sent, _ := json.Marshal(req.body)
	for _, key := range []string{"taskType", "outputDimensionality"} {
		if strings.Contains(string(sent), key) {
			t.Errorf("%s sent though nothing set it: %s", key, sent)
		}
	}

	many := embedResult(t, s.embed(3, embedProps(api, map[string]any{"embedding_dimensions": 256}),
		nil, map[string]any{"input": []any{"a", "bb", "ccc"}, "task": "query"}))
	third := 0.33333334
	if want := []any{[]any{1.0, third}, []any{2.0, third}, []any{3.0, third}}; !reflect.DeepEqual(many, want) {
		t.Errorf("embed([a, bb, ccc]) = %v, want the vectors in input's order", many)
	}
	sent, _ = json.Marshal(api.request(t, 2).body)
	for _, want := range []string{`"taskType":"RETRIEVAL_QUERY"`, `"outputDimensionality":256`, `"model":"models/embed-test"`} {
		if !strings.Contains(string(sent), want) {
			t.Errorf("request lacks %s: %s", want, sent)
		}
	}

	embedResult(t, s.embed(4, embedProps(api, nil), []any{"doc", "document"}, nil))
	if sent, _ := json.Marshal(api.request(t, 3).body); !strings.Contains(string(sent), `"taskType":"RETRIEVAL_DOCUMENT"`) {
		t.Errorf("task document sent as %s", sent)
	}
}

func TestEmbedEmptyArrayMakesNoRequest(t *testing.T) {
	api := newFakeAPI(t, func(_ int, body map[string]any) (int, any) { return 200, embeddings(body) })
	s := newSession(t, noTools)
	if got := embedResult(t, s.embed(2, embedProps(api, nil), []any{[]any{}}, nil)); !reflect.DeepEqual(got, []any{}) {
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
	want := [][]any{{"a", "b"}, {"c"}, {"dddddddd"}, {"ee", "f"}}
	if n := api.count(); n != len(want) {
		t.Fatalf("the API got %d requests, want %d", n, len(want))
	}
	for i, w := range want {
		if got := requestTexts(api.request(t, i+1).body); !reflect.DeepEqual(got, w) {
			t.Errorf("request %d texts = %v, want %v", i+1, got, w)
		}
	}
}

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
		{"no embedding_model", map[string]any{"embedding_model": "", "model": "gemini-test"}, []any{"x"}, nil, nil,
			`Gemini: embedding_model is required to embed, e.g. embedding_model: "gemini-embedding-001"`},
		{"no api_key", map[string]any{"api_key": ""}, []any{"x"}, nil, nil, "api_key is required"},
		{"bad embedding_dimensions", map[string]any{"embedding_dimensions": 0}, []any{"x"}, nil, nil,
			"embedding_dimensions must be a positive whole number"},
		{"no input", nil, nil, nil, nil, "embed: input is required"},
		{"input an object", nil, []any{map[string]any{"a": 1}}, nil, nil, "embed: input must be a string or an array of strings"},
		{"item not a string", nil, []any{[]any{"a", true}}, nil, nil, "embed: input[1] is not a string"},
		{"empty string", nil, []any{""}, nil, nil, "embed: input is empty"},
		{"bad task", nil, []any{"x"}, map[string]any{"task": "RETRIEVAL_QUERY"}, nil, `embed: task must be one of document, query, not "RETRIEVAL_QUERY"`},
		{"unknown argument", nil, []any{"x"}, map[string]any{"dimensions": 3}, nil, `embed: unknown argument "dimensions"`},
		{"too many arguments", nil, []any{"x", "query", 3}, nil, nil, "embed: takes input and task, not 3 arguments"},
		{"api error", nil, []any{"x"}, nil, func(int, map[string]any) (int, any) {
			return 400, map[string]any{"error": map[string]any{"code": 400, "message": "bad model", "status": "INVALID_ARGUMENT"}}
		}, "gemini api:"},
		{"too few embeddings", nil, []any{[]any{"a", "b"}}, nil, func(int, map[string]any) (int, any) {
			return 200, map[string]any{"embeddings": []any{map[string]any{"values": []any{1}}}}
		}, "gemini api: 1 embeddings for 2 inputs"},
		{"no numbers", nil, []any{"a"}, nil, func(int, map[string]any) (int, any) {
			return 200, map[string]any{"embeddings": []any{map[string]any{"values": []any{}}}}
		}, "gemini api: embedding 0 has no numbers"},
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
	api := newFakeAPI(t, func(int, map[string]any) (int, any) { return 200, embeddings(map[string]any{}) })
	s := newSession(t, noTools)
	m := s.generate(2, embedProps(api, nil), map[string]any{"prompt": "go"})
	if m.Error == nil || !strings.Contains(m.Error.Message, `Gemini: model is required, e.g. model: "gemini-3.8-flash"`) {
		t.Fatalf("error = %v, want model required", m.Error)
	}
}

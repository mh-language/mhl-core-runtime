package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// declared builds the call params the host sends for `extension mcp <name>
// { ... }` with props, then operation(args...).
func declared(t *testing.T, name string, props map[string]any, operation string, args ...any) callParams {
	t.Helper()
	type prop struct {
		Name  string `json:"name"`
		Value any    `json:"value"`
	}
	var ps []prop
	for k, v := range props {
		ps = append(ps, prop{k, v})
	}
	raw, err := json.Marshal(map[string]any{
		"declaration": map[string]any{"kind": "mcp", "name": name, "props": ps},
		"operation":   operation,
		"args":        args,
	})
	if err != nil {
		t.Fatal(err)
	}
	var p callParams
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestServerConfigFromProperties(t *testing.T) {
	cfg, err := serverConfigFrom(declared(t, "S", map[string]any{
		"transport": "stdio",
		"command":   "npx",
		"args":      []any{"-y", "@scope/server", 3},
		"url":       "http://x",
		"headers":   map[string]any{"Authorization": "Bearer t", "X-N": 1},
		"protocol":  "2025-06-18",
	}, "call", "t"))
	if err != nil {
		t.Fatal(err)
	}
	want := ServerConfig{
		Name: "S", Transport: TransportStdio, Protocol: ProtocolHandshake2506,
		Command: "npx", Args: []string{"-y", "@scope/server"},
		URL: "http://x", Headers: map[string]string{"Authorization": "Bearer t"},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("cfg = %+v\nwant  %+v (non-string args/headers are dropped, as before)", cfg, want)
	}
}

func TestServerConfigRejectsAnUnknownProtocol(t *testing.T) {
	_, err := serverConfigFrom(declared(t, "Wiki", map[string]any{"protocol": "1999-01-01"}, "call"))
	want := `mcp "Wiki" protocol "1999-01-01" is not supported — use "auto", "2026-07-28", "2025-11-25", or "2025-06-18"`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant  %s", err, want)
	}
}

// Argument errors read, after the host's "<Name>.<op>: " prefix, like the
// built-in's.
func TestOperationArgumentErrors(t *testing.T) {
	props := map[string]any{"transport": "http", "url": "http://127.0.0.1:1"}
	cases := []struct {
		op    string
		args  []any
		named map[string]any
		want  string
	}{
		{"call", nil, nil, "requires a string tool name as its first argument"},
		{"call", []any{1.0}, nil, "requires a string tool name as its first argument"},
		{"call", []any{"t", "x"}, nil, "second argument must be an object of tool arguments"},
		{"call", []any{"t"}, map[string]any{"arguments": []any{}}, "arguments must be an object"},
		{"list_tools", []any{"x"}, nil, "takes no arguments"},
		{"discover", nil, map[string]any{"x": 1.0}, "takes no arguments"},
		{"read_resource", nil, nil, `mcp "S" has no method "read_resource"`},
	}
	for _, c := range cases {
		p := declared(t, "S", props, c.op, c.args...)
		p.NamedArgs = c.named
		_, err := operation(context.Background(), NewClient(), p)
		if err == nil || err.Error() != c.want {
			t.Errorf("%s(%v, %v): err = %v, want %q", c.op, c.args, c.named, err, c.want)
		}
	}
}

func TestIssueDecodesAndRejectsInputRequired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(body), `"book_flight"`) {
			io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"resultType":"input_required","inputRequests":[]}}`)
			return
		}
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"a"}]}}`)
	}))
	defer srv.Close()
	props := map[string]any{"transport": "http", "url": srv.URL}

	v, err := operation(context.Background(), NewClient(), declared(t, "S", props, "list_tools"))
	if err != nil {
		t.Fatal(err)
	}
	if tools := v.(map[string]any)["tools"].([]any); len(tools) != 1 {
		t.Fatalf("list_tools = %v", v)
	}

	_, err = operation(context.Background(), NewClient(), declared(t, "S", props, "call", "book_flight", map[string]any{}))
	if err == nil || !strings.Contains(err.Error(), "Multi Round-Trip Requests") {
		t.Fatalf("input_required: err = %v", err)
	}
}

func TestXMCPHeaderNames(t *testing.T) {
	got := xMCPHeaderNames(map[string]any{"properties": map[string]any{
		"region": map[string]any{"type": "string", "x-mcp-header": "Region"},
		"limit":  map[string]any{"type": "integer", "x-mcp-header": "Limit"},
		"dry":    map[string]any{"type": "boolean", "x-mcp-header": "Dry"},
		"filter": map[string]any{"type": "object", "x-mcp-header": "Filter"}, // not a scalar
		"query":  map[string]any{"type": "string"},
	}})
	want := map[string]string{"region": "Region", "limit": "Limit", "dry": "Dry"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("names = %v, want %v", got, want)
	}
}

func TestFormatHeaderParamValue(t *testing.T) {
	for v, want := range map[any]string{"us-west1": "us-west1", true: "true", false: "false", 42.0: "42"} {
		if got, ok := formatHeaderParamValue(v); !ok || got != want {
			t.Errorf("%v → %q, %v", v, got, ok)
		}
	}
	for _, v := range []any{1.5, nil, []any{}} {
		if _, ok := formatHeaderParamValue(v); ok {
			t.Errorf("%v should not be formatted", v)
		}
	}
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// pageResult is a tools/list page of a five-tool catalogue, two tools a page.
// Cursors are numbers, which the protocol does not allow but a server may send:
// they must go back as they came.
func pageResult(cursor string) string {
	switch cursor {
	case "":
		return `{"tools":[{"name":"a"},{"name":"b"}],"nextCursor":2,"_meta":{"ttlMs":7}}`
	case "2":
		return `{"tools":[{"name":"c"},{"name":"d"}],"nextCursor":4}`
	case "4":
		return `{"tools":[{"name":"e","inputSchema":{"properties":{"region":{"type":"string","x-mcp-header":"Region"}}}}],"nextCursor":""}`
	}
	return ""
}

func names(t *testing.T, res Result) string {
	t.Helper()
	if rawField(t, res, "nextCursor") != nil {
		t.Errorf("nextCursor left in %s", res.Raw)
	}
	var out []string
	tools, _ := rawField(t, res, "tools").([]any)
	for _, tool := range tools {
		out = append(out, tool.(map[string]any)["name"].(string))
	}
	return strings.Join(out, "")
}

var listRequest = ToolRequest{Method: "tools/list"}

func TestStdioListReadsEveryPageInOneProcess(t *testing.T) {
	for _, tc := range []struct {
		script   string
		protocol Protocol
		seen     string
	}{
		{"pages,notify", ProtocolAuto, "start server/discover start tools/list tools/list tools/list"},
		{"pages,legacy", ProtocolHandshake2511, "start initialize notifications/initialized tools/list tools/list tools/list"},
		// Pinned to the stateless form, each request has its own process.
		{"pages", ProtocolStateless, "start tools/list start tools/list start tools/list"},
	} {
		t.Run(string(tc.protocol)+tc.script, func(t *testing.T) {
			server, seen := scriptedServer(t, tc.script)
			server.Protocol = tc.protocol
			res, err := NewClient().CallTool(context.Background(), server, listRequest)
			if err != nil {
				t.Fatal(err)
			}
			if got := names(t, res); got != "abcde" {
				t.Errorf("tools = %s", got)
			}
			if got := seen(); got != tc.seen {
				t.Errorf("requests = %s, want %s", got, tc.seen)
			}
		})
	}
}

// pagedHTTP answers tools/list with page(cursor), or an error when that is "".
func pagedHTTP(t *testing.T, legacy bool, delay time.Duration, page func(string) string) (ServerConfig, *[]string, *http.Header) {
	t.Helper()
	var ids []string
	var called http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Cursor json.RawMessage `json:"cursor"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		result := `{}`
		switch {
		case strings.HasPrefix(req.Method, "notifications/"):
			w.WriteHeader(http.StatusAccepted)
			return
		case req.Method == "initialize":
			w.Header().Set("Mcp-Session-Id", "s1")
		case legacy && r.Header.Get("Mcp-Session-Id") != "s1":
			w.WriteHeader(http.StatusBadRequest)
			return
		case req.Method == "tools/call":
			called = r.Header.Clone()
		case req.Method == "tools/list":
			ids = append(ids, fmt.Sprint(req.ID))
			time.Sleep(delay)
			if result = page(string(req.Params.Cursor)); result == "" {
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"error":{"code":-32602,"message":"bad cursor"}}`, req.ID)
				return
			}
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, req.ID, result)
	}))
	t.Cleanup(srv.Close)
	return ServerConfig{Name: "H", Transport: TransportHTTP, URL: srv.URL}, &ids, &called
}

func TestHTTPListReadsEveryPage(t *testing.T) {
	for _, tc := range []struct {
		name     string
		legacy   bool
		protocol Protocol
		ids      string
	}{
		{"auto", false, ProtocolAuto, "1 1 1"},
		{"stateless", false, ProtocolStateless, "1 1 1"},
		{"auto handshake", true, ProtocolAuto, "2 3 4"},
		{"handshake", true, ProtocolHandshake2506, "2 3 4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, ids, _ := pagedHTTP(t, tc.legacy, 0, pageResult)
			server.Protocol = tc.protocol
			res, err := NewClient().CallTool(context.Background(), server, listRequest)
			if err != nil {
				t.Fatal(err)
			}
			if got := names(t, res); got != "abcde" {
				t.Errorf("tools = %s", got)
			}
			if res.TTLMs != 7 {
				t.Errorf("ttlMs = %d", res.TTLMs)
			}
			if got := strings.Join(*ids, " "); got != tc.ids {
				t.Errorf("ids = %s, want %s", got, tc.ids)
			}
		})
	}
}

// The probe's limit is for finding the revision, not for the whole catalogue.
func TestHTTPAutoPagesMayTakeLongerThanTheProbe(t *testing.T) {
	server, _, _ := pagedHTTP(t, false, 120*time.Millisecond, pageResult)
	c := NewClient()
	c.ProbeTimeout = 250 * time.Millisecond
	res, err := c.CallTool(context.Background(), server, listRequest)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(t, res); got != "abcde" {
		t.Errorf("tools = %s", got)
	}
}

func TestListThatDoesNotEndIsAnError(t *testing.T) {
	n := 0
	for _, tc := range []struct {
		name, want string
		page       func(string) string
	}{
		{"repeated cursor", "repeated a nextCursor", func(string) string { return `{"tools":[],"nextCursor":"x"}` }},
		{"endless", "limit of 100", func(string) string { n++; return fmt.Sprintf(`{"tools":[],"nextCursor":"%d"}`, n) }},
		{"failed page", "page 2: request failed", func(c string) string {
			if c == "" {
				return pageResult("")
			}
			return ""
		}},
		{"malformed page", "page 2: malformed", func(c string) string {
			if c == "" {
				return pageResult("")
			}
			return `{"tools":"none"}`
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _, _ := pagedHTTP(t, false, 0, tc.page)
			_, err := NewClient().CallTool(context.Background(), server, listRequest)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "handshake") {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestHTTPCallFindsParamHeadersOnALaterPage(t *testing.T) {
	for _, protocol := range []Protocol{ProtocolAuto, ProtocolStateless} {
		server, ids, called := pagedHTTP(t, false, 0, pageResult)
		server.Protocol = protocol
		c := NewClient()
		call := func(tool string) {
			*ids = nil
			if _, err := c.CallTool(context.Background(), server, ToolRequest{Method: "tools/call",
				Params: map[string]any{"name": tool, "arguments": map[string]any{"region": "br"}}}); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < 2; i++ { // the probe, then the known revision
			call("e")
			if got := called.Get("Mcp-Param-Region"); got != "br" || len(*ids) != 3 {
				t.Errorf("%s: header = %q after %d pages", protocol, got, len(*ids))
			}
		}
		call("a")
		if len(*ids) != 1 {
			t.Errorf("%s: read %d pages for a tool on the first", protocol, len(*ids))
		}
	}
}

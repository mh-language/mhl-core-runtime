package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// runScriptedMock is a stdio server whose behavior is a comma-separated list in
// MHL_MCP_SCRIPT. It appends "start" and each method it gets to MHL_MCP_LOG.
//
//	notify         a notification before every response
//	legacy         initialize required; else as one of the next three
//	  silent         a request before initialize gets no answer
//	  exits          ... ends the process
//	  (neither)      ... gets -32601
//	stateless      initialize is refused with -32601
//	no-discover    server/discover gets -32601
//	slow-start     300ms before reading anything
//	pages          tools/list answers with pageResult's pages
//	slow-tool      300ms before answering tools/call
func runScriptedMock() {
	script := map[string]bool{}
	for _, s := range strings.Split(os.Getenv("MHL_MCP_SCRIPT"), ",") {
		script[s] = true
	}
	record := func(s string) {
		f, err := os.OpenFile(os.Getenv("MHL_MCP_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintln(f, s)
			f.Close()
		}
	}
	record("start")
	if script["slow-start"] {
		time.Sleep(300 * time.Millisecond)
	}
	initialized := false
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var req struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
			Params struct {
				Cursor json.RawMessage `json:"cursor"`
			} `json:"params"`
		}
		_ = json.Unmarshal(sc.Bytes(), &req)
		record(req.Method)
		if req.ID == nil {
			continue
		}
		if script["notify"] {
			fmt.Println(`{"jsonrpc":"2.0","method":"notifications/message","params":{"data":"working"}}`)
		}
		refuse := func() {
			mockWriteJSON(Response{JSONRPC: JSONRPCVersion, ID: *req.ID, Error: &RPCError{Code: -32601, Message: "Method not found"}})
		}
		switch {
		case req.Method == "initialize" && script["legacy"]:
			initialized = true
			mockWriteJSON(Response{JSONRPC: JSONRPCVersion, ID: *req.ID, Result: json.RawMessage(`{"protocolVersion":"2025-11-25"}`)})
			continue
		case req.Method == "initialize":
			refuse()
			continue
		case script["legacy"] && !initialized && script["silent"]:
			continue
		case script["legacy"] && !initialized && script["exits"]:
			os.Exit(1)
		case script["legacy"] && !initialized, req.Method == "server/discover" && script["no-discover"]:
			refuse()
			continue
		case req.Method == "tools/call" && script["slow-tool"]:
			time.Sleep(300 * time.Millisecond)
		}
		result, _ := json.Marshal(map[string]any{"handshake": initialized, "token": os.Getenv("MHL_MCP_TOKEN"), "home": os.Getenv("MHL_MCP_INHERITED")})
		if req.Method == "tools/list" && script["pages"] {
			result = json.RawMessage(pageResult(string(req.Params.Cursor)))
		}
		mockWriteJSON(Response{JSONRPC: JSONRPCVersion, ID: *req.ID, Result: result})
	}
	os.Exit(0)
}

func scriptedServer(t *testing.T, script string) (ServerConfig, func() string) {
	t.Helper()
	server := stdioMockServer(t, "script")
	log := filepath.Join(t.TempDir(), "log")
	t.Setenv("MHL_MCP_SCRIPT", script)
	t.Setenv("MHL_MCP_LOG", log)
	return server, func() string {
		b, _ := os.ReadFile(log)
		return strings.Join(strings.Fields(string(b)), " ")
	}
}

var toolRequest = ToolRequest{Method: "tools/call", Params: map[string]any{"name": "x", "arguments": map[string]any{}}}

func rawField(t *testing.T, res Result, name string) any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(res.Raw, &m); err != nil {
		t.Fatalf("result %s: %v", res.Raw, err)
	}
	return m[name]
}

func TestStdioNotificationBeforeEveryResponse(t *testing.T) {
	for _, tc := range []struct {
		script string
		proto  Protocol
	}{
		{"stateless,notify", ProtocolStateless},
		{"stateless,notify", ProtocolAuto},
		{"legacy,notify", ProtocolHandshake2511},
		{"legacy,notify", ProtocolAuto},
	} {
		server, _ := scriptedServer(t, tc.script)
		server.Protocol = tc.proto
		res, err := NewClient().CallTool(context.Background(), server, toolRequest)
		if err != nil {
			t.Errorf("%s %s: %v", tc.script, tc.proto, err)
			continue
		}
		if got, want := rawField(t, res, "handshake"), strings.HasPrefix(tc.script, "legacy"); got != want {
			t.Errorf("%s %s: handshake = %v", tc.script, tc.proto, got)
		}
	}
}

// Each kind of server gets tools/call exactly once, whatever it makes of the
// probe, and the second call goes straight to the revision found.
func TestStdioAutoFindsTheRevision(t *testing.T) {
	const handshake = " start initialize notifications/initialized tools/call"
	const probed = "start server/discover"
	for _, tc := range []struct {
		script, first, second string
		probe                 time.Duration
	}{
		{"stateless", probed + " start tools/call", " start tools/call", 0},
		{"legacy", probed + handshake, handshake, 0},
		{"legacy,exits", probed + handshake, handshake, 0},
		{"legacy,silent", probed + handshake, handshake, 500 * time.Millisecond},
		{"stateless,no-discover", probed + " start initialize start tools/call", probed + " start initialize start tools/call", 0},
	} {
		t.Run(tc.script, func(t *testing.T) {
			server, log := scriptedServer(t, tc.script)
			c := NewClient()
			c.ProbeTimeout = tc.probe
			if _, err := c.CallTool(context.Background(), server, toolRequest); err != nil {
				t.Fatalf("%v (server saw: %s)", err, log())
			}
			first := log()
			if first != tc.first {
				t.Fatalf("first call: %s\nwant        %s", first, tc.first)
			}
			if _, err := c.CallTool(context.Background(), server, toolRequest); err != nil {
				t.Fatal(err)
			}
			if second := " " + strings.TrimSpace(strings.TrimPrefix(log(), first)); second != " "+strings.TrimSpace(tc.second) {
				t.Fatalf("second call: %s\nwant         %s", second, tc.second)
			}
		})
	}
}

// The probe's limit applies neither to the tool nor, for good, to a server that
// is slow to start.
func TestStdioAutoSlowerThanTheProbe(t *testing.T) {
	for _, script := range []string{"stateless,slow-start", "legacy,slow-start"} {
		t.Run(script, func(t *testing.T) {
			server, log := scriptedServer(t, script)
			c := NewClient()
			c.ProbeTimeout = 100 * time.Millisecond
			if _, err := c.CallTool(context.Background(), server, toolRequest); err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(log(), "tools/call"); n != 1 {
				t.Fatalf("tools/call sent %d times: %s", n, log())
			}
		})
	}
}

func TestStdioCallTimeoutDoesNotRepeatTheTool(t *testing.T) {
	server, log := scriptedServer(t, "stateless,slow-tool")
	c := NewClient()
	if _, err := c.CallTool(context.Background(), server, ToolRequest{Method: "server/discover"}); err != nil {
		t.Fatal(err)
	}
	server.Timeout = 150 * time.Millisecond
	_, err := c.CallTool(context.Background(), server, toolRequest)
	if err == nil || !strings.Contains(err.Error(), "the call's limit is 150ms") {
		t.Fatalf("err = %v, want one that names the limit", err)
	}
	if strings.Contains(log(), "initialize") || strings.Count(log(), "tools/call") > 1 {
		t.Fatalf("a timed-out tools/call was retried: %s", log())
	}
}

func TestStdioEnv(t *testing.T) {
	t.Setenv("MHL_MCP_TOKEN", "inherited")
	t.Setenv("MHL_MCP_INHERITED", "yes")
	for _, tc := range []struct {
		script string
		proto  Protocol
	}{{"stateless", ProtocolStateless}, {"stateless", ProtocolAuto}, {"legacy", ProtocolHandshake2511}} {
		server, _ := scriptedServer(t, tc.script)
		server.Protocol = tc.proto
		for _, token := range []string{"one", "two"} {
			server.Env = map[string]string{"MHL_MCP_TOKEN": token}
			res, err := NewClient().CallTool(context.Background(), server, toolRequest)
			if err != nil {
				t.Fatal(err)
			}
			if got := rawField(t, res, "token"); got != token {
				t.Errorf("%s: token = %v, want %s", tc.proto, got, token)
			}
			if got := rawField(t, res, "home"); got != "yes" {
				t.Errorf("%s: the inherited environment is gone: %v", tc.proto, got)
			}
		}
	}
}

// httpServer records the methods it gets; handle answers them.
func httpServer(t *testing.T, handle func(w http.ResponseWriter, id int, method string)) (ServerConfig, func() string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req Request
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		seen = append(seen, req.Method)
		mu.Unlock()
		if strings.HasPrefix(req.Method, "notifications/") {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		handle(w, req.ID, req.Method)
	}))
	t.Cleanup(srv.Close)
	return ServerConfig{Name: "H", Transport: TransportHTTP, URL: srv.URL}, func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(seen, " ")
	}
}

func TestHTTPAutoToolSlowerThanTheProbe(t *testing.T) {
	server, seen := httpServer(t, func(w http.ResponseWriter, id int, method string) {
		if method == "tools/call" {
			time.Sleep(300 * time.Millisecond)
		}
		fmt.Fprintf(w, "data: %s\n\ndata: {\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":{\"tools\":[]}}\n\n", notifyMsg, id)
	})
	c := NewClient()
	c.ProbeTimeout = 100 * time.Millisecond
	for i := 0; i < 2; i++ {
		if _, err := c.CallTool(context.Background(), server, toolRequest); err != nil {
			t.Fatal(err)
		}
	}
	if got := seen(); got != "tools/list tools/call tools/list tools/call" {
		t.Fatalf("requests = %s", got)
	}
}

func TestHTTPAutoSilentHandshakeServer(t *testing.T) {
	var mu sync.Mutex
	initialized := false
	server, seen := httpServer(t, func(w http.ResponseWriter, id int, method string) {
		mu.Lock()
		initialized = initialized || method == "initialize"
		ready := initialized
		mu.Unlock()
		if !ready {
			time.Sleep(300 * time.Millisecond)
			return
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{}}`, id)
	})
	c := NewClient()
	c.ProbeTimeout = 100 * time.Millisecond
	if _, err := c.CallTool(context.Background(), server, toolRequest); err != nil {
		t.Fatal(err)
	}
	if got := seen(); strings.Count(got, "tools/call") != 1 || !strings.HasSuffix(got, "initialize notifications/initialized tools/call") {
		t.Fatalf("requests = %s", got)
	}
}

// A handshake server replaced by a stateless one while mhl runs.
func TestHTTPAutoAsksAgainWhenInitializeIsRefused(t *testing.T) {
	server, seen := httpServer(t, func(w http.ResponseWriter, id int, method string) {
		if method == "initialize" {
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"error":{"code":-32601,"message":"no"}}`, id)
			return
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":[]}}`, id)
	})
	c := NewClient()
	c.learnRevision(server, ProtocolHandshake2511)
	if _, err := c.CallTool(context.Background(), server, toolRequest); err != nil {
		t.Fatal(err)
	}
	if got := seen(); got != "initialize tools/list tools/call" {
		t.Fatalf("requests = %s", got)
	}
}

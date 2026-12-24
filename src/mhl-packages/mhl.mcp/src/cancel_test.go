package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// cancelled is one notifications/cancelled a fake server received.
type cancelled struct {
	Params  map[string]json.RawMessage
	Headers http.Header
}

// blockingServer answers initialize/initialized like a handshake server, and
// tools/list with an empty catalogue; it holds tools/call until the client goes away, and records
// every notifications/cancelled. started is closed once tools/call arrives.
func blockingServer(t *testing.T) (srv *httptest.Server, started <-chan struct{}, got func() []cancelled) {
	t.Helper()
	var (
		mu    sync.Mutex
		seen  []cancelled
		once  sync.Once
		start = make(chan struct{})
	)
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			ID     int                        `json:"id"`
			Method string                     `json:"method"`
			Params map[string]json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(body, &req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "s-1")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-06-18","serverInfo":{"name":"slow"}}}`, req.ID)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list": // the x-mcp-header probe before an http call
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":[]}}`, req.ID)
		case "notifications/cancelled":
			mu.Lock()
			seen = append(seen, cancelled{Params: req.Params, Headers: r.Header.Clone()})
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			once.Do(func() { close(start) })
			<-r.Context().Done() // the client hung up
		default:
			http.Error(w, "unexpected "+req.Method, http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, start, func() []cancelled {
		mu.Lock()
		defer mu.Unlock()
		return append([]cancelled(nil), seen...)
	}
}

// waitFor polls got until it returns n entries or 5s pass.
func waitFor(t *testing.T, got func() []cancelled, n int) []cancelled {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if c := got(); len(c) >= n || time.Now().After(deadline) {
			return c
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func rawString(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// A cancelled stateless HTTP call tells the server so: on Streamable HTTP a
// dropped connection is not a cancellation.
func TestHTTPStatelessCancelNotifiesTheServer(t *testing.T) {
	srv, started, got := blockingServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()

	server := ServerConfig{Name: "Slow", Transport: TransportHTTP, URL: srv.URL, Protocol: ProtocolStateless,
		Headers: map[string]string{"Authorization": "Bearer tok"}}
	_, err := NewClient().CallTool(ctx, server, ToolRequest{Method: "tools/call", Params: map[string]any{"name": "slow"}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}

	c := waitFor(t, got, 1)
	if len(c) != 1 {
		t.Fatalf("notifications/cancelled received %d times, want 1", len(c))
	}
	n := c[0]
	if string(n.Params["requestId"]) != "1" || rawString(n.Params["reason"]) != "cancelled by the caller" {
		t.Fatalf("params = %v", n.Params)
	}
	if _, ok := n.Params["_meta"]; !ok {
		t.Error("a stateless notification must restate params._meta")
	}
	for k, want := range map[string]string{
		"Authorization":        "Bearer tok",
		"Mcp-Method":           "notifications/cancelled",
		"MCP-Protocol-Version": SpecVersion,
	} {
		if got := n.Headers.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

// In the handshake form the notification names the real call (id 2, never
// initialize) and carries the session and the negotiated revision.
func TestHTTPHandshakeCancelNotifiesWithTheSession(t *testing.T) {
	srv, started, got := blockingServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()

	server := ServerConfig{Name: "Slow", Transport: TransportHTTP, URL: srv.URL, Protocol: ProtocolHandshake2511}
	if _, err := NewClient().CallTool(ctx, server, ToolRequest{Method: "tools/call", Params: map[string]any{"name": "slow"}}); err == nil {
		t.Fatal("a cancelled call succeeded")
	}

	c := waitFor(t, got, 1)
	if len(c) != 1 {
		t.Fatalf("notifications/cancelled received %d times, want 1", len(c))
	}
	n := c[0]
	if string(n.Params["requestId"]) != "2" {
		t.Errorf("requestId = %s, want 2 (the call, not initialize)", n.Params["requestId"])
	}
	if _, ok := n.Params["_meta"]; ok {
		t.Error("a handshake notification carries no _meta")
	}
	if n.Headers.Get("Mcp-Session-Id") != "s-1" || n.Headers.Get("MCP-Protocol-Version") != "2025-06-18" {
		t.Errorf("headers = %v", n.Headers)
	}
	if n.Headers.Get("Mcp-Method") != "" {
		t.Error("Mcp-Method is a 2026-07-28 header; the handshake form leaves it out")
	}
}

func TestHTTPTimeoutNotifiesWithTimedOut(t *testing.T) {
	srv, _, got := blockingServer(t)
	cl := NewClient()
	cl.Timeout = 50 * time.Millisecond
	server := ServerConfig{Name: "Slow", Transport: TransportHTTP, URL: srv.URL, Protocol: ProtocolStateless}
	if _, err := cl.CallTool(context.Background(), server, ToolRequest{Method: "tools/call", Params: map[string]any{"name": "slow"}}); err == nil {
		t.Fatal("a timed-out call succeeded")
	}
	c := waitFor(t, got, 1)
	if len(c) != 1 || rawString(c[0].Params["reason"]) != "timed out" {
		t.Fatalf("notifications = %v", c)
	}
}

// A completed call sends no notification.
func TestHTTPCompletedCallDoesNotNotify(t *testing.T) {
	var methods []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		methods = append(methods, req.Method)
		mu.Unlock()
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`)
	}))
	defer srv.Close()
	server := ServerConfig{Name: "Fast", Transport: TransportHTTP, URL: srv.URL}
	if _, err := NewClient().CallTool(context.Background(), server, ToolRequest{Method: "tools/call", Params: map[string]any{"name": "x"}}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(methods) != 2 || methods[0] != "tools/list" || methods[1] != "tools/call" {
		t.Fatalf("methods = %v", methods)
	}
}

// Cancelling a stdio call stops its server process at once, instead of after
// the call's timeout.
func TestStdioCancelStopsTheProcess(t *testing.T) {
	for _, proto := range []Protocol{ProtocolStateless, ProtocolHandshake2511, ProtocolAuto} {
		t.Run(string(proto), func(t *testing.T) {
			server := stdioMockServer(t, "initialize-hang") // reads a line, then sleeps 30s
			server.Protocol = proto
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(100*time.Millisecond, cancel)
			start := time.Now()
			_, err := NewClient().CallTool(ctx, server, ToolRequest{Method: "tools/call", Params: map[string]any{"name": "x"}})
			if err == nil {
				t.Fatal("a cancelled call succeeded")
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Fatalf("cancel took %s", elapsed)
			}
		})
	}
}

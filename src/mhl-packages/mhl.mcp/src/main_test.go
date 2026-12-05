package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// reply is one line serve wrote, decoded.
type reply struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  map[string]any  `json:"error"`
}

// host drives serve the way the runtime does: lines in, lines out.
type host struct {
	t       *testing.T
	in      *io.PipeWriter
	replies chan reply
	done    chan struct{}
}

func startHost(t *testing.T) *host {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	h := &host{t: t, in: inW, replies: make(chan reply, 16), done: make(chan struct{})}
	go func() {
		serve(inR, outW, NewClient())
		outW.Close()
		close(h.done)
	}()
	go func() {
		dec := json.NewDecoder(outR)
		for {
			var r reply
			if err := dec.Decode(&r); err != nil {
				close(h.replies)
				return
			}
			h.replies <- r
		}
	}()
	t.Cleanup(func() {
		inW.Close()
		select {
		case <-h.done:
		case <-time.After(5 * time.Second):
			t.Error("serve did not return after stdin closed")
		}
	})
	return h
}

func (h *host) send(format string, args ...any) {
	h.t.Helper()
	if _, err := fmt.Fprintf(h.in, format+"\n", args...); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) recv() reply {
	h.t.Helper()
	select {
	case r, ok := <-h.replies:
		if !ok {
			h.t.Fatal("serve closed its output")
		}
		return r
	case <-time.After(5 * time.Second):
		h.t.Fatal("no reply within 5s")
	}
	return reply{}
}

// call sends a `call` for `extension mcp A { transport: "http", url: <url>, props... }`.
func (h *host) call(id int, url, operation string, args string, props string) {
	h.t.Helper()
	h.send(`{"id":%d,"method":"call","params":{"declaration":{"kind":"mcp","name":"A","props":[{"name":"transport","value":"http"},{"name":"url","value":%q}%s]},"operation":%q,"args":%s}}`,
		id, url, props, operation, args)
}

// The handshake advertises "cancel", and the host's version becomes the
// clientInfo.version servers see, as under the built-in.
func TestInitializeAdvertisesCancelAndTakesTheHostVersion(t *testing.T) {
	prev := ClientVersion
	t.Cleanup(func() { ClientVersion = prev })

	var gotClientVersion string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Params struct {
				Meta struct {
					ClientInfo ClientInfo `json:"io.modelcontextprotocol/clientInfo"`
				} `json:"_meta"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotClientVersion = req.Params.Meta.ClientInfo.Version
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`)
	}))
	defer srv.Close()

	h := startHost(t)
	h.send(`{"id":1,"method":"initialize","params":{"api_version":"1","host":"mhl","host_version":"v9.9.9"}}`)
	r := h.recv()
	var res struct {
		APIVersion   string            `json:"api_version"`
		Extension    map[string]string `json:"extension"`
		Capabilities []string          `json:"capabilities"`
	}
	if err := json.Unmarshal(r.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.APIVersion != "1" || res.Extension["id"] != "mhl.mcp" || res.Extension["version"] != extVersion {
		t.Fatalf("initialize = %s", r.Result)
	}
	if len(res.Capabilities) != 1 || res.Capabilities[0] != "cancel" {
		t.Fatalf("capabilities = %v", res.Capabilities)
	}

	h.call(2, srv.URL, "list_tools", `[]`, "")
	if r := h.recv(); r.Error != nil {
		t.Fatalf("list_tools: %v", r.Error)
	}
	if gotClientVersion != "v9.9.9" {
		t.Fatalf("clientInfo.version = %q, want the host's v9.9.9", gotClientVersion)
	}
}

func TestCallRoundTrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "mhl-mcp/") {
			t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
		}
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "tools/list" { // the x-mcp-header probe
			io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`)
			return
		}
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"total_count":2}}`)
	}))
	defer srv.Close()

	h := startHost(t)
	h.call(2, srv.URL, "call", `["search", {"q": "mhl"}]`, `,{"name":"headers","value":{"Authorization":"Bearer tok"}}`)
	r := h.recv()
	if r.Error != nil {
		t.Fatalf("error = %v", r.Error)
	}
	var obj map[string]any
	_ = json.Unmarshal(r.Result, &obj)
	if string(r.ID) != "2" || obj["total_count"] != 2.0 {
		t.Fatalf("reply = %s %s", r.ID, r.Result)
	}
}

// An error reply carries no code, so the host shows it as "A.call: <message>".
func TestErrorReplyIsMessageOnly(t *testing.T) {
	h := startHost(t)
	h.call(3, "http://127.0.0.1:1", "call", `[]`, "")
	r := h.recv()
	if r.Error == nil || r.Error["message"] != "requires a string tool name as its first argument" {
		t.Fatalf("error = %v", r.Error)
	}
	if _, ok := r.Error["code"]; ok {
		t.Fatalf("error has a code: %v", r.Error)
	}

	h.send(`{"id":4,"method":"describe"}`)
	if r := h.recv(); r.Error == nil || !strings.Contains(r.Error["message"].(string), "unknown method") {
		t.Fatalf("unknown method reply = %+v", r)
	}
}

// Calls run concurrently, and the host's `$/cancel {id}` ends the one it
// names — which, over HTTP, the MCP server hears as notifications/cancelled.
func TestHostCancelReachesTheServer(t *testing.T) {
	slow, started, got := blockingServer(t)
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`)
	}))
	defer fast.Close()

	h := startHost(t)
	h.call(5, slow.URL, "call", `["slow"]`, `,{"name":"protocol","value":"2026-07-28"}`)
	<-started
	h.call(6, fast.URL, "list_tools", `[]`, "")
	if r := h.recv(); string(r.ID) != "6" || r.Error != nil {
		t.Fatalf("list_tools did not answer while call was blocked: %+v", r)
	}

	h.send(`{"method":"$/cancel","params":{"id":5}}`)
	r := h.recv()
	if string(r.ID) != "5" || r.Error == nil || !strings.Contains(r.Error["message"].(string), "context canceled") {
		t.Fatalf("cancelled call = %+v", r)
	}
	if c := waitFor(t, got, 1); len(c) != 1 || string(c[0].Params["requestId"]) != "1" {
		t.Fatalf("the server got %v, want one notifications/cancelled for request 1", c)
	}
}

func TestShutdownStopsCallsInFlight(t *testing.T) {
	slow, started, _ := blockingServer(t)
	h := startHost(t)
	h.call(7, slow.URL, "call", `["slow"]`, `,{"name":"protocol","value":"2026-07-28"}`)
	<-started
	h.send(`{"method":"shutdown"}`)
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return after shutdown with a call in flight")
	}
}

func TestOversizedReplyBecomesAnError(t *testing.T) {
	big := strings.Repeat("x", maxLine)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":"`+big+`"}}`)
	}))
	defer srv.Close()

	h := startHost(t)
	h.call(8, srv.URL, "list_tools", `[]`, "")
	r := h.recv()
	if r.Error == nil || !strings.Contains(r.Error["message"].(string), "an extension reply carries at most") {
		t.Fatalf("oversized reply = %v", r.Error)
	}
}

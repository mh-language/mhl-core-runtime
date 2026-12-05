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
		serve(inR, outW, newClient(nil))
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

// call sends a `call` for `extension a2a A { url: <url>, props... }`.
func (h *host) call(id int, url, operation string, args string, props string) {
	h.t.Helper()
	h.send(`{"id":%d,"method":"call","params":{"declaration":{"kind":"a2a","name":"A","props":[{"name":"url","value":%q}%s]},"operation":%q,"args":%s}}`,
		id, url, props, operation, args)
}

func TestInitializeAdvertisesCancel(t *testing.T) {
	h := startHost(t)
	h.send(`{"id":1,"method":"initialize","params":{"api_version":"1"}}`)
	r := h.recv()
	var res struct {
		APIVersion   string            `json:"api_version"`
		Extension    map[string]string `json:"extension"`
		Capabilities []string          `json:"capabilities"`
	}
	if err := json.Unmarshal(r.Result, &res); err != nil {
		t.Fatal(err)
	}
	if string(r.ID) != "1" || res.APIVersion != "1" || res.Extension["id"] != "mhl.a2a" || res.Extension["version"] != extVersion {
		t.Fatalf("initialize = %s", r.Result)
	}
	if len(res.Capabilities) != 1 || res.Capabilities[0] != "cancel" {
		t.Fatalf("capabilities = %v", res.Capabilities)
	}
}

func TestCallRoundTrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		writeResult(w, `{"kind":"message","role":"agent","messageId":"m1","parts":[{"kind":"text","text":"bonjour"}]}`)
	}))
	defer srv.Close()

	h := startHost(t)
	h.call(2, srv.URL, "send", `["hello"]`, `,{"name":"headers","value":{"Authorization":"Bearer tok"}}`)
	r := h.recv()
	if r.Error != nil {
		t.Fatalf("error = %v", r.Error)
	}
	var obj map[string]any
	_ = json.Unmarshal(r.Result, &obj)
	if string(r.ID) != "2" || obj["kind"] != "message" || obj["text"] != "bonjour" {
		t.Fatalf("reply = %s %s", r.ID, r.Result)
	}
}

// An error reply carries no code, so the host shows it as "A.send: <message>".
func TestErrorReplyIsMessageOnly(t *testing.T) {
	h := startHost(t)
	h.call(3, "http://127.0.0.1:1", "send", `[]`, "")
	r := h.recv()
	if r.Error == nil || r.Error["message"] != "requires a non-empty string message as its first argument" {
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

// Calls run concurrently, and `$/cancel {id}` stops the one it names.
func TestCancelStopsTheNamedCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			io.WriteString(w, `{"name":"card"}`)
			return
		}
		writeResult(w, `{"kind":"task","id":"t1","status":{"state":"working"}}`)
	}))
	defer srv.Close()

	h := startHost(t)
	hour := fmt.Sprintf(`,{"name":"poll_interval","value":%d}`, int64(time.Hour))
	h.call(5, srv.URL, "send", `["forever"]`, hour)
	h.call(6, srv.URL, "agent_card", `[]`, "")
	if r := h.recv(); string(r.ID) != "6" || r.Error != nil {
		t.Fatalf("agent_card did not answer while send was polling: %+v", r)
	}

	h.send(`{"method":"$/cancel","params":{"id":5}}`)
	r := h.recv()
	if string(r.ID) != "5" || r.Error == nil || !strings.Contains(r.Error["message"].(string), "context canceled") {
		t.Fatalf("cancelled send = %+v", r)
	}
}

func TestShutdownStopsCallsInFlight(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeResult(w, `{"kind":"task","id":"t1","status":{"state":"working"}}`)
	}))
	defer srv.Close()

	h := startHost(t)
	h.call(7, srv.URL, "send", `["forever"]`, fmt.Sprintf(`,{"name":"poll_interval","value":%d}`, int64(time.Hour)))
	time.Sleep(20 * time.Millisecond) // let message/send land
	h.send(`{"method":"shutdown"}`)
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return after shutdown with a call polling")
	}
}

func TestOversizedReplyBecomesAnError(t *testing.T) {
	big := strings.Repeat("x", maxLine)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"name":"`+big+`"}`)
	}))
	defer srv.Close()

	h := startHost(t)
	h.call(8, srv.URL, "agent_card", `[]`, "")
	r := h.recv()
	if r.Error == nil || !strings.Contains(r.Error["message"].(string), "an extension reply carries at most") {
		t.Fatalf("oversized reply = %v", r.Error)
	}
}

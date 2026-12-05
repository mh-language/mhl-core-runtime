package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func decodeRPC(t *testing.T, r *http.Request) rpcRequest {
	t.Helper()
	body, _ := io.ReadAll(r.Body)
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		t.Errorf("server: bad JSON-RPC request: %v", err)
	}
	return req
}

func writeResult(w http.ResponseWriter, result string) {
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":`+result+`}`)
}

func TestSendAndWaitReturnsMessageResult(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := decodeRPC(t, r).Method; got != "message/send" {
			t.Errorf("method = %q, want message/send", got)
		}
		writeResult(w, `{"kind":"message","role":"agent","messageId":"m1","parts":[{"kind":"text","text":"bonjour"}]}`)
	}))
	defer srv.Close()

	raw, err := newClient(nil).sendAndWait(context.Background(), config{Name: "T", URL: srv.URL}, map[string]any{"message": "hi"})
	if err != nil {
		t.Fatalf("sendAndWait: %v", err)
	}
	if kind, _, _ := inspect(raw); kind != "message" {
		t.Fatalf("kind = %q, want message", kind)
	}
}

func TestSendAndWaitPollsTaskToTerminal(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := decodeRPC(t, r)
		calls++
		switch req.Method {
		case "message/send":
			writeResult(w, `{"kind":"task","id":"t1","status":{"state":"working"}}`)
		case "tasks/get":
			if calls < 3 {
				writeResult(w, `{"kind":"task","id":"t1","status":{"state":"working"}}`)
				return
			}
			writeResult(w, `{"kind":"task","id":"t1","status":{"state":"completed"},"artifacts":[{"parts":[{"kind":"text","text":"done"}]}]}`)
		default:
			t.Errorf("unexpected method %q", req.Method)
		}
	}))
	defer srv.Close()

	cfg := config{Name: "T", URL: srv.URL, PollInterval: 5 * time.Millisecond, PollTimeout: 2 * time.Second}
	raw, err := newClient(nil).sendAndWait(context.Background(), cfg, map[string]any{"message": "hi"})
	if err != nil {
		t.Fatalf("sendAndWait: %v", err)
	}
	if _, state, id := inspect(raw); state != "completed" || id != "t1" {
		t.Fatalf("state=%q id=%q, want completed/t1", state, id)
	}
}

func TestSendAndWaitTimesOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeResult(w, `{"kind":"task","id":"t1","status":{"state":"working"}}`)
	}))
	defer srv.Close()

	cfg := config{Name: "T", URL: srv.URL, PollInterval: 5 * time.Millisecond, PollTimeout: 30 * time.Millisecond}
	_, err := newClient(nil).sendAndWait(context.Background(), cfg, map[string]any{"message": "hi"})
	if err == nil || !strings.Contains(err.Error(), "terminal state") {
		t.Fatalf("expected a poll timeout error, got %v", err)
	}
}

// The built-in polled with time.Sleep and could not be interrupted; here a
// cancelled context stops the poll at once.
func TestSendAndWaitStopsPollingWhenCancelled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeResult(w, `{"kind":"task","id":"t1","status":{"state":"working"}}`)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	cfg := config{Name: "T", URL: srv.URL, PollInterval: time.Hour, PollTimeout: time.Hour}
	start := time.Now()
	_, err := newClient(nil).sendAndWait(ctx, cfg, map[string]any{"message": "hi"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("cancel took %s", elapsed)
	}
}

func TestRPCErrorSurfacesTyped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"error":{"code":-32001,"message":"Task not found"}}`)
	}))
	defer srv.Close()

	_, err := newClient(nil).getTask(context.Background(), config{Name: "T", URL: srv.URL}, "missing", 0)
	var aerr *a2aError
	if !errors.As(err, &aerr) {
		t.Fatalf("error = %v, want *a2aError", err)
	}
	if aerr.Code != -32001 || aerr.Method != "tasks/get" {
		t.Fatalf("a2aError = %+v", aerr)
	}
	want := `a2a: call "tasks/get" to agent "T" failed: Task not found (code -32001)`
	if err.Error() != want {
		t.Fatalf("error text = %q, want the built-in's %q", err.Error(), want)
	}
}

func TestHTTPErrorCarriesStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusUnauthorized)
	}))
	defer srv.Close()

	_, err := newClient(nil).getTask(context.Background(), config{Name: "T", URL: srv.URL}, "t", 0)
	if err == nil || !strings.Contains(err.Error(), "HTTP 401 Unauthorized (code 401)") {
		t.Fatalf("err = %v", err)
	}
}

func TestGetTaskSendsHistoryLength(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := decodeRPC(t, r)
		var params map[string]any
		_ = json.Unmarshal(req.Params, &params)
		if params["id"] != "t1" || params["historyLength"] != float64(3) {
			t.Errorf("params = %v", params)
		}
		writeResult(w, `{"kind":"task","id":"t1","status":{"state":"completed"}}`)
	}))
	defer srv.Close()

	if _, err := newClient(nil).getTask(context.Background(), config{Name: "T", URL: srv.URL}, "t1", 3); err != nil {
		t.Fatal(err)
	}
}

func TestCancelTask(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := decodeRPC(t, r).Method; got != "tasks/cancel" {
			t.Errorf("method = %q, want tasks/cancel", got)
		}
		writeResult(w, `{"kind":"task","id":"t1","status":{"state":"canceled"}}`)
	}))
	defer srv.Close()

	raw, err := newClient(nil).cancelTask(context.Background(), config{Name: "T", URL: srv.URL}, "t1")
	if err != nil {
		t.Fatalf("cancelTask: %v", err)
	}
	if _, state, _ := inspect(raw); state != "canceled" {
		t.Fatalf("state = %q, want canceled", state)
	}
}

func TestAgentCardFetchesWellKnownPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/.well-known/agent-card.json" || r.URL.RawQuery != "" {
			t.Errorf("request = %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("missing auth header")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"name":"Translator","capabilities":{"streaming":false}}`)
	}))
	defer srv.Close()

	cfg := config{Name: "T", URL: srv.URL + "/a2a?x=1", Headers: map[string]string{"Authorization": "Bearer tok"}}
	raw, err := newClient(nil).agentCard(context.Background(), cfg)
	if err != nil {
		t.Fatalf("agentCard: %v", err)
	}
	var card struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &card); err != nil || card.Name != "Translator" {
		t.Fatalf("card = %s err = %v", raw, err)
	}
}

func TestUserAgentNamesThePackageUnlessOverridden(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("User-Agent"))
		writeResult(w, `{"kind":"task","id":"t1","status":{"state":"completed"}}`)
	}))
	defer srv.Close()

	cl := newClient(nil)
	if _, err := cl.getTask(context.Background(), config{Name: "T", URL: srv.URL}, "t1", 0); err != nil {
		t.Fatal(err)
	}
	custom := config{Name: "T", URL: srv.URL, Headers: map[string]string{"User-Agent": "mine/1"}}
	if _, err := cl.getTask(context.Background(), custom, "t1", 0); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "mhl-a2a/"+extVersion || got[1] != "mine/1" {
		t.Fatalf("User-Agent = %q", got)
	}
}

func TestNoURLConfigured(t *testing.T) {
	_, err := newClient(nil).getTask(context.Background(), config{Name: "T"}, "t", 0)
	if err == nil || !strings.Contains(err.Error(), "no url configured") {
		t.Fatalf("err = %v", err)
	}
}

package main

// The deadline of each HTTP request: the declaration's timeout:, a call's
// own timeout:, and the 60 s default (mhl.a2a 1.2.0).

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// hangingServer accepts every request and never answers it. Its handlers
// are released when the test ends (cleanups run last-registered first, so
// stop closes before srv.Close waits on them).
func hangingServer(t *testing.T) *httptest.Server {
	t.Helper()
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(stop) })
	return srv
}

// callWith runs op against a declaration with props (url filled in) and the
// named arguments, under a 10 s guard so a missed deadline fails the test
// instead of waiting the 60 s default.
func callWith(t *testing.T, url, op string, props, named map[string]any, args ...any) (any, time.Duration, error) {
	t.Helper()
	all := map[string]any{"url": url, "poll_interval": "5ms"}
	for k, v := range props {
		all[k] = v
	}
	p := declared(t, "Hang", all, op, args...)
	p.NamedArgs = named
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	got, err := operation(ctx, newClient(nil), p)
	return got, time.Since(start), err
}

func TestDeclarationTimeoutBoundsEachRequest(t *testing.T) {
	srv := hangingServer(t)
	for _, timeout := range []any{float64(100 * time.Millisecond), "100ms"} {
		got, took, err := callWith(t, srv.URL, "send", map[string]any{"timeout": timeout},
			map[string]any{"skill": "Wait", "wait": false, "on_error": "result"})
		if err != nil {
			t.Fatalf("timeout %#v: %v", timeout, err)
		}
		r := got.(map[string]any)
		if r["kind"] != "error" || r["reason"] != "transport" || r["code"] != 0 {
			t.Fatalf("timeout %#v: result = %v", timeout, r)
		}
		if took > 3*time.Second {
			t.Fatalf("timeout %#v: took %s", timeout, took)
		}
	}
}

func TestTimeoutAppliesToEveryOperation(t *testing.T) {
	srv := hangingServer(t)
	for _, c := range []struct {
		op   string
		args []any
	}{{"send", []any{"hi"}}, {"get_task", []any{"t1"}}, {"cancel", []any{"t1"}}, {"agent_card", nil}} {
		_, took, err := callWith(t, srv.URL, c.op, map[string]any{"timeout": "100ms"}, nil, c.args...)
		if err == nil || !strings.Contains(err.Error(), "deadline exceeded") || took > 3*time.Second {
			t.Errorf("%s: %v after %s, want a deadline error within 3s", c.op, err, took)
		}
	}
}

func TestCallTimeoutOverridesTheDeclaration(t *testing.T) {
	srv := hangingServer(t)
	_, took, err := callWith(t, srv.URL, "get_task", map[string]any{"timeout": "30s"},
		map[string]any{"timeout": float64(100 * time.Millisecond)}, "t1")
	if err == nil || took > 3*time.Second {
		t.Fatalf("%v after %s, want the call's 100ms deadline", err, took)
	}
	// 0 (or a blank string) keeps the declaration's deadline.
	_, took, err = callWith(t, srv.URL, "get_task", map[string]any{"timeout": "100ms"},
		map[string]any{"timeout": ""}, "t1")
	if err == nil || took > 3*time.Second {
		t.Fatalf("blank: %v after %s, want the declaration's 100ms deadline", err, took)
	}
}

func TestCallTimeoutMistakeRaises(t *testing.T) {
	srv := hangingServer(t)
	_, _, err := callWith(t, srv.URL, "send", nil,
		map[string]any{"timeout": "soon", "on_error": "result"}, "hi")
	if err == nil || !strings.Contains(err.Error(), `timeout: "soon" is not a duration`) {
		t.Fatalf("err = %v", err)
	}
}

// A waiting send outlives its timeout: the deadline bounds each request
// (message/send, then every tasks/get), while poll_timeout bounds the wait.
// With a timeout it does not ask the agent to hold message/send until the
// task ends (blocking), which would outlast the deadline.
func TestTimeoutIsPerRequestNotPerWait(t *testing.T) {
	var polls atomic.Int32
	var blocking atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := decodeRPC(t, r)
		if req.Method == "message/send" {
			var params struct {
				Configuration struct {
					Blocking bool `json:"blocking"`
				} `json:"configuration"`
			}
			_ = json.Unmarshal(req.Params, &params)
			blocking.Store(params.Configuration.Blocking)
		}
		time.Sleep(20 * time.Millisecond) // each answer well inside the deadline
		w.Header().Set("Content-Type", "application/json")
		state := "working"
		if req.Method == "tasks/get" && polls.Add(1) >= 8 {
			state = "completed"
		}
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"kind":"task","id":"t1","status":{"state":"`+state+`"}}}`)
	}))
	t.Cleanup(srv.Close)

	got, took, err := callWith(t, srv.URL, "send", map[string]any{"timeout": "100ms", "poll_timeout": "5s"}, nil, "hi")
	if err != nil {
		t.Fatal(err)
	}
	if state := got.(map[string]any)["state"]; state != "completed" {
		t.Fatalf("state = %v", state)
	}
	if took < 100*time.Millisecond {
		t.Fatalf("the wait took %s; the test needs it longer than the 100ms deadline", took)
	}
	if blocking.Load() != false {
		t.Fatalf("message/send asked blocking = %v, want false with a timeout", blocking.Load())
	}
}

// Without a timeout a waiting send still asks the agent to block, as before.
func TestWaitingSendBlocksWithoutTimeout(t *testing.T) {
	rec, srv := newRecorder(t, map[string]string{"message/send": completedWithData})
	for _, c := range []struct {
		props map[string]any
		named map[string]any
		want  bool
	}{
		{nil, nil, true},
		{map[string]any{"timeout": "5s"}, nil, false},
		{nil, map[string]any{"timeout": "5s"}, false},
		{map[string]any{"timeout": "5s"}, map[string]any{"wait": false}, false},
	} {
		if _, _, err := callWith(t, srv.URL, "send", c.props, c.named, "hi"); err != nil {
			t.Fatal(err)
		}
		sent := rec.calls("message/send")
		got := sent[len(sent)-1]["configuration"].(map[string]any)["blocking"]
		if got != c.want {
			t.Errorf("props %v, named %v: blocking = %v, want %v", c.props, c.named, got, c.want)
		}
	}
}

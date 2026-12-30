package a2aserver

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const napWorkflow = `
workflow Nap {
    input secs: string
    step S { cmd.exec("sleep ${secs}") }
}
`

// startServer runs ServeConfig on a loopback port and returns its URL, the
// function that begins shutdown, and the channel ServeConfig's error lands on.
func startServer(t *testing.T, cfg Config) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nap.mh"), []byte(napWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- ServeConfig(ctx, addr, dir, cfg, io.Discard) }()
	url := "http://" + addr
	waitFor(t, "server ready", func() bool { code, _ := get(url + "/readyz"); return code == 200 })
	return url, cancel, done
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func get(url string) (int, string) {
	resp, err := http.Get(url)
	if err != nil {
		return 0, ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

type rpcReply struct {
	Result struct {
		ID     string `json:"id"`
		Status struct {
			State string `json:"state"`
		} `json:"status"`
	} `json:"result"`
	Error *rpcErr `json:"error"`
}

func call(t *testing.T, url, principal, method, params string) (int, rpcReply) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url+"/", strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":`+params+`}`))
	req.Header.Set("Authorization", "Bearer t")
	if principal != "" {
		req.Header.Set("X-Who", principal)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	defer resp.Body.Close()
	var out rpcReply
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("%s: decode: %v", method, err)
	}
	return resp.StatusCode, out
}

func nap(secs string) string {
	return `{"message":{"metadata":{"skill":"Nap","input":{"secs":"` + secs + `"}}}}`
}

func waitStopped(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeConfig: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("server did not stop")
	}
}

func TestOpsEndpoints(t *testing.T) {
	url, _, _ := startServer(t, Config{Token: "t"})
	for path, want := range map[string]string{
		"/healthz": "ok\n", "/readyz": "ready\n", "/metrics": "mhl_serve_a2a_tasks_active 0\n",
	} {
		if code, body := get(url + path); code != 200 || !strings.Contains(body, want) {
			t.Errorf("GET %s = %d %q, want 200 with %q", path, code, body, want)
		}
	}
	resp, err := http.Post(url+"/healthz", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /healthz = %d, want 405", resp.StatusCode)
	}
}

// A drain lets the running task finish, refuses a new one, flips readiness
// but not liveness, and keeps tasks/get answering.
func TestDrainLetsTasksFinish(t *testing.T) {
	url, stop, done := startServer(t, Config{Token: "t", DrainTimeout: 30 * time.Second})
	_, sent := call(t, url, "", "message/send", nap("2"))
	stop()
	waitFor(t, "readiness to flip", func() bool { code, _ := get(url + "/readyz"); return code == 503 })
	if code, _ := get(url + "/healthz"); code != 200 {
		t.Errorf("/healthz while draining = %d, want 200", code)
	}
	if code, r := call(t, url, "", "message/send", nap("0")); code != 503 || r.Error == nil {
		t.Errorf("message/send while draining = %d %+v, want 503 and an error", code, r)
	}
	if _, r := call(t, url, "", "tasks/get", `{"id":"`+sent.Result.ID+`"}`); r.Result.Status.State != "working" {
		t.Errorf("task while draining = %+v, want working", r)
	}
	waitStopped(t, done)
}

func TestDrainOutcomes(t *testing.T) {
	for _, c := range []struct {
		name, secs, outcome string
		timeout             time.Duration
	}{
		{"finishes within the timeout", "0.3", "completed", 30 * time.Second},
		{"canceled at the deadline", "30", "canceled", 200 * time.Millisecond},
		{"canceled at once without a timeout", "30", "canceled", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "nap.mh"), []byte(napWorkflow), 0o644); err != nil {
				t.Fatal(err)
			}
			h, s, err := build(dir, "http://test/", io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			srv := &http.Server{Handler: h}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			go srv.Serve(ln)
			defer srv.Close()
			_, r := call(t, "http://"+ln.Addr().String(), "", "message/send", nap(c.secs))
			start := time.Now()
			s.drain(c.timeout)
			if took := time.Since(start); took > 4*time.Second {
				t.Errorf("drain took %s", took)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if got := s.tasks[r.Result.ID].state; got != c.outcome || s.active != 0 || s.outcomes[c.outcome] != 1 {
				t.Errorf("state %q active %d outcomes %v, want one %s", got, s.active, s.outcomes, c.outcome)
			}
		})
	}
}

func TestTaskBelongsToItsPrincipal(t *testing.T) {
	url, _, _ := startServer(t, Config{Token: "t", PrincipalHeader: "X-Who"})
	_, sent := call(t, url, "ana", "message/send", nap("30"))
	id := `{"id":"` + sent.Result.ID + `"}`
	_, unknown := call(t, url, "bia", "tasks/get", `{"id":"nope"}`)
	for _, who := range []string{"bia", ""} {
		for _, method := range []string{"tasks/get", "tasks/cancel"} {
			_, r := call(t, url, who, method, id)
			if r.Error == nil || r.Error.Code != unknown.Error.Code {
				t.Errorf("%s as %q = %+v, want the unknown-task error", method, who, r)
			}
		}
	}
	if _, r := call(t, url, "ana", "tasks/get", id); r.Error != nil || r.Result.Status.State == "canceled" {
		t.Errorf("the owner's tasks/get = %+v", r)
	}
	if _, r := call(t, url, "ana", "tasks/cancel", id); r.Result.Status.State != "canceled" {
		t.Errorf("the owner's tasks/cancel = %+v", r)
	}
}

func TestPublicURL(t *testing.T) {
	url, _, _ := startServer(t, Config{PublicURL: "https://agents.example.com/mhl"})
	_, body := get(url + "/.well-known/agent-card.json")
	var card struct{ URL string }
	if err := json.Unmarshal([]byte(body), &card); err != nil || card.URL != "https://agents.example.com/mhl" {
		t.Errorf("card url = %q (%v)", card.URL, err)
	}
	for _, bad := range []string{"agents.example.com", "ftp://x/", "http://", "http://:80/", "/a2a"} {
		if err := ServeConfig(context.Background(), "127.0.0.1:0", t.TempDir(), Config{PublicURL: bad}, io.Discard); err == nil || !strings.Contains(err.Error(), "public URL") {
			t.Errorf("PublicURL %q: err = %v", bad, err)
		}
	}
}

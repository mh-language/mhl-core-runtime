// mhl-a2a is the official `a2a`-kind mhl extension: a client for remote agents
// that speak the Agent2Agent (A2A) protocol, revision 0.2.x, over JSON-RPC 2.0.
// It replaces the client built into the runtime (same id, mhl.a2a, so a locked
// or bundled copy takes precedence over it) with the same declaration surface
// and results:
//
//	extension a2a Translator {
//	    url: "https://agents.example.com/a2a"
//	    headers: { "Authorization": "Bearer " + env("A2A_TOKEN") }
//	    timeout: 60s          // default: the deadline of each HTTP request
//	    poll_interval: 1s     // default
//	    poll_timeout: 120s    // default
//	}
//
//	var r = Translator.send("Translate 'hello' to French")   // {kind, state, text, ...}
//
// The wire contract with the host is the extension protocol (API "1"):
// newline-delimited JSON-RPC on stdin/stdout. Calls run concurrently; the
// "cancel" capability is advertised, so the host's `$/cancel {id}` — sent when
// the call's run is cancelled or a step times out — stops that call's request
// or tasks/get polling.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
)

const (
	extID      = "mhl.a2a"
	extVersion = "1.2.0"
	apiVersion = "1"

	// maxLine is the longest line the host reads from an extension (8 MiB,
	// newline included). A reply that would not fit is sent as an error
	// instead, so one oversized result fails its call, not the process.
	maxLine = 8 << 20
)

// wireMsg is one line in either direction: a request (id + method), a
// notification (method, no id) or a response (id + result or error).
type wireMsg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result any             `json:"result,omitempty"`
	Error  *wireErr        `json:"error,omitempty"`
}

// wireErr has no code: the host shows it as "<Name>.<op>: <message>".
type wireErr struct {
	Message string `json:"message"`
}

func main() {
	serve(os.Stdin, os.Stdout, newClient(nil))
}

// serve answers the host on in/out until a shutdown notification or the end
// of in, then cancels whatever is still running and waits for it.
func serve(in io.Reader, out io.Writer, cl *client) {
	base, stop := context.WithCancel(context.Background())
	defer stop()

	var (
		outMu    sync.Mutex
		mu       sync.Mutex
		inflight = map[string]context.CancelFunc{}
		wg       sync.WaitGroup
	)
	reply := func(id json.RawMessage, result any, err error) {
		m := wireMsg{ID: id, Result: result}
		if err != nil {
			m = wireMsg{ID: id, Error: &wireErr{Message: err.Error()}}
		}
		line, merr := json.Marshal(m)
		switch {
		case merr != nil:
			line, _ = json.Marshal(wireMsg{ID: id, Error: &wireErr{Message: "encoding result: " + merr.Error()}})
		case len(line) >= maxLine:
			line, _ = json.Marshal(wireMsg{ID: id, Error: &wireErr{Message: fmt.Sprintf(
				"the result is %d bytes encoded; an extension reply carries at most %d", len(line), maxLine-1)}})
		}
		outMu.Lock()
		defer outMu.Unlock()
		_, _ = out.Write(append(line, '\n'))
	}

	r := bufio.NewReader(in)
	for {
		line, readErr := r.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			var msg wireMsg
			if json.Unmarshal(line, &msg) == nil {
				if msg.Method == "shutdown" {
					break
				}
				switch msg.Method {
				case "initialize":
					reply(msg.ID, map[string]any{
						"api_version":  apiVersion,
						"extension":    map[string]string{"id": extID, "version": extVersion},
						"capabilities": []string{"cancel"},
					}, nil)
				case "call":
					var p callParams
					if err := json.Unmarshal(msg.Params, &p); err != nil {
						reply(msg.ID, nil, fmt.Errorf("bad call params: %w", err))
						continue
					}
					key := string(msg.ID)
					ctx, cancel := context.WithCancel(base)
					mu.Lock()
					inflight[key] = cancel
					mu.Unlock()
					wg.Add(1)
					go func(id json.RawMessage) {
						defer wg.Done()
						res, err := operation(ctx, cl, p)
						mu.Lock()
						delete(inflight, key)
						mu.Unlock()
						cancel()
						reply(id, res, err)
					}(msg.ID)
				case "$/cancel":
					var c struct {
						ID uint64 `json:"id"`
					}
					if json.Unmarshal(msg.Params, &c) == nil {
						mu.Lock()
						cancel := inflight[strconv.FormatUint(c.ID, 10)]
						mu.Unlock()
						if cancel != nil {
							cancel()
						}
					}
				default:
					if len(msg.ID) > 0 {
						reply(msg.ID, nil, fmt.Errorf("unknown method %q", msg.Method))
					}
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	// shutdown, or stdin closed without one (the host may close the pipe and
	// SIGKILL soon after): stop polls and requests still running.
	stop()
	wg.Wait()
}

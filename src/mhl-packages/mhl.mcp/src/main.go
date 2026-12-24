// mhl-mcp is the official `mcp`-kind mhl extension: a Model Context Protocol
// client over stdio (a server process spawned per call) or HTTP. It replaces
// the client built into the runtime (same id, mhl.mcp, so a locked or bundled
// copy takes precedence over it) with the same declaration surface, the same
// four protocol revisions, the same `auto` negotiation and the same results:
//
//	extension mcp GitHub {
//	    transport: "http"
//	    url: "https://api.githubcopilot.com/mcp/"
//	    headers: { "Authorization": "Bearer " + env("GITHUB_TOKEN") }
//	    protocol: "auto"    // default: whichever the server speaks, stateless 2026-07-28 or the handshake
//	}
//
//	var repos = GitHub.call("search_repositories", { query: "mhl" })
//
// The wire contract with the host is the extension protocol (API "1"):
// newline-delimited JSON-RPC on stdin/stdout. Calls run concurrently; the
// "cancel" capability is advertised, so the host's `$/cancel {id}` ends that
// call: a stdio server process is stopped, and an HTTP server is sent
// notifications/cancelled (client.go, notifyCancelledIfDone).
//
// The manifest asks for the whole host environment (permissions.environment
// ["*"]): a stdio server is a program the declaration names (`npx`, `uvx`, a
// script), and like under the built-in it inherits PATH, HOME and any token
// it reads from the environment.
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
	extID      = "mhl.mcp"
	extVersion = "1.1.0"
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
	serve(os.Stdin, os.Stdout, NewClient())
}

// serve answers the host on in/out until a shutdown notification or the end
// of in, then cancels whatever is still running and waits for it.
func serve(in io.Reader, out io.Writer, cl *Client) {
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
					// clientInfo.version is the runtime's, as the built-in sent
					// it. Set before any call runs: calls start only after this.
					var init struct {
						HostVersion string `json:"host_version"`
					}
					if json.Unmarshal(msg.Params, &init) == nil && init.HostVersion != "" {
						ClientVersion = init.HostVersion
					}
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

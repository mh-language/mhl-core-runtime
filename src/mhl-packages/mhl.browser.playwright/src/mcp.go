package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// exitGrace is how long the server has to close its browser once its stdin
// ends. The host kills this extension 3s after asking it to stop.
const exitGrace = 2 * time.Second

// mcpServer is a running Playwright MCP server and its stdio pipe. The browser
// is the server's child and closes with it.
type mcpServer struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr tail
	done   chan struct{} // closed once the process has exited

	writeMu sync.Mutex
	mu      sync.Mutex
	nextID  int
	pending map[int]chan rpcReply
}

type rpcReply struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// startServer runs argv in dir and performs the MCP handshake.
func startServer(ctx context.Context, argv []string, dir string) (*mcpServer, error) {
	s := &mcpServer{cmd: exec.Command(argv[0], argv[1:]...), done: make(chan struct{}), pending: map[int]chan rpcReply{}}
	s.cmd.Dir = dir
	s.cmd.Stderr = &s.stderr
	s.cmd.WaitDelay = time.Second
	ownGroup(s.cmd)
	stdin, err := s.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := s.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	s.stdin = stdin
	if err := s.cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting the Playwright MCP server: %w (it needs Node 20 or newer; server: sets another command)", err)
	}
	go s.read(stdout)

	_, err = s.request(ctx, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": extID, "version": extVersion},
	})
	if err == nil {
		err = s.write(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	}
	if err != nil {
		s.stop()
		return nil, fmt.Errorf("starting the Playwright MCP server: %w", err)
	}
	return s, nil
}

func (s *mcpServer) read(stdout io.Reader) {
	r := bufio.NewReader(stdout)
	for {
		line, err := r.ReadBytes('\n')
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			rpcReply
		}
		if json.Unmarshal(line, &m) == nil && len(m.ID) > 0 {
			var id int
			switch {
			case m.Method == "ping":
				_ = s.write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{}})
			case m.Method != "":
				_ = s.write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "not supported"}})
			case json.Unmarshal(m.ID, &id) == nil:
				s.mu.Lock()
				ch := s.pending[id]
				delete(s.pending, id)
				s.mu.Unlock()
				if ch != nil { // nil: the call was cancelled
					ch <- m.rpcReply
				}
			}
		}
		if err != nil {
			break
		}
	}
	_ = s.cmd.Wait()
	close(s.done)
}

func (s *mcpServer) write(v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.stdin.Write(append(line, '\n'))
	return err
}

func (s *mcpServer) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	ch := make(chan rpcReply, 1)
	s.mu.Lock()
	s.nextID++
	id := s.nextID
	s.pending[id] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}()

	if err := s.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		select {
		case <-s.done: // its stderr says why
			return nil, s.exited()
		case <-time.After(time.Second):
			return nil, err
		}
	}
	select {
	case r := <-ch:
		if r.Error != nil {
			return nil, errors.New(r.Error.Message)
		}
		return r.Result, nil
	case <-s.done:
		return nil, s.exited()
	case <-ctx.Done():
		_ = s.write(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": id}})
		return nil, ctx.Err()
	}
}

func (s *mcpServer) exited() error {
	msg := "the server exited"
	if text := s.stderr.String(); text != "" {
		msg += ": " + text
	}
	return errors.New(msg)
}

func (s *mcpServer) running() bool {
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

// tool calls one of the server's tools and returns its text. A tool that fails
// answers with a result marked isError.
func (s *mcpServer) tool(ctx context.Context, name string, args map[string]any) (string, error) {
	raw, err := s.request(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return "", err
	}
	var res struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", fmt.Errorf("%s: unexpected result: %w", name, err)
	}
	var parts []string
	for _, c := range res.Content {
		if c.Type == "text" && c.Text != "" {
			parts = append(parts, c.Text)
		}
	}
	text := strings.Join(parts, "\n")
	if res.IsError {
		return "", errors.New(strings.TrimPrefix(strings.TrimPrefix(text, "### Error\n"), "Error: "))
	}
	return dropConsoleLinks(text), nil
}

// run evaluates code, a function of the page written in this package, and
// decodes what it returns into dst. It is never offered to a workflow.
func (s *mcpServer) run(ctx context.Context, code string, dst any) error {
	text, err := s.tool(ctx, "browser_run_code_unsafe", map[string]any{"code": code})
	if err != nil {
		return err
	}
	_, value, _ := strings.Cut(text, "### Result\n")
	if json.NewDecoder(strings.NewReader(value)).Decode(dst) != nil {
		return errors.New("the server gave an answer this package does not know; use the version of it the package pins")
	}
	return nil
}

// dropConsoleLinks removes the closing "Events" lines that point at the
// server's console logs: files of the session's directory, of no use to a
// caller, whose paths change on every run.
func dropConsoleLinks(text string) string {
	const header = "\n### Events\n"
	at := strings.LastIndex(text, header)
	if at < 0 || strings.Contains(text[at:], "```") { // the page's own text
		return text
	}
	var kept []string
	for _, line := range strings.Split(text[at+len(header):], "\n") {
		if line != "" && !strings.HasPrefix(line, "- New console entries: ") {
			kept = append(kept, line)
		}
	}
	if len(kept) == 0 {
		return text[:at]
	}
	return text[:at] + header + strings.Join(kept, "\n")
}

// stop ends the server by closing its stdin, which makes it close the browser,
// and kills it when it does not.
func (s *mcpServer) stop() {
	_ = s.stdin.Close()
	select {
	case <-s.done:
	case <-time.After(exitGrace):
		killGroup(s.cmd)
		select {
		case <-s.done:
		case <-time.After(time.Second):
		}
	}
}

// tail keeps the end of what the server wrote to stderr.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if extra := len(t.buf) - 2048; extra > 0 {
		t.buf = append([]byte(nil), t.buf[extra:]...)
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

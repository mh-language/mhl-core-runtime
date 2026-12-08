package external

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
)

// maxLine bounds a single wire line so a malicious or broken extension can't
// exhaust memory with one enormous "response".
const maxLine = 8 << 20 // 8 MiB

// errProcessGone is returned to every in-flight and subsequent call once the
// child's stdout closes (it exited, or the pipe broke).
var errProcessGone = errors.New("extension process is not running")

// inboundHandler services the requests an extension initiates back to the
// host: secret resolution and log lines. Both are optional — a nil handler
// rejects secret requests and drops logs.
type inboundHandler interface {
	resolveSecret(ref string) (string, error)
	logLine(msg string)
}

// process is one running extension child, its bidirectional JSON-RPC pipe,
// and the table of calls awaiting a reply. All writes to the child's stdin
// are serialised; replies are delivered to waiters by request id from a
// single reader goroutine.
type process struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr *stderrTail
	host   inboundHandler

	writeMu sync.Mutex

	nextID atomic.Uint64

	// cancelable is set after the handshake when the extension advertised
	// CapabilityCancel: a call whose ctx ends then sends it CancelMethod.
	cancelable atomic.Bool

	mu      sync.Mutex
	pending map[uint64]chan message
	// tools holds, for each in-flight call whose ctx carries a
	// extension.ToolCaller, that caller and the call's ctx: a `tool.call`
	// request names the call it belongs to, and runs under its ctx.
	tools   map[uint64]toolCall
	closed  bool
	exitErr error
	done    chan struct{} // closed by shutdown() once the child has actually exited
}

// startProcess spawns bin with args, wires its pipes, and launches the reader
// loop. The child inherits none of the parent environment (env is exactly
// what the caller passes) so ambient secrets never reach it.
func startProcess(bin string, args, env []string, host inboundHandler) (*process, error) {
	cmd := exec.Command(bin, args...)
	cmd.Env = env

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	tail := &stderrTail{}
	cmd.Stderr = tail

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	p := &process{
		cmd:     cmd,
		stdin:   stdin,
		stderr:  tail,
		host:    host,
		pending: map[uint64]chan message{},
		tools:   map[uint64]toolCall{},
		done:    make(chan struct{}),
	}
	go p.readLoop(stdout)
	return p, nil
}

// call sends method/params and waits for the matching reply, honouring ctx
// for cancellation and deadline. It never blocks past the process's life:
// once readLoop sees stdout close, every waiter is released with the exit
// error.
func (p *process) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := p.nextID.Add(1)
	ch := make(chan message, 1)

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, p.exitOrGone()
	}
	p.pending[id] = ch
	if caller := extension.ToolCallerFrom(ctx); caller != nil && method == "call" {
		p.tools[id] = toolCall{ctx: ctx, caller: caller}
	}
	p.mu.Unlock()

	defer func() {
		p.mu.Lock()
		delete(p.pending, id)
		delete(p.tools, id)
		p.mu.Unlock()
	}()

	if err := p.write(message{ID: &id, Method: method, Params: mustRaw(params)}); err != nil {
		return nil, err
	}

	select {
	case <-ctx.Done():
		// Tell an extension that can act on it to stop the work too; one
		// that can't just has its eventual reply dropped (deliver finds no
		// waiter once the deferred delete runs).
		if p.cancelable.Load() {
			_ = p.notify(CancelMethod, cancelParams{ID: id})
		}
		return nil, ctx.Err()
	case reply := <-ch:
		if reply.Error != nil {
			return nil, reply.Error
		}
		return reply.Result, nil
	}
}

// notify sends a fire-and-forget message (no id, no reply expected).
func (p *process) notify(method string, params any) error {
	return p.write(message{Method: method, Params: mustRaw(params)})
}

func (p *process) write(m message) error {
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return p.exitOrGone()
	}
	p.mu.Unlock()
	if _, err := p.stdin.Write(line); err != nil {
		return fmt.Errorf("writing to extension: %w", err)
	}
	return nil
}

func (p *process) readLoop(stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)

	for sc.Scan() {
		var m message
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			// A line we can't parse is a protocol violation; log and skip
			// rather than tearing the process down for one bad frame.
			if p.host != nil {
				p.host.logLine("extension sent an unparseable line: " + err.Error())
			}
			continue
		}
		switch {
		case m.isResponse():
			p.deliver(m)
		case m.isNotification():
			p.handleNotification(m)
		case m.isRequest():
			p.handleRequest(m)
		}
	}

	err := sc.Err()
	waitErr := p.cmd.Wait()
	if err == nil {
		err = waitErr
	}
	p.shutdown(err)
}

func (p *process) deliver(m message) {
	p.mu.Lock()
	ch := p.pending[*m.ID]
	p.mu.Unlock()
	if ch != nil {
		ch <- m
	}
}

func (p *process) handleNotification(m message) {
	if m.Method == "log" && p.host != nil {
		var lp logParams
		_ = json.Unmarshal(m.Params, &lp)
		p.host.logLine(lp.Message)
	}
}

func (p *process) handleRequest(m message) {
	resp := message{ID: m.ID}
	switch m.Method {
	case "secret.resolve":
		var sp secretResolveParams
		if err := json.Unmarshal(m.Params, &sp); err != nil {
			resp.Error = &wireError{Message: "malformed secret.resolve params"}
			break
		}
		if p.host == nil {
			resp.Error = &wireError{Code: "denied", Message: "secret resolution is not available"}
			break
		}
		v, err := p.host.resolveSecret(sp.Reference)
		if err != nil {
			resp.Error = &wireError{Code: "denied", Message: err.Error()}
			break
		}
		resp.Result = mustRaw(v)
	case ToolCallMethod:
		var tp toolCallParams
		if err := json.Unmarshal(m.Params, &tp); err != nil || tp.Name == "" {
			resp.Error = &wireError{Message: "malformed tool.call params: want {call, name, arguments}"}
			break
		}
		p.mu.Lock()
		tc, ok := p.tools[tp.Call]
		p.mu.Unlock()
		if !ok {
			resp.Error = &wireError{Code: "unknown_call", Message: fmt.Sprintf("no call %d in flight offers tools", tp.Call)}
			break
		}
		// A tool can take long, or call an agent that calls this same
		// extension: it runs off the read loop, which must keep delivering.
		go func() {
			v, err := tc.caller(tc.ctx, tp.Name, tp.Arguments)
			if err != nil {
				resp.Error = &wireError{Code: "tool_error", Message: err.Error()}
			} else {
				resp.Result = mustRaw(v)
			}
			_ = p.write(resp)
		}()
		return
	default:
		resp.Error = &wireError{Code: "unknown_method", Message: "host has no method " + m.Method}
	}
	_ = p.write(resp)
}

// toolCall is the ToolCaller an in-flight call offers, with that call's ctx.
type toolCall struct {
	ctx    context.Context
	caller extension.ToolCaller
}

// shutdown marks the process dead and fails every waiter. Safe to call more
// than once.
func (p *process) shutdown(cause error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	if cause != nil {
		p.exitErr = cause
	}
	pending := p.pending
	p.pending = map[uint64]chan message{}
	p.mu.Unlock()

	fail := p.exitOrGone()
	for _, ch := range pending {
		ch <- message{Error: &wireError{Message: fail.Error()}}
	}
	close(p.done)
}

// close asks the extension to stop, closes its stdin, and waits up to grace
// for readLoop to actually observe the exit (its sc.Scan() loop returning,
// then cmd.Wait(), then shutdown() closing p.done) — not just for this call
// to return, which notify+stdin.Close() do immediately on their own and
// don't by themselves mean the child has exited. Returns once the process
// has genuinely stopped, or grace elapses, whichever comes first; the caller
// decides whether to kill() afterward (isClosed() tells them which case it
// was).
func (p *process) close(grace time.Duration) {
	_ = p.notify("shutdown", nil)
	_ = p.stdin.Close()
	select {
	case <-p.done:
	case <-time.After(grace):
	}
}

// kill force-terminates the child.
func (p *process) kill() {
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

func (p *process) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func (p *process) exitOrGone() error {
	if p.exitErr != nil {
		return fmt.Errorf("%w: %v", errProcessGone, p.exitErr)
	}
	return errProcessGone
}

// stderrText returns whatever the child last wrote to stderr — appended to a
// call error so a crash is diagnosable.
func (p *process) stderrText() string { return p.stderr.String() }

func mustRaw(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// mhl-model-openai is the official `model`-kind mhl extension for OpenAI
// models: an agent whose engine names it is answered by the OpenAI Responses
// API, and the tools the agent offers are the model's to call.
//
//	extension model GPT from "mhl.model.openai" {
//	    model: "gpt-6.2-sol"
//	    api_key: env("OPENAI_API_KEY")
//	}
//
//	agent Coder {
//	    engine: GPT
//	    tools: [Repo.read_file, Search]
//	}
//
// The runtime calls one operation, generate(prompt, schema?, tools?), and
// expects {text, usage, turns}. The tool loop runs here: while the model asks
// for function calls, each is run by the host through the extension -> host
// request tool.call, and the outputs go back to the model in the next
// request, chained to the previous response.
//
// A workflow may also call embed(input, task?) itself, on a declaration that
// names an embedding_model: one vector for a string, one per text, in order,
// for an array of strings (POST /embeddings, split into as many requests as
// the API's limits ask for).
//
// The wire contract with the host is the extension protocol (API "1"):
// newline-delimited JSON-RPC on stdin/stdout. Calls run concurrently; the
// "cancel" capability is advertised, so the host's `$/cancel {id}` aborts that
// call's request to the API and any tool.call it is waiting on.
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
	extID      = "mhl.model.openai"
	extVersion = "0.2.0"
	apiVersion = "1"

	// maxLine is the longest line the host reads from an extension (8 MiB,
	// newline included). A reply that would not fit is sent as an error
	// instead, so one oversized result fails its call, not the process.
	maxLine = 8 << 20
)

// inMsg is one line the host sends: a request (id + method), a notification
// (method, no id), or the response (id, no method) to a tool.call this
// extension sent.
type inMsg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *wireErr        `json:"error,omitempty"`
}

// outMsg is one line this extension sends.
type outMsg struct {
	ID     any      `json:"id,omitempty"`
	Method string   `json:"method,omitempty"`
	Params any      `json:"params,omitempty"`
	Result any      `json:"result,omitempty"`
	Error  *wireErr `json:"error,omitempty"`
}

type wireErr struct {
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

func (e *wireErr) Error() string { return e.Message }

// callParams is a host `call`: the declaration it is made on, the operation
// and its arguments.
type callParams struct {
	Declaration declaration                `json:"declaration"`
	Operation   string                     `json:"operation"`
	Args        []json.RawMessage          `json:"args"`
	NamedArgs   map[string]json.RawMessage `json:"named_args"`
}

type declaration struct {
	Kind  string     `json:"kind"`
	Name  string     `json:"name"`
	Props []property `json:"props"`
}

type property struct {
	Name  string          `json:"name"`
	Value json.RawMessage `json:"value"`
}

func main() {
	serve(os.Stdin, os.Stdout, newAPI)
}

// newAPIFunc builds the client one call talks to the API with; tests swap it.
type newAPIFunc func(cfg config) (modelAPI, error)

// host is this extension's side of the connection: it writes lines, and it
// sends tool.call requests and waits for their replies.
type host struct {
	outMu sync.Mutex
	out   io.Writer

	mu      sync.Mutex
	next    uint64
	pending map[uint64]chan inMsg
}

func (h *host) write(m outMsg) {
	line, err := json.Marshal(m)
	switch {
	case err != nil:
		line, _ = json.Marshal(outMsg{ID: m.ID, Error: &wireErr{Message: "encoding result: " + err.Error()}})
	case len(line) >= maxLine:
		line, _ = json.Marshal(outMsg{ID: m.ID, Error: &wireErr{Message: fmt.Sprintf(
			"the result is %d bytes encoded; an extension reply carries at most %d", len(line), maxLine-1)}})
	}
	h.outMu.Lock()
	defer h.outMu.Unlock()
	_, _ = h.out.Write(append(line, '\n'))
}

// toolCall asks the host to run one tool for the call whose request id is
// call. A tool that fails is a *wireErr with code "tool_error": its message
// is for the model.
func (h *host) toolCall(ctx context.Context, call uint64, name string, args map[string]any) (json.RawMessage, error) {
	h.mu.Lock()
	h.next++
	id := h.next
	ch := make(chan inMsg, 1)
	h.pending[id] = ch
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.pending, id)
		h.mu.Unlock()
	}()
	if args == nil {
		args = map[string]any{}
	}
	h.write(outMsg{ID: id, Method: "tool.call", Params: map[string]any{"call": call, "name": name, "arguments": args}})
	select {
	case m := <-ch:
		if m.Error != nil {
			return nil, m.Error
		}
		return m.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// deliver hands a response to the tool.call waiting for it.
func (h *host) deliver(m inMsg) {
	id, err := strconv.ParseUint(string(m.ID), 10, 64)
	if err != nil {
		return
	}
	h.mu.Lock()
	ch := h.pending[id]
	h.mu.Unlock()
	if ch != nil {
		ch <- m
	}
}

// serve answers the host on in/out until a shutdown notification or the end
// of in, then cancels whatever is still running and waits for it.
func serve(in io.Reader, out io.Writer, newClient newAPIFunc) {
	base, stop := context.WithCancel(context.Background())
	defer stop()

	h := &host{out: out, pending: map[uint64]chan inMsg{}}
	var (
		mu       sync.Mutex
		inflight = map[string]context.CancelFunc{}
		wg       sync.WaitGroup
	)
	reply := func(id json.RawMessage, result any, err error) {
		if err != nil {
			h.write(outMsg{ID: id, Error: &wireErr{Message: err.Error()}})
			return
		}
		h.write(outMsg{ID: id, Result: result})
	}

	r := bufio.NewReader(in)
	for {
		line, readErr := r.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			var msg inMsg
			if json.Unmarshal(line, &msg) == nil {
				if msg.Method == "shutdown" {
					break
				}
				switch msg.Method {
				case "":
					if len(msg.ID) > 0 {
						h.deliver(msg)
					}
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
					callID, err := strconv.ParseUint(string(msg.ID), 10, 64)
					if err != nil {
						reply(msg.ID, nil, fmt.Errorf("bad call id %s", msg.ID))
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
						res, err := operation(ctx, h, newClient, callID, p)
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
	stop()
	wg.Wait()
}

// operation runs one call: generate, for an agent whose engine is the
// declaration, or embed, which a workflow calls itself.
func operation(ctx context.Context, h *host, newClient newAPIFunc, callID uint64, p callParams) (any, error) {
	if p.Operation != "generate" && p.Operation != "embed" {
		return nil, fmt.Errorf("unknown operation %q: this extension serves generate and embed", p.Operation)
	}
	cfg, err := readConfig(p.Declaration)
	if err != nil {
		return nil, err
	}
	if p.Operation == "embed" {
		if err := cfg.requireEmbeddingModel(); err != nil {
			return nil, err
		}
		req, err := readEmbedRequest(p)
		if err != nil {
			return nil, err
		}
		api, err := newClient(cfg)
		if err != nil {
			return nil, err
		}
		return embed(ctx, api, cfg, req)
	}
	if err := cfg.requireModel(); err != nil {
		return nil, err
	}
	req, err := readRequest(p)
	if err != nil {
		return nil, err
	}
	api, err := newClient(cfg)
	if err != nil {
		return nil, err
	}
	tools := func(ctx context.Context, name string, args map[string]any) (json.RawMessage, error) {
		return h.toolCall(ctx, callID, name, args)
	}
	return generate(ctx, api, cfg, req, tools)
}

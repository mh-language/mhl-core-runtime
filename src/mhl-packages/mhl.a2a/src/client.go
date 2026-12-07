package main

// A stateless client for the Agent2Agent (A2A) protocol, revision 0.2.x (0.2.6):
// JSON-RPC 2.0 over HTTP(S) with header-based authentication — message/send,
// tasks/get, tasks/cancel and an Agent Card at /.well-known/agent-card.json,
// what deployed A2A agents and SDKs implement. The 1.0 draft renames these
// (a2a.SendMessage, /.well-known/a2a/agent-card) and is a later major of this
// package, not a switch inside it. Ported from the
// runtime's built-in (src/mhl-runtime/internal/features/a2a), whose behaviour
// it keeps, plus a context on every call so a `$/cancel` from the host (or a
// run that ends) stops a request or a poll in flight.
//
// No session or handshake state is kept between calls: a blocking send that
// polls tasks/get to a terminal state issues several independent requests and
// remembers nothing but the task id it was handed.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const (
	// jsonRPCVersion is the JSON-RPC protocol version of every request.
	jsonRPCVersion = "2.0"

	defaultTimeout      = 60 * time.Second
	defaultPollInterval = 1 * time.Second
	defaultPollTimeout  = 120 * time.Second
	wellKnownCardPath   = "/.well-known/agent-card.json"
)

// terminalStates end a task: a blocking send stops polling on one of them.
var terminalStates = map[string]bool{
	"completed": true,
	"canceled":  true,
	"failed":    true,
	"rejected":  true,
}

// interruptedStates need input this client cannot supply. A send that lands
// on one is surfaced to the caller (normalizeResult rejects it), not polled.
var interruptedStates = map[string]bool{
	"input-required": true,
	"auth-required":  true,
}

func isTerminalState(state string) bool    { return terminalStates[state] }
func isInterruptedState(state string) bool { return interruptedStates[state] }

// config is a declared agent's resolved configuration. Header values arrive
// already resolved (env(...) is evaluated host-side) and are only forwarded.
// Timeout is the deadline of each HTTP request (the declaration's timeout:,
// or a call's own); PollTimeout bounds a waiting send's polling as a whole.
type config struct {
	Name         string
	URL          string
	Headers      map[string]string
	Timeout      time.Duration
	PollInterval time.Duration
	PollTimeout  time.Duration
}

// requestTimeout is the deadline of one HTTP request: the Agent Card,
// message/send, each tasks/get of a waiting send, tasks/cancel.
func (c config) requestTimeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return defaultTimeout
}

func (c config) pollInterval() time.Duration {
	if c.PollInterval > 0 {
		return c.PollInterval
	}
	return defaultPollInterval
}

func (c config) pollTimeout() time.Duration {
	if c.PollTimeout > 0 {
		return c.PollTimeout
	}
	return defaultPollTimeout
}

// rpcRequest is a JSON-RPC 2.0 request envelope.
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// rpcResponse is a JSON-RPC 2.0 response envelope.
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// a2aError is any transport- or protocol-level failure, worded as the
// built-in words it so a program's error text does not change with the move.
//
// Reason classifies a failure the remote agent or the network caused, which
// `on_error: "result"` hands back as a value (errorResult): "rpc" (a JSON-RPC
// error), "http" (a non-2xx status), "transport" (no usable response),
// "invalid_response" (a reply that is not JSON-RPC) or "poll_timeout". An
// empty Reason is a mistake in the declaration or the call (no url, an url
// that does not parse): it always raises.
type a2aError struct {
	Agent      string // declared agent name
	Method     string // A2A method, or "agent_card"
	Reason     string
	Code       int // JSON-RPC error code, HTTP status, or 0 for a transport failure
	HTTPStatus int // status of the response that failed; 0 when none was read
	TaskID     string
	State      string // poll_timeout: the task's last state
	Message    string
	Err        error
}

func (e *a2aError) Error() string {
	base := fmt.Sprintf("a2a: call %q to agent %q failed: %s", e.Method, e.Agent, e.Message)
	if e.Code != 0 {
		base = fmt.Sprintf("%s (code %d)", base, e.Code)
	}
	if e.Err != nil {
		return base + ": " + e.Err.Error()
	}
	return base
}

func (e *a2aError) Unwrap() error { return e.Err }

// client issues A2A requests. One client serves every declaration and call; it
// holds no per-agent state.
type client struct {
	http *http.Client
}

// newClient returns a client over hc, or over a default *http.Client (which
// honours HTTP_PROXY/HTTPS_PROXY/NO_PROXY — the variables the manifest lets
// through — like the runtime's own client did). Each request carries its own
// deadline (config.requestTimeout), so hc needs none.
func newClient(hc *http.Client) *client {
	if hc == nil {
		hc = &http.Client{}
	}
	return &client{http: hc}
}

// inspect peeks at a raw message/send or tasks/get result and classifies it as
// "message" or "task" without decoding it; for a task it also returns its
// state and id.
func inspect(raw json.RawMessage) (kind, state, id string) {
	var probe struct {
		Kind   string `json:"kind"`
		ID     string `json:"id"`
		Role   string `json:"role"`
		Status struct {
			State string `json:"state"`
		} `json:"status"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return "", "", ""
	}
	switch {
	case probe.Kind == "message" || probe.Role != "":
		return "message", "", ""
	case probe.Kind == "task" || probe.Status.State != "" || probe.ID != "":
		return "task", probe.Status.State, probe.ID
	default:
		return "", "", ""
	}
}

// sendMessage issues one message/send and returns the raw result: a Message
// or a Task.
func (c *client) sendMessage(ctx context.Context, cfg config, params any) (json.RawMessage, error) {
	return c.rpcCall(ctx, cfg, "message/send", params)
}

// sendAndWait issues message/send; when the result is a Task that is neither
// terminal nor interrupted, it polls tasks/get every pollInterval until it is,
// pollTimeout elapses, or ctx ends. A Message is returned as is.
func (c *client) sendAndWait(ctx context.Context, cfg config, params any) (json.RawMessage, error) {
	raw, err := c.sendMessage(ctx, cfg, params)
	if err != nil {
		return nil, err
	}
	kind, state, id := inspect(raw)
	if kind != "task" || id == "" || isTerminalState(state) || isInterruptedState(state) {
		return raw, nil
	}

	deadline := time.Now().Add(cfg.pollTimeout())
	tick := time.NewTimer(cfg.pollInterval())
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			// No Reason: a cancelled call always raises.
			return nil, &a2aError{Agent: cfg.Name, Method: "tasks/get", Message: fmt.Sprintf("stopped polling task %s", id), Err: ctx.Err()}
		case <-tick.C:
		}
		raw, err = c.getTask(ctx, cfg, id, 0)
		if err != nil {
			return nil, err
		}
		if _, state, _ = inspect(raw); isTerminalState(state) || isInterruptedState(state) {
			return raw, nil
		}
		if time.Now().After(deadline) {
			return nil, &a2aError{
				Agent:   cfg.Name,
				Method:  "tasks/get",
				Reason:  "poll_timeout",
				TaskID:  id,
				State:   state,
				Message: fmt.Sprintf("task %s did not reach a terminal state within %s (last state %q)", id, cfg.pollTimeout(), state),
			}
		}
		tick.Reset(cfg.pollInterval())
	}
}

// getTask issues one tasks/get. A historyLength <= 0 omits the field.
func (c *client) getTask(ctx context.Context, cfg config, id string, historyLength int) (json.RawMessage, error) {
	params := map[string]any{"id": id}
	if historyLength > 0 {
		params["historyLength"] = historyLength
	}
	return c.rpcCall(ctx, cfg, "tasks/get", params)
}

// cancelTask issues one tasks/cancel.
func (c *client) cancelTask(ctx context.Context, cfg config, id string) (json.RawMessage, error) {
	return c.rpcCall(ctx, cfg, "tasks/cancel", map[string]any{"id": id})
}

// agentCard fetches the public Agent Card. It lives at a well-known path on
// the agent's origin, so the configured URL's own path (e.g. "/a2a") is
// replaced with /.well-known/agent-card.json.
func (c *client) agentCard(ctx context.Context, cfg config) (json.RawMessage, error) {
	fail := func(reason, msg string, code, status int, err error) error {
		return &a2aError{Agent: cfg.Name, Method: "agent_card", Reason: reason, Code: code, HTTPStatus: status, Message: msg, Err: err}
	}
	base, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fail("", "invalid url", 0, 0, err)
	}
	base.Path = wellKnownCardPath
	base.RawPath = ""
	base.RawQuery = ""
	base.Fragment = ""

	ctx, cancel := context.WithTimeout(ctx, cfg.requestTimeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return nil, fail("", "building request", 0, 0, err)
	}
	setHeaders(req, cfg)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fail("transport", "request failed", 0, 0, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fail("transport", "reading response body", 0, resp.StatusCode, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fail("http", "HTTP "+resp.Status, resp.StatusCode, resp.StatusCode, nil)
	}
	body = bytes.TrimSpace(body)
	if !json.Valid(body) {
		return nil, fail("invalid_response", "response body is not valid JSON", 0, resp.StatusCode, nil)
	}
	return json.RawMessage(body), nil
}

// rpcCall issues one stateless JSON-RPC 2.0 POST and returns its result.
func (c *client) rpcCall(ctx context.Context, cfg config, method string, params any) (json.RawMessage, error) {
	fail := func(reason, msg string, code, status int, err error) error {
		return &a2aError{Agent: cfg.Name, Method: method, Reason: reason, Code: code, HTTPStatus: status, Message: msg, Err: err}
	}
	if cfg.URL == "" {
		return nil, fail("", "no url configured", 0, 0, nil)
	}

	var rawParams json.RawMessage
	if params != nil {
		p, err := json.Marshal(params)
		if err != nil {
			return nil, fail("", "encoding params", 0, 0, err)
		}
		rawParams = p
	}
	body, err := json.Marshal(rpcRequest{JSONRPC: jsonRPCVersion, ID: 1, Method: method, Params: rawParams})
	if err != nil {
		return nil, fail("", "encoding request", 0, 0, err)
	}

	ctx, cancel := context.WithTimeout(ctx, cfg.requestTimeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(body))
	if err != nil {
		return nil, fail("", "building request", 0, 0, err)
	}
	req.Header.Set("Content-Type", "application/json")
	setHeaders(req, cfg)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fail("transport", "request failed", 0, 0, err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fail("transport", "reading response body", 0, resp.StatusCode, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fail("http", "HTTP "+resp.Status, resp.StatusCode, resp.StatusCode, nil)
	}

	var rpcResp rpcResponse
	if err := json.Unmarshal(respBody, &rpcResp); err != nil {
		return nil, fail("invalid_response", "malformed JSON-RPC response", 0, resp.StatusCode, err)
	}
	if rpcResp.Error != nil {
		return nil, fail("rpc", rpcResp.Error.Message, rpcResp.Error.Code, resp.StatusCode, nil)
	}
	return rpcResp.Result, nil
}

// setHeaders sets what every request carries — Accept, a User-Agent naming
// this package (the runtime's built-in sent Go's default) — then the
// declaration's headers, which may override either.
func setHeaders(req *http.Request, cfg config) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "mhl-a2a/"+extVersion)
	for k, v := range cfg.Headers {
		req.Header.Set(k, v)
	}
}

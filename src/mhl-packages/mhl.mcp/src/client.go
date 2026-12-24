package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Transport identifies the wire transport of an MCP server.
type Transport string

const (
	// TransportStdio spawns a local process and speaks newline-delimited
	// JSON-RPC over its stdin/stdout.
	TransportStdio Transport = "stdio"
	// TransportHTTP issues a stateless HTTP POST per call, with header-based
	// authentication.
	TransportHTTP Transport = "http"
)

// ServerConfig is the resolved configuration of a declared mcp extension. Any
// credential values (e.g. bearer tokens) are already resolved by the caller;
// this package only consumes resolved values and never stores credentials.
type ServerConfig struct {
	Name      string
	Transport Transport
	// Protocol selects stateless vs handshake behavior. The zero value ("")
	// means ProtocolAuto: stateless first, handshake fallback.
	Protocol Protocol
	// stdio transport
	Command string
	Args    []string
	// http transport
	URL     string
	Headers map[string]string
	// Env is added to the environment a stdio server inherits.
	Env map[string]string
	// Timeout bounds one operation as a whole. 0 means the client's.
	Timeout time.Duration
}

// ToolRequest is a stateless tool invocation. Method is the JSON-RPC method
// (e.g. "tools/call"); Params carries its arguments.
//
// ParamHeaders is x-mcp-header support (spec 2026-07-28's Streamable HTTP
// transport section): raw values to mirror into "Mcp-Param-{Name}" headers,
// which callHTTP encodes like Mcp-Name (encodeHeaderValue). The client fills
// it from the tool's inputSchema (paramHeaders in ops.go). Ignored over stdio,
// matching the spec's own scoping of x-mcp-header to Streamable HTTP.
type ToolRequest struct {
	Method       string
	Params       map[string]interface{}
	ParamHeaders map[string]string
}

// Result is the decoded JSON-RPC result of a tool call, including any `_meta`
// and its `ttlMs` surfaced to the caller (IF-3).
//
// ResultType is spec 2026-07-28's polymorphic result discriminator: servers
// implementing this revision set it to "complete" for an ordinary result or
// "input_required" when the request needs more input via the Multi
// Round-Trip Requests pattern (elicitation/sampling) before it can finish —
// this client doesn't retry with `inputResponses`, so IsInputRequired lets
// a caller (ops.go) detect that case and fail with a clear message
// instead of returning the InputRequiredResult's shape as if it were the
// tool's real data. A server on an earlier revision that omits the field
// entirely decodes as "complete", per spec's own backward-compatibility
// rule.
type Result struct {
	Raw        json.RawMessage
	Meta       *Meta
	TTLMs      int64
	ResultType string
}

// IsInputRequired reports whether the server responded with an
// "input_required" result — a Multi Round-Trip Requests interim result this
// client cannot continue (see Result's doc comment).
func (r Result) IsInputRequired() bool {
	return r.ResultType == "input_required"
}

// Client is an MCP client. A single Client instance may be reused across
// servers and concurrent calls. It holds no session between calls (a handshake
// session lives only for the duration of one CallTool), only which revision
// each server was found to speak.
type Client struct {
	// HTTPClient is used for the HTTP transport. If nil, http.DefaultClient's
	// settings are used. It needs no timeout: every request carries a deadline.
	HTTPClient *http.Client
	// Timeout bounds one CallTool for a server that sets none. If zero, a
	// default is used.
	Timeout time.Duration
	// ProbeTimeout bounds ProtocolAuto's probe, so a handshake server that
	// ignores it is detected before the call's time is spent. If zero, a
	// default is used.
	ProbeTimeout time.Duration

	revisions sync.Map // revisionKey -> Protocol, what ProtocolAuto found
}

// defaultTimeout is the limit of one CallTool when the declaration sets no
// timeout: (the same default as mhl.a2a's).
const defaultTimeout = 60 * time.Second

// NewClient returns a Client with default settings.
func NewClient() *Client {
	return &Client{
		HTTPClient:   &http.Client{},
		Timeout:      defaultTimeout,
		ProbeTimeout: 5 * time.Second,
	}
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c *Client) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return defaultTimeout
}

func (c *Client) probeTimeout() time.Duration {
	if c.ProbeTimeout > 0 {
		return c.ProbeTimeout
	}
	return 5 * time.Second
}

// callStateless issues the request in the stateless SpecVersion form, a
// tools/list with all its pages. Over stdio the server sees end of input after
// the request, and its exit ends the call.
func (c *Client) callStateless(ctx context.Context, server ServerConfig, request ToolRequest) (Result, error) {
	res, err := c.sendStateless(ctx, server, request)
	if err != nil {
		return Result{}, err
	}
	return wholeList(server, request, res, c.statelessSender(ctx, server))
}

func (c *Client) statelessSender(ctx context.Context, server ServerConfig) sendFunc {
	return func(r ToolRequest) (Result, error) { return c.sendStateless(ctx, server, r) }
}

// sendStateless is one stateless request and its answer.
func (c *Client) sendStateless(ctx context.Context, server ServerConfig, request ToolRequest) (Result, error) {
	switch server.Transport {
	case TransportStdio:
		return c.callStdio(ctx, server, request)
	case TransportHTTP:
		return c.callHTTP(ctx, server, request)
	default:
		return Result{}, unsupportedTransport(server)
	}
}

// callStatelessOnce is ProtocolAuto's stateless request: the same bytes as
// callStateless, but over stdio the response is read from a live stream, so
// neither a handshake server's rejection nor a result waits for the process to
// exit.
func (c *Client) callStatelessOnce(ctx context.Context, server ServerConfig, request ToolRequest) (Result, error) {
	if server.Transport == TransportStdio {
		return c.callStdioStreaming(ctx, server, request)
	}
	return c.callStateless(ctx, server, request)
}

func unsupportedTransport(server ServerConfig) error {
	return &MCPError{
		Server:     server.Name,
		Transport:  string(server.Transport),
		Message:    fmt.Sprintf("unsupported transport %q", server.Transport),
		NotStarted: true,
	}
}

// callHandshake issues the request over an initialize/initialized session,
// advertising protocolVersion `version` (the server may negotiate it down).
func (c *Client) callHandshake(ctx context.Context, server ServerConfig, request ToolRequest, version string) (Result, error) {
	switch server.Transport {
	case TransportStdio:
		return c.callHandshakeStdio(ctx, server, request, version)
	case TransportHTTP:
		return c.callHandshakeHTTP(ctx, server, request, version)
	default:
		return Result{}, unsupportedTransport(server)
	}
}

// requestID is the id of a stateless request: one per process or POST, so ids
// need not be unique across calls. The pages of a tools/list that share a
// process count up from it.
const requestID = 1

// buildRequest constructs the JSON-RPC request bytes for a tool call.
// Spec 2026-07-28 requires every request to carry its protocol version and
// client capabilities in `params._meta` (RequestMeta) — this applies to
// both transports, not just HTTP, since it is what makes each call
// self-describing now that there is no `initialize` handshake to establish
// that context once per session.
func buildRequest(request ToolRequest, id int) ([]byte, error) {
	params := make(map[string]interface{}, len(request.Params)+1)
	for k, v := range request.Params {
		params[k] = v
	}
	params["_meta"] = RequestMeta{
		ProtocolVersion:    SpecVersion,
		ClientCapabilities: map[string]interface{}{},
		ClientInfo:         mhlClientInfo(),
	}
	p, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	req := Request{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Method:  request.Method,
		Params:  p,
	}
	return json.Marshal(req)
}

// decodeResponse turns a JSON-RPC response envelope into a Result or a typed
// MCPError. The `_meta.ttlMs` is surfaced from the response envelope, falling
// back to a `_meta` object embedded in the result payload.
func decodeResponse(server ServerConfig, data []byte) (Result, error) {
	var resp Response
	if err := json.Unmarshal(data, &resp); err != nil {
		return Result{}, &MCPError{
			Server:    server.Name,
			Transport: string(server.Transport),
			Message:   "malformed JSON-RPC response",
			Err:       err,
		}
	}
	if resp.Error != nil {
		return Result{}, &MCPError{
			Server:    server.Name,
			Transport: string(server.Transport),
			Code:      resp.Error.Code,
			Message:   resp.Error.Message,
		}
	}

	if resp.Result == nil {
		return Result{}, &MCPError{
			Server:    server.Name,
			Transport: string(server.Transport),
			Message:   "the response has neither a result nor an error",
		}
	}

	res := Result{Raw: resp.Result, Meta: resp.Meta, ResultType: "complete"}
	if resp.Meta != nil {
		res.TTLMs = resp.Meta.TTLMs
	}
	// Fall back to a _meta embedded inside the result payload, and read
	// resultType from the same payload — both are fields of the `result`
	// object itself, not the JSON-RPC envelope.
	if len(resp.Result) > 0 {
		var embedded struct {
			Meta       *Meta  `json:"_meta"`
			ResultType string `json:"resultType"`
		}
		if err := json.Unmarshal(resp.Result, &embedded); err == nil {
			if res.TTLMs == 0 && embedded.Meta != nil {
				if res.Meta == nil {
					res.Meta = embedded.Meta
				}
				res.TTLMs = embedded.Meta.TTLMs
			}
			if embedded.ResultType != "" {
				res.ResultType = embedded.ResultType
			}
		}
	}
	return res, nil
}

// callStdio spawns the server process, writes a single JSON-RPC request to its
// stdin, and reads the JSON-RPC response from its stdout. The process is not
// reused, so no session state survives the call.
func (c *Client) callStdio(ctx context.Context, server ServerConfig, request ToolRequest) (Result, error) {
	if server.Command == "" {
		return Result{}, &MCPError{Server: server.Name, Transport: "stdio", Message: "no command configured", NotStarted: true}
	}
	reqBytes, err := buildRequest(request, requestID)
	if err != nil {
		return Result{}, &MCPError{Server: server.Name, Transport: "stdio", Message: "encoding request", Err: err}
	}

	cmd := exec.CommandContext(ctx, server.Command, server.Args...)
	cmd.Env = environ(os.Environ(), server.Env)
	cmd.WaitDelay = killGrace
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Result{}, &MCPError{Server: server.Name, Transport: "stdio", Message: "opening stdin", Err: err}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return Result{}, &MCPError{Server: server.Name, Transport: "stdio", Message: "starting process", Err: err, NotStarted: true}
	}

	// Write the request line and close stdin so the server sees EOF.
	if _, err := stdin.Write(append(reqBytes, '\n')); err != nil {
		_ = stdin.Close()
		_ = cmd.Wait()
		return Result{}, &MCPError{Server: server.Name, Transport: "stdio", Message: "writing request", Err: err}
	}
	_ = stdin.Close()

	waitErr := cmd.Wait()

	line, perr := readJSONLine(bufio.NewReader(&stdout), requestID)
	if perr != nil {
		msg := "reading response"
		if waitErr != nil {
			msg = "process exited without a valid response"
		}
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			msg = msg + ": " + detail
		}
		return Result{}, &MCPError{Server: server.Name, Transport: "stdio", Message: msg, Err: firstNonNil(perr, waitErr)}
	}
	return decodeResponse(server, line)
}

// callHTTP issues a single stateless HTTP POST carrying the JSON-RPC request,
// applying the configured headers (e.g. an Authorization bearer token). No
// cookies or session state are retained.
func (c *Client) callHTTP(ctx context.Context, server ServerConfig, request ToolRequest) (Result, error) {
	if server.URL == "" {
		return Result{}, &MCPError{Server: server.Name, Transport: "http", Message: "no url configured"}
	}
	reqBytes, err := buildRequest(request, requestID)
	if err != nil {
		return Result{}, &MCPError{Server: server.Name, Transport: "http", Message: "encoding request", Err: err}
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, bytes.NewReader(reqBytes))
	if err != nil {
		return Result{}, &MCPError{Server: server.Name, Transport: "http", Message: "building request", Err: err}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")
	// Spec 2026-07-28's Streamable HTTP transport requires these three
	// headers on every POST, mirroring fields already in the body so
	// intermediaries can route/inspect without parsing JSON — a server
	// MUST reject the request with 400 + HeaderMismatch (-32020) if any is
	// missing or doesn't match the body (see "Request Metadata" in the
	// transport spec). Mcp-Name mirrors `params.name`, which every
	// ToolRequest this client builds sets for a tools/call.
	httpReq.Header.Set("MCP-Protocol-Version", SpecVersion)
	httpReq.Header.Set("Mcp-Method", request.Method)
	if name, ok := request.Params["name"].(string); ok {
		httpReq.Header.Set("Mcp-Name", encodeHeaderValue(name))
	}
	// x-mcp-header support: the caller already decided which arguments map
	// to which header names (ops.go, from the tool's inputSchema); this
	// is only the encoding step.
	for name, value := range request.ParamHeaders {
		httpReq.Header.Set("Mcp-Param-"+name, encodeHeaderValue(value))
	}
	setUserAgent(httpReq)
	for k, v := range server.Headers {
		httpReq.Header.Set(k, v)
	}

	resp, err := c.httpClient().Do(httpReq)
	if err != nil {
		c.notifyCancelledIfDone(ctx, server, requestID, SpecVersion, "", true)
		return Result{}, &MCPError{Server: server.Name, Transport: "http", Message: "request failed", Err: err}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, &MCPError{
			Server:    server.Name,
			Transport: "http",
			Code:      resp.StatusCode,
			Message:   fmt.Sprintf("HTTP %s", resp.Status),
		}
	}
	msg, err := readHTTPMessage(resp.Body, requestID)
	if err != nil {
		c.notifyCancelledIfDone(ctx, server, requestID, SpecVersion, "", true)
		return Result{}, &MCPError{Server: server.Name, Transport: "http", Message: "reading response body", Err: err}
	}
	return decodeResponse(server, msg)
}

// headerSentinelPrefix and headerSentinelSuffix mark a Base64-encoded HTTP
// header value per spec 2026-07-28's Value Encoding rules.
const headerSentinelPrefix, headerSentinelSuffix = "=?base64?", "?="

// encodeHeaderValue applies the transport spec's Value Encoding rules to a
// value carried in a mirrored header (here, Mcp-Name): plain visible-ASCII
// text with no leading/trailing whitespace passes through unchanged;
// anything else — non-ASCII bytes, control characters, or leading/trailing
// whitespace, which HTTP header values cannot carry safely — is wrapped as
// "=?base64?<base64 of the UTF-8 bytes>?=". A value that already happens to
// look like that sentinel is also wrapped, so a decoder can never mistake a
// literal value for an encoded one.
func encodeHeaderValue(v string) string {
	if isSafeHeaderValue(v) && !isHeaderSentinel(v) {
		return v
	}
	return headerSentinelPrefix + base64.StdEncoding.EncodeToString([]byte(v)) + headerSentinelSuffix
}

func isHeaderSentinel(v string) bool {
	return strings.HasPrefix(v, headerSentinelPrefix) && strings.HasSuffix(v, headerSentinelSuffix)
}

// isSafeHeaderValue reports whether v can be sent as a raw HTTP header
// value per RFC 9110 §5.5: visible ASCII (0x21-0x7E), space, or horizontal
// tab, with no leading/trailing whitespace.
func isSafeHeaderValue(v string) bool {
	if v == "" {
		return true
	}
	if strings.TrimSpace(v) != v {
		return false
	}
	for _, r := range v {
		if r != ' ' && r != '\t' && (r < 0x21 || r > 0x7E) {
			return false
		}
	}
	return true
}

func firstNonNil(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// cancelGrace bounds the notifications/cancelled POST that follows a call
// whose context ended. It runs on a context detached from the ended one.
const cancelGrace = 2 * time.Second

// notifyCancelledIfDone tells an HTTP server that request id is abandoned,
// when ctx (the call's own, deadline included) has ended. On Streamable HTTP a
// dropped connection is not a cancellation (MCP §Cancellation), so the client
// says so explicitly. It is best-effort: the call already failed with ctx's
// error, so a failure here is ignored. stateless selects the 2026-07-28 form
// (params._meta, the mirrored Mcp-Method header) over the handshake form (the
// negotiated MCP-Protocol-Version and the session id). A stdio call needs
// none of this: its process is per call, and ending it is the cancellation.
func (c *Client) notifyCancelledIfDone(ctx context.Context, server ServerConfig, id int, protocolVersion, sessionID string, stateless bool) {
	if ctx.Err() == nil {
		return
	}
	reason := "cancelled by the caller"
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		reason = "timed out"
	}
	params := map[string]interface{}{"requestId": id, "reason": reason}
	if stateless {
		params["_meta"] = RequestMeta{
			ProtocolVersion:    SpecVersion,
			ClientCapabilities: map[string]interface{}{},
			ClientInfo:         mhlClientInfo(),
		}
	}
	p, err := json.Marshal(params)
	if err != nil {
		return
	}
	body, err := json.Marshal(Notification{JSONRPC: JSONRPCVersion, Method: "notifications/cancelled", Params: p})
	if err != nil {
		return
	}

	nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelGrace)
	defer cancel()
	req, err := http.NewRequestWithContext(nctx, http.MethodPost, server.URL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", protocolVersion)
	if stateless {
		req.Header.Set("Mcp-Method", "notifications/cancelled")
	}
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	setUserAgent(req)
	for k, v := range server.Headers {
		req.Header.Set(k, v)
	}
	if resp, err := c.httpClient().Do(req); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}

// setUserAgent names this package on a request (the runtime's built-in client
// sent Go's default). The declaration's headers are applied after it, so a
// `User-Agent` there wins.
func setUserAgent(req *http.Request) {
	req.Header.Set("User-Agent", "mhl-mcp/"+extVersion)
}

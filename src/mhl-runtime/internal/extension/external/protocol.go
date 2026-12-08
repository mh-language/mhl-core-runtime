// Package external runs an extension as a persistent child process and speaks
// to it over newline-delimited JSON-RPC on stdin/stdout (the wire contract is
// documented in docs/site/Docs-Extensions.dc.html). One process is started per extension
// on first use, kept alive for the rest of the run, multiplexed by request
// id, and shut down gracefully at the end. It never starts a process per
// method call.
//
// The wire payloads are the same DTOs internal/extension already defines
// (CallRequest, Value, Diagnostic, ...), so this transport is a projection of
// the in-process contract, not a second model.
package external

import (
	"encoding/json"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
)

// APIVersion is the wire-protocol revision this host speaks. An extension
// whose manifest / handshake advertises a different major is rejected.
const APIVersion = "1"

// message is one line on the wire, in either direction. A response carries
// ID + (Result xor Error) and no Method. A request carries ID + Method +
// Params. A notification carries Method + Params and no ID.
type message struct {
	ID     *uint64         `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *wireError      `json:"error,omitempty"`
}

func (m message) isResponse() bool     { return m.ID != nil && m.Method == "" }
func (m message) isNotification() bool { return m.ID == nil && m.Method != "" }
func (m message) isRequest() bool      { return m.ID != nil && m.Method != "" }

// wireError is a structured failure an extension reports for a call.
type wireError struct {
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

func (e *wireError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Code != "" {
		return e.Code + ": " + e.Message
	}
	return e.Message
}

// --- host -> extension --------------------------------------------------

// initializeParams is the first message the host sends after spawning.
type initializeParams struct {
	APIVersion  string `json:"api_version"`
	Host        string `json:"host"`
	HostVersion string `json:"host_version"`
}

// initializeResult is the extension's handshake reply. Declarations is
// optional: when present, it is the extension's own description of the kinds
// and methods it serves — `mhl extension package` captures it into the
// manifest's sidecar so an author declares the surface once, in code. At run
// time the manifest remains the source lint and the LSP read.
type initializeResult struct {
	APIVersion string `json:"api_version"`
	Extension  struct {
		ID      string `json:"id"`
		Version string `json:"version"`
	} `json:"extension"`
	Declarations []extension.DeclarationSpec `json:"declarations,omitempty"`
	// Capabilities are optional, additive protocol features the extension
	// implements beyond its declared methods — e.g. "cas" for a `store`
	// extension that supports put_if_absent / compare_and_swap. The host
	// degrades gracefully when one it wanted is absent.
	Capabilities []string `json:"capabilities,omitempty"`
}

// CapabilityCancel is the initialize capability by which an extension says it
// handles CancelMethod. The host sends the notification only to an extension
// that advertised it, so an older extension never sees a method it doesn't
// know.
const CapabilityCancel = "cancel"

// CancelMethod is the host -> extension notification sent when the caller of
// an in-flight "call" gave up on it (the run was cancelled, a step timed out).
// The host has already stopped waiting: the extension should abort the work
// behind that request id (an MCP extension forwards it as
// notifications/cancelled, say) and may answer the request with an error or
// not at all — a late reply is dropped.
const CancelMethod = "$/cancel"

// cancelParams names the request a CancelMethod notification cancels.
type cancelParams struct {
	ID uint64 `json:"id"`
}

// callParams carries one method invocation. It mirrors extension.CallRequest
// with the method pulled out to Operation.
type callParams struct {
	Declaration json.RawMessage            `json:"declaration"`
	Operation   string                     `json:"operation"`
	Args        []json.RawMessage          `json:"args,omitempty"`
	NamedArgs   map[string]json.RawMessage `json:"named_args,omitempty"`
}

// --- extension -> host -------------------------------------------------

// logParams is an extension-initiated log line (notification).
type logParams struct {
	Message string `json:"message"`
}

// ToolCallMethod is the extension -> host request by which a model extension
// runs a tool the model asked for, while the host's call to it is in flight.
// Call is that call's request id: only a call made with a ToolCaller (an
// agent offering tools) accepts it. The reply's result is the tool's value;
// a failing tool is an error with code "tool_error", whose message the
// extension hands back to the model.
const ToolCallMethod = "tool.call"

// toolCallParams names the in-flight call, the tool and its arguments.
type toolCallParams struct {
	Call      uint64         `json:"call"`
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

// secretResolveParams is an extension-initiated request for a credential.
// The host checks it, resolves it, and replies with the value or an error —
// the extension never receives the ambient environment.
type secretResolveParams struct {
	Reference string `json:"reference"`
}

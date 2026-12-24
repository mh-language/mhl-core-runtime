package main

// The three operations of `extension mcp X { ... }` — call, list_tools,
// discover — over the Client in client.go/handshake.go, ported from the
// runtime's built-in adapter (src/mhl-runtime/internal/features/mcp/
// extension.go).
//
// The host prefixes every error with "<Name>.<operation>: ", so the messages
// here start after it: a failure reads exactly as it did from the built-in
// (`GitHub.call: mcp: http transport call to "GitHub" failed: ...`).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// callParams is the `call` request's params: the evaluated declaration (every
// property already resolved host-side — env(...), string concatenation), the
// operation, and its arguments.
type callParams struct {
	Declaration struct {
		Kind  string `json:"kind"`
		Name  string `json:"name"`
		Props []struct {
			Name  string `json:"name"`
			Value any    `json:"value"`
		} `json:"props"`
	} `json:"declaration"`
	Operation string         `json:"operation"`
	Args      []any          `json:"args"`
	NamedArgs map[string]any `json:"named_args"`
}

// arg is the argument named name, else the one at position pos — how the
// runtime's CallRequest reads them.
func (p callParams) arg(name string, pos int) (any, bool) {
	if v, ok := p.NamedArgs[name]; ok {
		return v, true
	}
	if pos >= 0 && pos < len(p.Args) {
		return p.Args[pos], true
	}
	return nil, false
}

func (p callParams) noArgs() bool { return len(p.Args) == 0 && len(p.NamedArgs) == 0 }

// serverConfigFrom projects the declaration's properties onto a ServerConfig.
// The runtime already refuses a `protocol:` outside the manifest's `in [...]`
// list before calling; the check here keeps the binary safe on its own.
func serverConfigFrom(p callParams) (ServerConfig, error) {
	name := p.Declaration.Name
	cfg := ServerConfig{Name: name, Headers: map[string]string{}}
	for _, prop := range p.Declaration.Props {
		var err error
		switch prop.Name {
		case "transport":
			if s, ok := prop.Value.(string); ok {
				cfg.Transport = Transport(s)
			}
		case "command":
			if s, ok := prop.Value.(string); ok {
				cfg.Command = s
			}
		case "url":
			if s, ok := prop.Value.(string); ok {
				cfg.URL = s
			}
		case "args":
			cfg.Args = toStringSlice(prop.Value)
		case "headers":
			cfg.Headers = toStringMap(prop.Value)
		case "protocol":
			s, _ := prop.Value.(string)
			proto, err := ParseProtocol(s)
			if err != nil {
				return ServerConfig{}, fmt.Errorf(
					"mcp %q protocol %q is not supported — use %q, %q, %q, or %q",
					name, s, ProtocolAuto, ProtocolStateless, ProtocolHandshake2511, ProtocolHandshake2506)
			}
			cfg.Protocol = proto
		case "timeout":
			cfg.Timeout, err = durationOf("property timeout", prop.Value)
		case "env":
			cfg.Env, err = envOf(prop.Value)
		}
		if err != nil {
			return ServerConfig{}, err
		}
	}
	return cfg, nil
}

// envOf reads env:. Unlike a header, a value that is not a string is an error:
// a server started without a variable it was given fails far from the cause.
// The error names the variable, never its value.
func envOf(v any) (map[string]string, error) {
	if v == nil {
		return nil, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("property env must be an object, got %s", typeName(v))
	}
	out := make(map[string]string, len(m))
	for name, val := range m {
		if name == "" || strings.ContainsAny(name, "=\x00") {
			return nil, fmt.Errorf("property env: %q is not a variable name", name)
		}
		s, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("property env: %s must be a string, got %s", name, typeName(val))
		}
		out[name] = s
	}
	return out, nil
}

// durationOf reads a duration: a duration literal (`timeout: 10s`), which the
// host evaluates to a Go time.Duration and so arrives as a JSON number of
// nanoseconds, or a string ("10s", e.g. from env(...)). 0, null and a blank
// string mean "use the default"; a negative value, a string that is not a
// duration and any other type are errors, since falling back to the default
// would hide them. The same rules as mhl.a2a's.
func durationOf(what string, v any) (time.Duration, error) {
	switch d := v.(type) {
	case nil:
		return 0, nil
	case float64:
		switch {
		case d < 0:
			return 0, fmt.Errorf("%s must not be negative, got %s", what, time.Duration(d))
		case d >= math.MaxInt64:
			return 0, fmt.Errorf("%s is too long", what)
		}
		return time.Duration(d), nil
	case string:
		text := strings.TrimSpace(d)
		if text == "" {
			return 0, nil
		}
		parsed, err := time.ParseDuration(text)
		if err != nil {
			return 0, fmt.Errorf("%s: %q is not a duration (write 10s, or a string such as \"10s\")", what, d)
		}
		if parsed < 0 {
			return 0, fmt.Errorf("%s must not be negative, got %q", what, d)
		}
		return parsed, nil
	}
	return 0, fmt.Errorf("%s must be a duration, got %s", what, typeName(v))
}

// typeName is what mhl calls the type of a decoded JSON value.
func typeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case float64:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	}
	return "object"
}

func toStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func toStringMap(v any) map[string]string {
	m, ok := v.(map[string]any)
	out := map[string]string{}
	if !ok {
		return out
	}
	for k, val := range m {
		if s, ok := val.(string); ok {
			out[k] = s
		}
	}
	return out
}

// operation runs one call against cl.
func operation(ctx context.Context, cl *Client, p callParams) (any, error) {
	cfg, err := serverConfigFrom(p)
	if err != nil {
		return nil, err
	}
	switch p.Operation {
	case "call":
		return toolCall(ctx, cl, cfg, p)
	case "list_tools":
		if !p.noArgs() {
			return nil, errors.New("takes no arguments")
		}
		return issue(ctx, cl, cfg, ToolRequest{Method: "tools/list"})
	case "discover":
		if !p.noArgs() {
			return nil, errors.New("takes no arguments")
		}
		return issue(ctx, cl, cfg, ToolRequest{Method: "server/discover"})
	default:
		return nil, fmt.Errorf("mcp %q has no method %q", cfg.Name, p.Operation)
	}
}

func toolCall(ctx context.Context, cl *Client, cfg ServerConfig, p callParams) (any, error) {
	v, _ := p.arg("tool", 0)
	toolName, ok := v.(string)
	if !ok {
		return nil, errors.New("requires a string tool name as its first argument")
	}

	toolArgs := map[string]any{}
	if v, supplied := p.arg("arguments", 1); supplied {
		obj, isObj := v.(map[string]any)
		if !isObj {
			if _, named := p.NamedArgs["arguments"]; named {
				return nil, errors.New("arguments must be an object")
			}
			return nil, errors.New("second argument must be an object of tool arguments")
		}
		toolArgs = obj
	}

	return issue(ctx, cl, cfg, ToolRequest{
		Method: "tools/call",
		Params: map[string]any{"name": toolName, "arguments": toolArgs},
	})
}

// issue sends request and decodes a successful result's raw JSON into a plain
// value.
func issue(ctx context.Context, cl *Client, cfg ServerConfig, request ToolRequest) (any, error) {
	result, err := cl.CallTool(ctx, cfg, request)
	if err != nil {
		return nil, err
	}
	if result.IsInputRequired() {
		return nil, errors.New("server requires additional input (elicitation/sampling) to complete this call; mhl's MCP client does not support Multi Round-Trip Requests")
	}
	if len(result.Raw) == 0 {
		return nil, nil
	}
	var v any
	if err := json.Unmarshal(result.Raw, &v); err != nil {
		return nil, fmt.Errorf("decoding result: %w", err)
	}
	return v, nil
}

// paramHeaders finds a tools/call's tool in list, a tools/list page, and
// formats each argument its inputSchema annotates with a top-level
// x-mcp-header. found reports whether the page has the tool.
func paramHeaders(list Result, call ToolRequest) (headers map[string]string, found bool) {
	toolName, _ := call.Params["name"].(string)
	toolArgs, _ := call.Params["arguments"].(map[string]any)
	var decoded struct {
		Tools []struct {
			Name        string         `json:"name"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(list.Raw, &decoded); err != nil {
		return nil, false
	}
	var schema map[string]any
	for _, t := range decoded.Tools {
		if t.Name == toolName {
			schema, found = t.InputSchema, true
			break
		}
	}
	if schema == nil {
		return nil, found
	}

	headers = map[string]string{}
	for argName, headerName := range xMCPHeaderNames(schema) {
		v, present := toolArgs[argName]
		if !present || v == nil {
			continue
		}
		if s, ok := formatHeaderParamValue(v); ok {
			headers[headerName] = s
		}
	}
	if len(headers) == 0 {
		return nil, true
	}
	return headers, true
}

// xMCPHeaderNames reads inputSchema's top-level `properties` for
// `x-mcp-header` annotations on string/integer/boolean fields.
func xMCPHeaderNames(inputSchema map[string]any) map[string]string {
	props, _ := inputSchema["properties"].(map[string]any)
	out := map[string]string{}
	for propName, raw := range props {
		prop, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		headerName, ok := prop["x-mcp-header"].(string)
		if !ok || headerName == "" {
			continue
		}
		switch prop["type"] {
		case "string", "integer", "boolean":
			out[propName] = headerName
		}
	}
	return out
}

// formatHeaderParamValue converts an argument into its string form per spec
// 2026-07-28's Value Encoding rules.
func formatHeaderParamValue(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case bool:
		if t {
			return "true", true
		}
		return "false", true
	case float64:
		n := int64(t)
		if float64(n) != t {
			return "", false
		}
		return strconv.FormatInt(n, 10), true
	default:
		return "", false
	}
}

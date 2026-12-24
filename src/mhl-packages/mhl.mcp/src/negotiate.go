package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

// ProtocolAuto: find out which revision a server speaks with a request that
// changes nothing, then send the real one once. The real request is never the
// probe: a tool may take longer than any probe should, and one that writes
// must not run a second time because the first attempt timed out.

// CallTool issues one request to the given server, negotiating the protocol
// per server.Protocol:
//
//   - ProtocolStateless: the stateless SpecVersion form only.
//   - ProtocolHandshake2511 / ProtocolHandshake2506: the standard
//     initialize / notifications/initialized handshake, advertising that
//     revision.
//   - ProtocolAuto (the zero value): whichever of the two the server speaks
//     (callAuto).
//
// The server's Timeout, or the client's, bounds all of it: the probe, the
// handshake and the request.
func (c *Client) CallTool(ctx context.Context, server ServerConfig, request ToolRequest) (Result, error) {
	timeout := server.Timeout
	if timeout <= 0 {
		timeout = c.timeout()
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	res, err := c.call(callCtx, server, request)
	if err != nil && ctx.Err() == nil && errors.Is(callCtx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("%w (the call's limit is %s; the declaration's timeout: changes it)", err, timeout)
	}
	return res, err
}

func (c *Client) call(ctx context.Context, server ServerConfig, request ToolRequest) (Result, error) {
	switch server.Protocol {
	case ProtocolStateless:
		return c.callStateless(ctx, server, c.withParamHeaders(ctx, server, request))
	case ProtocolHandshake2511, ProtocolHandshake2506:
		return c.callHandshake(ctx, server, request, server.Protocol.advertisedVersion())
	default: // "", ProtocolAuto, or an unrecognized value (rejected upstream)
		return c.callAuto(ctx, server, request)
	}
}

// probeFor is the harmless request that reveals a server's revision. Over
// stdio it is server/discover, which every stateless server implements and the
// spec names for this. Over http it is tools/list, which a tools/call needs
// anyway for its x-mcp-header arguments, unless server/discover is what the
// caller asked for.
func probeFor(server ServerConfig, request ToolRequest) string {
	if server.Transport == TransportHTTP && request.Method != "server/discover" {
		return "tools/list"
	}
	return "server/discover"
}

func (c *Client) callAuto(ctx context.Context, server ServerConfig, request ToolRequest) (Result, error) {
	switch c.knownRevision(server) {
	case ProtocolStateless:
		return c.statelessOrHandshake(ctx, server, c.withParamHeaders(ctx, server, request))
	case ProtocolHandshake2511:
		res, err := c.callHandshake(ctx, server, request, HandshakeVersionLatest)
		var refused *initializeRefused
		if !errors.As(err, &refused) {
			return res, err
		}
		c.revisions.Delete(revisionKey(server)) // the server was replaced: ask again
	}

	probe := ToolRequest{Method: probeFor(server, request)}
	probeCtx, cancel := context.WithTimeout(ctx, c.probeTimeout())
	found, probeErr := c.sendProbe(probeCtx, server, probe)
	cancel()
	if ctx.Err() != nil { // the caller gave up, or the whole call ran out of time
		return Result{}, probeErr
	}

	if probeErr == nil {
		c.learnRevision(server, ProtocolStateless)
		if request.Method == probe.Method {
			return wholeList(server, request, found, c.statelessSender(ctx, server))
		}
		if server.Transport == TransportHTTP {
			request.ParamHeaders = c.paramHeaders(ctx, server, found, request)
		}
		return c.statelessOrHandshake(ctx, server, request)
	}

	switch classifyProbe(server, probeErr) {
	case probeFailed:
		if server.Transport == TransportStdio || request.Method == probe.Method {
			return Result{}, probeErr
		}
		// A server may fail tools/list and still run the tool.
		return c.statelessOrHandshake(ctx, server, request)
	case probeRejected:
		res, err := c.callHandshake(ctx, server, request, HandshakeVersionLatest)
		if err != nil {
			return Result{}, combinedProtocolError(server, probeErr, err)
		}
		c.learnRevision(server, ProtocolHandshake2511)
		return res, nil
	default: // probeInconclusive
		res, err := c.callHandshake(ctx, server, request, HandshakeVersionLatest)
		if err == nil {
			c.learnRevision(server, ProtocolHandshake2511)
			return res, nil
		}
		var refused *initializeRefused
		if errors.As(err, &refused) {
			// Not a handshake server: a stateless one that was slow to start, or
			// that lacks the probe's method. The tool has not run yet.
			return c.callStatelessOnce(ctx, server, request)
		}
		return Result{}, err
	}
}

// sendProbe sends the probe and nothing after it: the further pages of a
// tools/list are not the probe's to wait for.
func (c *Client) sendProbe(ctx context.Context, server ServerConfig, probe ToolRequest) (Result, error) {
	if server.Transport == TransportStdio {
		return c.callStdioStreaming(ctx, server, probe)
	}
	return c.sendStateless(ctx, server, probe)
}

// statelessOrHandshake sends request in the stateless form, and over the
// handshake if the server rejects that form. The rejection is an answer, given
// instead of running the tool, so the second attempt repeats nothing.
func (c *Client) statelessOrHandshake(ctx context.Context, server ServerConfig, request ToolRequest) (Result, error) {
	res, err := c.callStatelessOnce(ctx, server, request)
	if err == nil || !shouldFallBack(err) {
		return res, err
	}
	hres, herr := c.callHandshake(ctx, server, request, HandshakeVersionLatest)
	if herr != nil {
		return Result{}, combinedProtocolError(server, err, herr)
	}
	return hres, nil
}

type probeOutcome int

const (
	probeFailed       probeOutcome = iota // the server cannot be reached, or failed for a reason of its own
	probeRejected                         // the stateless form was refused: a handshake server
	probeInconclusive                     // silence, an unknown method, an exit: try the handshake
)

// classifyProbe reads a failed probe. Over stdio any answer but
// UnsupportedProtocolVersion, and silence, mean a handshake server (MCP
// 2026-07-28, stdio §Backward Compatibility): some answer an unknown first
// request with an error of their own choosing, some ignore it, some exit.
func classifyProbe(server ServerConfig, err error) probeOutcome {
	if shouldFallBack(err) {
		return probeRejected
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return probeInconclusive
	}
	var me *MCPError
	if server.Transport != TransportStdio || !errors.As(err, &me) || me.NotStarted || me.Code == codeUnsupportedVersion {
		return probeFailed
	}
	return probeInconclusive
}

// codeUnsupportedVersion is UnsupportedProtocolVersionError: a stateless server
// that does not speak SpecVersion. It is not a reason to try the handshake.
const codeUnsupportedVersion = -32022

// revisionKey identifies a server for the lifetime of this process.
func revisionKey(server ServerConfig) string {
	// encoding/json writes a map's keys sorted, so equal configs are equal keys.
	b, _ := json.Marshal([]any{server.Transport, server.Command, server.Args, server.Env, server.URL})
	return string(b)
}

func (c *Client) knownRevision(server ServerConfig) Protocol {
	if p, ok := c.revisions.Load(revisionKey(server)); ok {
		return p.(Protocol)
	}
	return ProtocolAuto
}

func (c *Client) learnRevision(server ServerConfig, p Protocol) {
	c.revisions.Store(revisionKey(server), p)
}

// withParamHeaders adds a tools/call's x-mcp-header arguments (spec 2026-07-28,
// Streamable HTTP only), which takes the tool's inputSchema from a tools/list.
// Best-effort: without the schema the call goes on without those headers, and a
// server that requires them rejects it with its own error, a clearer failure
// than this client guessing.
func (c *Client) withParamHeaders(ctx context.Context, server ServerConfig, request ToolRequest) ToolRequest {
	if server.Transport != TransportHTTP || request.Method != "tools/call" {
		return request
	}
	if first, err := c.sendStateless(ctx, server, ToolRequest{Method: "tools/list"}); err == nil {
		request.ParamHeaders = c.paramHeaders(ctx, server, first, request)
	}
	return request
}

// paramHeaders looks for call's tool in first, a tools/list page, and in the
// pages after it, only as far as the one that has the tool.
func (c *Client) paramHeaders(ctx context.Context, server ServerConfig, first Result, call ToolRequest) map[string]string {
	var headers map[string]string
	_ = eachPage(server, first, c.statelessSender(ctx, server), func(page Result) (bool, error) {
		var found bool
		headers, found = paramHeaders(page, call)
		return !found, nil
	})
	return headers
}

// environ is the environment of a stdio server: mhl's own plus env, which wins
// over an inherited variable of the same name.
func environ(inherited []string, env map[string]string) []string {
	names := make([]string, 0, len(env))
	for name := range env {
		names = append(names, name)
	}
	sort.Strings(names)
	out := append([]string(nil), inherited...)
	for _, name := range names {
		out = append(out, name+"="+env[name]) // os/exec keeps the last of a repeated name
	}
	return out
}

// killGrace bounds how long a finished or killed server may hold its output
// open through a child of its own (npx starts node).
const killGrace = 2 * time.Second

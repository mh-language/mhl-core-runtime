package main

// The four operations of `extension a2a X { ... }` — send, agent_card,
// get_task, cancel — over the client in client.go, and the projection of a
// raw A2A result onto the plain object a program reads (normalizeResult).
//
// The host prefixes every error with "<Name>.<operation>: ", so the messages
// here start after it: a failure reads exactly as it did from the runtime's
// built-in (`Translator.send: a2a: call "message/send" to agent ...`).

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// callParams is the `call` request's params: the evaluated declaration (every
// property already resolved host-side — env(...), string concatenation, a
// duration literal as nanoseconds), the operation, and its arguments.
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
// runtime's CallRequest reads them, so `X.get_task(id: "t")` and
// `X.get_task("t")` are the same call.
func (p callParams) arg(name string, pos int) (any, bool) {
	if v, ok := p.NamedArgs[name]; ok {
		return v, true
	}
	if pos >= 0 && pos < len(p.Args) {
		return p.Args[pos], true
	}
	return nil, false
}

func (p callParams) stringArg(name string, pos int) (string, bool) {
	v, ok := p.arg(name, pos)
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func (p callParams) intArg(name string, pos int) (int, bool) {
	v, ok := p.arg(name, pos)
	if !ok {
		return 0, false
	}
	f, ok := v.(float64)
	if !ok {
		return 0, false
	}
	return int(f), true
}

// configFrom projects the declaration's properties onto a config. A property
// of the wrong type is ignored, as the built-in ignored it: `url` missing is
// reported by the call ("no url configured"), a bad duration falls back to its
// default.
func configFrom(p callParams) config {
	cfg := config{Name: p.Declaration.Name, Headers: map[string]string{}}
	for _, prop := range p.Declaration.Props {
		switch prop.Name {
		case "url":
			if s, ok := prop.Value.(string); ok {
				cfg.URL = s
			}
		case "headers":
			if m, ok := prop.Value.(map[string]any); ok {
				for k, v := range m {
					if s, ok := v.(string); ok {
						cfg.Headers[k] = s
					}
				}
			}
		case "poll_interval":
			cfg.PollInterval = durationOf(prop.Value)
		case "poll_timeout":
			cfg.PollTimeout = durationOf(prop.Value)
		}
	}
	return cfg
}

// durationOf reads a duration property. A duration literal (`poll_interval:
// 5ms`) is evaluated host-side to a Go time.Duration and so arrives as a JSON
// number of nanoseconds; a string ("5ms", e.g. from env(...)) is parsed. 0
// means "use the default".
func durationOf(v any) time.Duration {
	switch d := v.(type) {
	case float64:
		if d > 0 && d < math.MaxInt64 {
			return time.Duration(d)
		}
	case string:
		if parsed, err := time.ParseDuration(strings.TrimSpace(d)); err == nil && parsed > 0 {
			return parsed
		}
	}
	return 0
}

// operation runs one call against cl.
func operation(ctx context.Context, cl *client, p callParams) (any, error) {
	cfg := configFrom(p)
	switch p.Operation {
	case "send":
		return send(ctx, cl, cfg, p)
	case "agent_card":
		return agentCard(ctx, cl, cfg, p)
	case "get_task":
		return getTask(ctx, cl, cfg, p)
	case "cancel":
		return cancelTask(ctx, cl, cfg, p)
	default:
		return nil, fmt.Errorf("a2a %q has no method %q", cfg.Name, p.Operation)
	}
}

func send(ctx context.Context, cl *client, cfg config, p callParams) (any, error) {
	message, ok := p.stringArg("message", 0)
	if !ok || message == "" {
		return nil, errors.New("requires a non-empty string message as its first argument")
	}
	contextID, _ := p.stringArg("context", 1)

	msg := map[string]any{
		"messageId": newMessageID(),
		"role":      "user",
		"parts":     []any{map[string]any{"kind": "text", "text": message}},
	}
	if contextID != "" {
		msg["contextId"] = contextID
	}
	raw, err := cl.sendAndWait(ctx, cfg, map[string]any{
		"message":       msg,
		"configuration": map[string]any{"blocking": true},
	})
	if err != nil {
		return nil, err
	}
	return normalizeResult(raw)
}

func agentCard(ctx context.Context, cl *client, cfg config, p callParams) (any, error) {
	if len(p.Args) != 0 || len(p.NamedArgs) != 0 {
		return nil, errors.New("takes no arguments")
	}
	raw, err := cl.agentCard(ctx, cfg)
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}
	return v, nil
}

func getTask(ctx context.Context, cl *client, cfg config, p callParams) (any, error) {
	id, ok := p.stringArg("id", 0)
	if !ok || id == "" {
		return nil, errors.New("requires a string task id as its first argument")
	}
	historyLength, _ := p.intArg("history_length", 1)
	raw, err := cl.getTask(ctx, cfg, id, historyLength)
	if err != nil {
		return nil, err
	}
	return normalizeResult(raw)
}

func cancelTask(ctx context.Context, cl *client, cfg config, p callParams) (any, error) {
	id, ok := p.stringArg("id", 0)
	if !ok || id == "" {
		return nil, errors.New("requires a string task id as its first argument")
	}
	raw, err := cl.cancelTask(ctx, cfg, id)
	if err != nil {
		return nil, err
	}
	return normalizeResult(raw)
}

// normalizeResult turns a raw message/send or tasks/get result into an
// ordinary mhl object, and rejects a task waiting on input from the caller.
//
//	message → {kind: "message", text, parts, message_id, context_id}
//	task    → {kind: "task", task_id, context_id, state, text, artifacts, history, status}
//
// A task's text is its artifacts' text parts, then its status message's, one
// per line.
func normalizeResult(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	kind, state, id := inspect(raw)
	if isInterruptedState(state) {
		return nil, fmt.Errorf("remote agent is waiting on additional input (task state %q); mhl's A2A client cannot supply it", state)
	}

	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf("decoding result: %w", err)
	}
	obj, _ := decoded.(map[string]any)
	if obj == nil {
		return decoded, nil
	}

	if kind == "message" {
		return map[string]any{
			"kind":       "message",
			"text":       concatText(obj["parts"]),
			"parts":      obj["parts"],
			"message_id": obj["messageId"],
			"context_id": obj["contextId"],
		}, nil
	}

	var text strings.Builder
	if arts, ok := obj["artifacts"].([]any); ok {
		for _, a := range arts {
			if am, ok := a.(map[string]any); ok {
				appendText(&text, am["parts"])
			}
		}
	}
	status, _ := obj["status"].(map[string]any)
	if sm, ok := status["message"].(map[string]any); ok {
		appendText(&text, sm["parts"])
	}
	if state == "" {
		state, _ = status["state"].(string)
	}
	if id == "" {
		id, _ = obj["id"].(string)
	}
	return map[string]any{
		"kind":       "task",
		"task_id":    id,
		"context_id": obj["contextId"],
		"state":      state,
		"text":       strings.TrimSpace(text.String()),
		"artifacts":  obj["artifacts"],
		"history":    obj["history"],
		"status":     obj["status"],
	}, nil
}

func concatText(parts any) string {
	var b strings.Builder
	appendText(&b, parts)
	return strings.TrimSpace(b.String())
}

func appendText(b *strings.Builder, parts any) {
	list, ok := parts.([]any)
	if !ok {
		return
	}
	for _, p := range list {
		pm, ok := p.(map[string]any)
		if !ok {
			continue
		}
		if t, ok := pm["text"].(string); ok && t != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(t)
		}
	}
}

// newMessageID returns a fresh id for an outgoing message: 16 random bytes,
// hex-encoded.
func newMessageID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "mhl-" + strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf[:])
}

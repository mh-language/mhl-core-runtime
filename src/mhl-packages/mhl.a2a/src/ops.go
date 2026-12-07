package main

// The four operations of `extension a2a X { ... }` — send, agent_card,
// get_task, cancel — over the client in client.go, and the projection of a
// raw A2A result onto the plain object a program reads (normalizeResult).
//
// The host prefixes every error with "<Name>.<operation>: ", so the messages
// here start after it: a failure reads exactly as it did from the runtime's
// built-in (`Translator.send: a2a: call "message/send" to agent ...`).
//
// With `on_error: "result"` a failure the agent or the network caused is
// returned instead, as {kind: "error", ...} (errorResult): an extension error
// reaches the program only as text (`catch (e)` binds a string), so this is
// how a program reads its code.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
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

// configFrom projects the declaration's properties onto a config. A url or a
// header of the wrong type is ignored, as the built-in ignored it (`url`
// missing is reported by the call: "no url configured"); a duration that is
// not one is an error, since falling back to its default would hide it.
func configFrom(p callParams) (config, error) {
	cfg := config{Name: p.Declaration.Name, Headers: map[string]string{}}
	for _, prop := range p.Declaration.Props {
		var err error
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
		case "timeout":
			cfg.Timeout, err = durationOf("property timeout", prop.Value)
		case "poll_interval":
			cfg.PollInterval, err = durationOf("property poll_interval", prop.Value)
		case "poll_timeout":
			cfg.PollTimeout, err = durationOf("property poll_timeout", prop.Value)
		}
		if err != nil {
			return config{}, err
		}
	}
	return cfg, nil
}

// durationOf reads a duration: a duration literal (`timeout: 10s`), which
// the host evaluates to a Go time.Duration and so arrives as a JSON number of
// nanoseconds, or a string ("10s", e.g. from env(...)). 0 means "use the
// default", and so do null and a blank string (an `env("X", default: "")`
// left unset); a negative value, a string that is not a duration and any
// other type are errors. what names the value in the error.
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

// signature is what one operation accepts: its positional parameters, in
// order (each may also be passed by name), and the options it takes by name
// only. method is the A2A method an error value names.
type signature struct {
	method     string
	positional []string
	named      []string
	run        func(context.Context, *client, config, callParams) (any, error)
}

var operations = map[string]signature{
	"send":       {"message/send", []string{"message", "context"}, []string{"skill", "input", "metadata", "wait", "timeout", "on_error"}, send},
	"get_task":   {"tasks/get", []string{"id", "history_length"}, []string{"timeout", "on_error"}, getTask},
	"cancel":     {"tasks/cancel", []string{"id"}, []string{"timeout", "on_error"}, cancelTask},
	"agent_card": {"agent_card", nil, []string{"timeout", "on_error"}, agentCard},
}

// check refuses an argument the operation does not take: an unknown name, or
// more positional arguments than it has — a typo such as `wiat: false` would
// otherwise be ignored and the call would wait.
func (sig signature) check(p callParams) error {
	if len(p.Args) > len(sig.positional) {
		if len(sig.positional) == 0 {
			return errors.New("takes no arguments")
		}
		return fmt.Errorf("takes at most %d positional argument(s) (%s); pass %s by name",
			len(sig.positional), strings.Join(sig.positional, ", "), strings.Join(sig.named, ", "))
	}
	for name := range p.NamedArgs {
		if !slices.Contains(sig.positional, name) && !slices.Contains(sig.named, name) {
			return fmt.Errorf("unknown argument %q; it takes %s", name, strings.Join(append(slices.Clone(sig.positional), sig.named...), ", "))
		}
	}
	return nil
}

// operation runs one call against cl. With `on_error: "result"`, a failure
// the remote agent or the network caused comes back as errorResult's value;
// an argument or declaration mistake, and a call the host cancelled, still
// raise. A `timeout:` given by name replaces the declaration's for this call.
func operation(ctx context.Context, cl *client, p callParams) (any, error) {
	sig, ok := operations[p.Operation]
	if !ok {
		return nil, fmt.Errorf("a2a %q has no method %q", p.Declaration.Name, p.Operation)
	}
	if err := sig.check(p); err != nil {
		return nil, err
	}
	cfg, err := configFrom(p)
	if err != nil {
		return nil, err
	}
	if v, given := p.NamedArgs["timeout"]; given {
		d, err := durationOf("timeout", v)
		if err != nil {
			return nil, err
		}
		if d > 0 {
			cfg.Timeout = d
		}
	}
	asResult, err := onErrorResult(p)
	if err != nil {
		return nil, err
	}
	res, err := sig.run(ctx, cl, cfg, p)
	if err != nil && asResult && ctx.Err() == nil {
		if v, ok := errorResult(sig.method, err); ok {
			return v, nil
		}
	}
	return res, err
}

// onErrorResult reads `on_error:`: "error" (the default, also for null)
// raises a failure, "result" returns it as a value. The pair of values is
// cmd.exec's `on_timeout:`.
func onErrorResult(p callParams) (bool, error) {
	v, ok := p.NamedArgs["on_error"]
	if !ok || v == nil {
		return false, nil
	}
	switch v {
	case "error":
		return false, nil
	case "result":
		return true, nil
	}
	if s, isStr := v.(string); isStr {
		return false, fmt.Errorf("on_error must be \"error\" or \"result\", got %q", s)
	}
	return false, fmt.Errorf("on_error must be \"error\" or \"result\", got %s", typeName(v))
}

// errorResult is the value `on_error: "result"` returns for a failure the
// remote agent or the network caused (an *a2aError with a Reason, or a task
// stopped waiting on input), and false for any other error, which raises.
// Every field is always present:
//
//	{kind: "error", method, reason, code, http_status, message, task_id, state}
//
// code is the JSON-RPC error code, the HTTP status, or 0 (a2aError.Code);
// message is the text the raised error would carry.
func errorResult(method string, err error) (map[string]any, bool) {
	value := func(method, reason string, code, status int, taskID, state string) map[string]any {
		return map[string]any{
			"kind":        "error",
			"method":      method,
			"reason":      reason,
			"code":        code,
			"http_status": status,
			"message":     err.Error(),
			"task_id":     nullIfEmpty(taskID),
			"state":       nullIfEmpty(state),
		}
	}
	var ae *a2aError
	if errors.As(err, &ae) && ae.Reason != "" {
		return value(ae.Method, ae.Reason, ae.Code, ae.HTTPStatus, ae.TaskID, ae.State), true
	}
	var ie *interruptedError
	if errors.As(err, &ie) {
		return value(method, "interrupted", 0, 0, ie.TaskID, ie.State), true
	}
	return nil, false
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func typeName(v any) string {
	switch v.(type) {
	case bool:
		return "bool"
	case float64:
		return "number"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	default:
		return fmt.Sprintf("%T", v)
	}
}

// send issues message/send. The text part is `message`, or the skill's name
// when only `skill:` is given; `skill:`, `input:` and `metadata:` become the
// message's metadata, where `mhl serve a2a` reads the skill to run and its
// inputs. `wait: false` returns the task as message/send left it (usually
// submitted or working), for the caller to follow with get_task; otherwise
// a task is polled until it ends.
//
// A waiting send asks the agent to hold message/send until the task ends
// (configuration.blocking), unless a timeout is set: a held request lasts as
// long as the task, so it could not keep within the deadline of each request.
// The send then returns at once and the task is followed with tasks/get.
func send(ctx context.Context, cl *client, cfg config, p callParams) (any, error) {
	metadata, err := sendMetadata(p)
	if err != nil {
		return nil, err
	}
	message := ""
	if v, given := p.arg("message", 0); given && v != nil {
		s, ok := v.(string)
		if !ok || s == "" {
			return nil, errors.New("requires a non-empty string message as its first argument")
		}
		message = s
	}
	if message == "" {
		skill, _ := metadata["skill"].(string)
		if skill == "" {
			return nil, errors.New("requires a non-empty string message as its first argument")
		}
		message = skill
	}
	contextID, _ := p.stringArg("context", 1)
	wait := true
	if v, given := p.NamedArgs["wait"]; given && v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("wait must be a bool, got %s", typeName(v))
		}
		wait = b
	}

	msg := map[string]any{
		"messageId": newMessageID(),
		"role":      "user",
		"parts":     []any{map[string]any{"kind": "text", "text": message}},
	}
	if contextID != "" {
		msg["contextId"] = contextID
	}
	if len(metadata) > 0 {
		msg["metadata"] = metadata
	}
	params := map[string]any{
		"message":       msg,
		"configuration": map[string]any{"blocking": wait && cfg.Timeout == 0},
	}
	var raw json.RawMessage
	if wait {
		raw, err = cl.sendAndWait(ctx, cfg, params)
	} else {
		raw, err = cl.sendMessage(ctx, cfg, params)
	}
	if err != nil {
		return nil, err
	}
	return normalizeResult(raw)
}

// sendMetadata builds message.metadata from `metadata:` (copied as is), then
// `skill:` and `input:` into its "skill" and "input" keys. Naming a key both
// ways is refused rather than one silently winning.
func sendMetadata(p callParams) (map[string]any, error) {
	meta := map[string]any{}
	if v, ok := p.NamedArgs["metadata"]; ok && v != nil {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("metadata must be an object, got %s", typeName(v))
		}
		for k, val := range m {
			meta[k] = val
		}
	}
	if v, ok := p.NamedArgs["skill"]; ok && v != nil {
		s, ok := v.(string)
		if !ok || s == "" {
			return nil, errors.New("skill must be a non-empty string")
		}
		if _, dup := meta["skill"]; dup {
			return nil, errors.New("skill is given twice: as skill: and in metadata")
		}
		meta["skill"] = s
	}
	if v, ok := p.NamedArgs["input"]; ok && v != nil {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("input must be an object, got %s", typeName(v))
		}
		if _, dup := meta["input"]; dup {
			return nil, errors.New("input is given twice: as input: and in metadata")
		}
		meta["input"] = m
	}
	return meta, nil
}

func agentCard(ctx context.Context, cl *client, cfg config, p callParams) (any, error) {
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

// interruptedError is a task stopped waiting on input this client cannot
// supply (input-required, auth-required).
type interruptedError struct {
	TaskID string
	State  string
}

func (e *interruptedError) Error() string {
	return fmt.Sprintf("remote agent is waiting on additional input (task state %q); mhl's A2A client cannot supply it", e.State)
}

// normalizeResult turns a raw message/send or tasks/get result into an
// ordinary mhl object, and rejects a task waiting on input from the caller.
//
//	message → {kind: "message", text, data, parts, message_id, context_id}
//	task    → {kind: "task", task_id, context_id, state, text, data, artifacts, history, status}
//
// A task's text is its artifacts' text parts, then its status message's, one
// per line. data is the first data part's object, in the same order (a
// message: its parts), or null: a typed result such as `mhl serve a2a`'s.
func normalizeResult(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	kind, state, id := inspect(raw)
	if isInterruptedState(state) {
		return nil, &interruptedError{TaskID: id, State: state}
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
			"data":       firstData(obj["parts"]),
			"parts":      obj["parts"],
			"message_id": obj["messageId"],
			"context_id": obj["contextId"],
		}, nil
	}

	var text strings.Builder
	var data any
	if arts, ok := obj["artifacts"].([]any); ok {
		for _, a := range arts {
			if am, ok := a.(map[string]any); ok {
				appendText(&text, am["parts"])
				if data == nil {
					data = firstData(am["parts"])
				}
			}
		}
	}
	status, _ := obj["status"].(map[string]any)
	if sm, ok := status["message"].(map[string]any); ok {
		appendText(&text, sm["parts"])
		if data == nil {
			data = firstData(sm["parts"])
		}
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
		"data":       data,
		"artifacts":  obj["artifacts"],
		"history":    obj["history"],
		"status":     obj["status"],
	}, nil
}

// firstData returns the `data` of the first data part in parts, or nil.
func firstData(parts any) any {
	list, _ := parts.([]any)
	for _, p := range list {
		if pm, ok := p.(map[string]any); ok && pm["kind"] == "data" {
			if d, ok := pm["data"]; ok {
				return d
			}
		}
	}
	return nil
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

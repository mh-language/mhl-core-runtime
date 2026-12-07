package main

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// declared builds the call params the host sends for `extension a2a <name>
// { ... }` with props, then operation(args...).
func declared(t *testing.T, name string, props map[string]any, operation string, args ...any) callParams {
	t.Helper()
	type prop struct {
		Name  string `json:"name"`
		Value any    `json:"value"`
	}
	var ps []prop
	for k, v := range props {
		ps = append(ps, prop{k, v})
	}
	raw, err := json.Marshal(map[string]any{
		"declaration": map[string]any{"kind": "a2a", "name": name, "props": ps},
		"operation":   operation,
		"args":        args,
	})
	if err != nil {
		t.Fatal(err)
	}
	var p callParams
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfigFromProperties(t *testing.T) {
	p := declared(t, "Agent", map[string]any{
		"url":           "http://agent/a2a",
		"headers":       map[string]any{"Authorization": "Bearer x", "X-Count": 3},
		"poll_interval": int64(5 * time.Millisecond), // a duration literal: nanoseconds
		"poll_timeout":  "2s",                        // a string, e.g. from env(...)
	}, "send", "hi")

	cfg, err := configFrom(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "Agent" || cfg.URL != "http://agent/a2a" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if !reflect.DeepEqual(cfg.Headers, map[string]string{"Authorization": "Bearer x"}) {
		t.Fatalf("headers = %v (a non-string header value is dropped, as before)", cfg.Headers)
	}
	if cfg.pollInterval() != 5*time.Millisecond || cfg.pollTimeout() != 2*time.Second {
		t.Fatalf("poll = %s / %s", cfg.pollInterval(), cfg.pollTimeout())
	}
}

func TestDurationDefaults(t *testing.T) {
	// Unset, zero and blank (an env("X", default: "") left unset) keep the default.
	for _, v := range []any{nil, float64(0), "", "  "} {
		if d, err := durationOf("timeout", v); err != nil || d != 0 {
			t.Errorf("durationOf(%#v) = %s, %v; want 0 (the default)", v, d, err)
		}
	}
	cfg, err := configFrom(declared(t, "A", map[string]any{"url": "u"}, "send"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.requestTimeout() != defaultTimeout || cfg.pollInterval() != defaultPollInterval || cfg.pollTimeout() != defaultPollTimeout {
		t.Fatalf("defaults = %s / %s / %s", cfg.requestTimeout(), cfg.pollInterval(), cfg.pollTimeout())
	}
}

func TestInvalidDurationIsAnError(t *testing.T) {
	cases := map[string]any{
		`"soon" is not a duration`:     "soon",
		"must not be negative":         "-1s",
		"must not be negative, got":    float64(-1),
		"must be a duration, got bool": true,
	}
	for want, v := range cases {
		if _, err := durationOf("timeout", v); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("durationOf(%#v) = %v, want an error containing %q", v, err, want)
		}
	}
	// A declaration's bad duration fails the call; it no longer falls back.
	for _, prop := range []string{"timeout", "poll_interval", "poll_timeout"} {
		_, err := operation(context.Background(), newClient(nil),
			declared(t, "A", map[string]any{"url": "http://agent", prop: "soon"}, "agent_card"))
		if err == nil || !strings.Contains(err.Error(), "property "+prop+`: "soon" is not a duration`) {
			t.Errorf("%s: soon → %v", prop, err)
		}
	}
}

func TestConfigFromTimeout(t *testing.T) {
	for _, v := range []any{float64(2 * time.Second), "2s", " 2s "} {
		cfg, err := configFrom(declared(t, "A", map[string]any{"url": "u", "timeout": v}, "send"))
		if err != nil || cfg.requestTimeout() != 2*time.Second {
			t.Errorf("timeout %#v → %s, %v; want 2s", v, cfg.requestTimeout(), err)
		}
	}
}

func TestNormalizeMessage(t *testing.T) {
	got, err := normalizeResult(json.RawMessage(`{"kind":"message","role":"agent","messageId":"m1","contextId":"c1",
		"parts":[{"kind":"text","text":" bonjour "},{"kind":"data","data":{}},{"kind":"text","text":"le monde"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	obj := got.(map[string]any)
	if obj["kind"] != "message" || obj["text"] != "bonjour \nle monde" || obj["message_id"] != "m1" || obj["context_id"] != "c1" {
		t.Fatalf("message = %v", obj)
	}
}

func TestNormalizeTask(t *testing.T) {
	got, err := normalizeResult(json.RawMessage(`{"kind":"task","id":"t1","contextId":"c1",
		"status":{"state":"completed","message":{"parts":[{"kind":"text","text":"status note"}]}},
		"artifacts":[{"parts":[{"kind":"text","text":"one"}]},{"parts":[{"kind":"text","text":"two"}]}],
		"history":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	obj := got.(map[string]any)
	if obj["kind"] != "task" || obj["task_id"] != "t1" || obj["state"] != "completed" || obj["context_id"] != "c1" {
		t.Fatalf("task = %v", obj)
	}
	if obj["text"] != "one\ntwo\nstatus note" {
		t.Fatalf("text = %q", obj["text"])
	}
	for _, k := range []string{"artifacts", "history", "status"} {
		if _, ok := obj[k]; !ok {
			t.Errorf("task is missing %q", k)
		}
	}
}

func TestNormalizeRejectsInterruptedTask(t *testing.T) {
	for _, state := range []string{"input-required", "auth-required"} {
		_, err := normalizeResult(json.RawMessage(`{"kind":"task","id":"t","status":{"state":"` + state + `"}}`))
		if err == nil || !strings.Contains(err.Error(), "waiting on additional input") || !strings.Contains(err.Error(), state) {
			t.Errorf("%s: err = %v", state, err)
		}
	}
}

func TestNormalizeEmptyAndNonObject(t *testing.T) {
	if v, err := normalizeResult(nil); v != nil || err != nil {
		t.Fatalf("empty = %v, %v", v, err)
	}
	if v, err := normalizeResult(json.RawMessage(`"plain"`)); v != "plain" || err != nil {
		t.Fatalf("string = %v, %v", v, err)
	}
}

// Argument errors read, after the host's "<Name>.<op>: " prefix, like the
// built-in's.
func TestOperationArgumentErrors(t *testing.T) {
	cl := newClient(nil)
	props := map[string]any{"url": "http://127.0.0.1:1"}
	cases := []struct {
		op   string
		args []any
		want string
	}{
		{"send", nil, "requires a non-empty string message"},
		{"send", []any{""}, "requires a non-empty string message"},
		{"send", []any{42.0}, "requires a non-empty string message"},
		{"get_task", nil, "requires a string task id"},
		{"cancel", []any{1.0}, "requires a string task id"},
		{"agent_card", []any{"x"}, "takes no arguments"},
		{"stream", nil, `a2a "A" has no method "stream"`},
	}
	for _, c := range cases {
		_, err := operation(context.Background(), cl, declared(t, "A", props, c.op, c.args...))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s(%v): err = %v, want %q", c.op, c.args, err, c.want)
		}
	}
}

func TestNamedArgumentsWin(t *testing.T) {
	p := declared(t, "A", nil, "get_task", "positional")
	p.NamedArgs = map[string]any{"id": "named", "history_length": 2.0}
	if id, _ := p.stringArg("id", 0); id != "named" {
		t.Fatalf("id = %q", id)
	}
	if n, ok := p.intArg("history_length", 1); !ok || n != 2 {
		t.Fatalf("history_length = %d, %v", n, ok)
	}
}

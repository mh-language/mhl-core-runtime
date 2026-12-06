package main

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"
)

// declCaller sends calls to s the way the runtime does: each one carries its
// declaration's name and resolved properties.
func declCaller(t *testing.T, s *server) func(name string, props map[string]any, op string, args ...any) rpc {
	t.Helper()
	n := 0
	return func(name string, props map[string]any, op string, args ...any) rpc {
		n++
		var list []map[string]any
		for k, v := range props {
			list = append(list, map[string]any{"name": k, "value": v})
		}
		params, _ := json.Marshal(map[string]any{
			"declaration": map[string]any{"kind": "state", "name": name, "props": list},
			"operation":   op, "args": args,
		})
		return s.handleCall(rpc{ID: json.RawMessage(strconv.Itoa(n)), Params: params})
	}
}

func mustResult(t *testing.T, r rpc) any {
	t.Helper()
	if r.Error != nil {
		t.Fatal(r.Error.Message)
	}
	return r.Result
}

func TestDeclConfigKey(t *testing.T) {
	decl := func(props map[string]any) callParams {
		var p callParams
		for k, v := range props {
			p.Declaration.Props = append(p.Declaration.Props, struct {
				Name  string `json:"name"`
				Value any    `json:"value"`
			}{k, v})
		}
		return p
	}
	key := func(props map[string]any) string {
		cfg, _, err := declConfig(decl(props))
		if err != nil {
			t.Fatal(err)
		}
		return cfg.key()
	}
	base := key(map[string]any{"url": "redis://h:6379/0"})
	if base != key(map[string]any{"url": "redis://h:6379/0", "log": "x.jsonl"}) {
		t.Error("the wire-trace path must not split a client")
	}
	if base != key(map[string]any{"addr": "h:6379", "db": 0.0}) {
		t.Error("url and addr/db resolving to the same server must share a client")
	}
	for _, other := range []map[string]any{
		{"url": "redis://h:6379/1"},
		{"url": "redis://other:6379/0"},
		{"url": "redis://u:pw@h:6379/0"},
		{"url": "redis://h:6379/0", "key_prefix": "app/"},
		{"url": "redis://h:6379/0", "read_timeout": "2s"},
	} {
		if key(other) == base {
			t.Errorf("%v shares a client key with {url: redis://h:6379/0}", other)
		}
	}
	for _, bad := range []map[string]any{{"url": "http://h"}, {"dial_timeout": "soon"}} {
		if _, _, err := declConfig(decl(bad)); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

// TestLiveDeclarationsKeepTheirOwnStore runs only when MHL_REDIS_TEST_ADDR is
// set, like TestLiveRedis: two declarations on two dbs, and two with
// different key prefixes on one, each read back only their own values; an
// unreachable server fails only its own declaration's calls.
func TestLiveDeclarationsKeepTheirOwnStore(t *testing.T) {
	addr := os.Getenv("MHL_REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("set MHL_REDIS_TEST_ADDR (host:port) to run the live Redis test")
	}
	s := newServer()
	call := declCaller(t, s)
	um := map[string]any{"addr": addr, "db": 1.0, "key_prefix": "decl/"}
	dois := map[string]any{"addr": addr, "db": 2.0, "key_prefix": "decl/"}
	tres := map[string]any{"addr": addr, "db": 1.0, "key_prefix": "decl/tres/"}
	t.Cleanup(func() {
		for _, d := range []map[string]any{um, dois, tres} {
			call("Cleanup", d, "delete", "k")
		}
		s.shutdown("test")
	})

	mustResult(t, call("Um", um, "put", "k", "um"))
	mustResult(t, call("Dois", dois, "put", "k", "dois"))
	mustResult(t, call("Tres", tres, "put", "k", "tres"))
	for _, c := range []struct {
		name  string
		props map[string]any
		want  string
	}{{"Um", um, "um"}, {"Dois", dois, "dois"}, {"Tres", tres, "tres"}} {
		if got := mustResult(t, call(c.name, c.props, "get", "k")); got != c.want {
			t.Errorf("%s reads %v, want %q", c.name, got, c.want)
		}
	}
	if got := s.stores.size(); got != 3 {
		t.Errorf("%d clients for 3 configurations", got)
	}

	bad := map[string]any{"addr": "127.0.0.1:1", "dial_timeout": "200ms"}
	for i := 0; i < 2; i++ { // not cached: each call tries again
		if r := call("Bad", bad, "get", "k"); r.Error == nil {
			t.Fatal("an unreachable server answered")
		}
	}
	if got := mustResult(t, call("Um", um, "get", "k")); got != "um" {
		t.Errorf("after a failed declaration, Um reads %v", got)
	}
}

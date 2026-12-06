package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
)

// declCaller sends calls to s the way the runtime does: each one carries its
// declaration's name and resolved properties.
func declCaller(t *testing.T, s *store) func(name string, props map[string]any, op string, args ...any) rpc {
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
	key := func(props map[string]any) string {
		var p callParams
		for k, v := range props {
			p.Declaration.Props = append(p.Declaration.Props, struct {
				Name  string `json:"name"`
				Value any    `json:"value"`
			}{k, v})
		}
		cfg, _ := declConfig(p)
		return cfg.key()
	}
	base := key(map[string]any{"path": "a.db"})
	if base != key(map[string]any{"path": "a.db", "log": "x.jsonl"}) {
		t.Error("the wire-trace path must not split a database handle")
	}
	for _, other := range []map[string]any{
		{"path": "b.db"},
		{"path": "a.db", "table": "other"},
		{"path": "a.db", "prefix": "p/"},
		{"path": "a.db", "journal_mode": "DELETE"},
		{"path": "a.db", "busy_timeout_ms": 100.0},
		{"path": "a.db", "auto_migrate": false},
	} {
		if key(other) == base {
			t.Errorf("%v shares a handle key with {path: a.db}", other)
		}
	}
}

// Two declarations on two files, and two on one file with different
// prefixes, each read back only their own values; a declaration that cannot
// open fails its own calls without stopping the others, and is retried.
func TestDeclarationsKeepTheirOwnStore(t *testing.T) {
	dir := t.TempDir()
	s := newStore()
	t.Cleanup(func() { s.shutdown("test") })
	call := declCaller(t, s)

	um := map[string]any{"path": filepath.Join(dir, "um.db")}
	dois := map[string]any{"path": filepath.Join(dir, "dois.db")}
	tres := map[string]any{"path": filepath.Join(dir, "um.db"), "prefix": "tres/"}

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
		t.Errorf("%d handles for 3 configurations", got)
	}

	// The value really is in dois.db, not in the file the first call opened.
	ctx := context.Background()
	direct, err := newSQLiteStore(ctx, sqliteConfig{Path: filepath.Join(dir, "dois.db"), AutoMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	raw, ok, err := direct.get(ctx, "k")
	direct.close()
	if err != nil || !ok || string(raw) != `"dois"` {
		t.Fatalf("dois.db holds %s (ok=%v, err=%v), want \"dois\"", raw, ok, err)
	}

	// Um sees its own key and Tres's prefixed one; Tres sees only its own.
	if got := mustResult(t, call("Um", um, "list", "")); !reflect.DeepEqual(got, []string{"k", "tres/k"}) {
		t.Errorf("Um lists %v", got)
	}
	if got := mustResult(t, call("Tres", tres, "list", "")); !reflect.DeepEqual(got, []string{"k"}) {
		t.Errorf("Tres lists %v", got)
	}

	bad := map[string]any{"path": filepath.Join(dir, "bad.db"), "table": "no-dashes"}
	for i := 0; i < 2; i++ { // not cached: each call tries again
		if r := call("Bad", bad, "get", "k"); r.Error == nil {
			t.Fatal("a declaration with an invalid table answered")
		}
	}
	if got := mustResult(t, call("Um", um, "get", "k")); got != "um" {
		t.Errorf("after a failed declaration, Um reads %v", got)
	}
}

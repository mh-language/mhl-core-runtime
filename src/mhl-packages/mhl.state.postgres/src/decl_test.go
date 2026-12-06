package main

import (
	"context"
	"encoding/json"
	"os"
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
	base := key(map[string]any{"dsn": "postgres://h/um"})
	if base != key(map[string]any{"dsn": "postgres://h/um", "log": "x.jsonl"}) {
		t.Error("the wire-trace path must not split a pool")
	}
	for _, other := range []map[string]any{
		{"dsn": "postgres://h/dois"},
		{"dsn": "postgres://h/um", "table": "other"},
		{"dsn": "postgres://h/um", "prefix": "p/"},
		{"dsn": "postgres://h/um", "max_conns": 2.0},
		{"dsn": "postgres://h/um", "statement_timeout": "2s"},
		{"dsn": "postgres://h/um", "auto_migrate": false},
	} {
		if key(other) == base {
			t.Errorf("%v shares a pool key with {dsn: um}", other)
		}
	}
	if _, _, err := declConfig(decl(map[string]any{"statement_timeout": "soon"})); err == nil {
		t.Error("a bad statement_timeout was accepted")
	}
}

// TestLiveDeclarationsKeepTheirOwnStore runs only when MHL_PG_TEST_DSN is set,
// like TestRoundTripAgainstRealPostgres: two declarations on two tables, and
// two on one table with different prefixes, each read back only their own
// values; a declaration whose database is unreachable fails its own calls —
// the sidecar no longer exits — while the others keep working.
func TestLiveDeclarationsKeepTheirOwnStore(t *testing.T) {
	dsn := os.Getenv("MHL_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("set MHL_PG_TEST_DSN to run the live Postgres test")
	}
	s := newStore()
	call := declCaller(t, s)
	um := map[string]any{"dsn": dsn, "table": "mhl_decl_um"}
	dois := map[string]any{"dsn": dsn, "table": "mhl_decl_dois"}
	tres := map[string]any{"dsn": dsn, "table": "mhl_decl_um", "prefix": "tres/"}
	t.Cleanup(func() {
		s.shutdown("test")
		ctx := context.Background()
		if pg, err := newPGStore(ctx, pgConfig{DSN: dsn}); err == nil {
			_, _ = pg.pool.Exec(ctx, "DROP TABLE IF EXISTS mhl_decl_um, mhl_decl_dois")
			pg.close()
		}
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
	if got := mustResult(t, call("Um", um, "list", "")); !reflect.DeepEqual(got, []string{"k", "tres/k"}) {
		t.Errorf("Um lists %v", got)
	}
	if got := mustResult(t, call("Tres", tres, "list", "")); !reflect.DeepEqual(got, []string{"k"}) {
		t.Errorf("Tres lists %v", got)
	}
	if got := s.stores.size(); got != 3 {
		t.Errorf("%d pools for 3 configurations", got)
	}

	bad := map[string]any{"dsn": "postgres://mhl@127.0.0.1:1/none?sslmode=disable&connect_timeout=1"}
	for i := 0; i < 2; i++ { // not cached: each call tries again
		if r := call("Bad", bad, "get", "k"); r.Error == nil {
			t.Fatal("an unreachable database answered")
		}
	}
	if got := mustResult(t, call("Um", um, "get", "k")); got != "um" {
		t.Errorf("after a failed declaration, Um reads %v", got)
	}
}

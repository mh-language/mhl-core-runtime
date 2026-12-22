package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func dumped(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(dump(reflect.ValueOf(v), nil))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDumpLeavesZeroFieldsOut(t *testing.T) {
	type inner struct {
		A int
		B string
	}
	type outer struct {
		X      *inner
		Y      []int
		Z      map[string]int
		F      func()
		hidden int
	}
	got := dumped(t, outer{X: &inner{A: 1}, Z: map[string]int{"b": 2, "a": 1}, hidden: 3})
	if want := `{"X":{"A":1},"Z":{"a":1,"b":2}}`; got != want {
		t.Fatalf("dump = %s, want %s", got, want)
	}
}

func TestDumpKeepsZeroElements(t *testing.T) {
	if got, want := dumped(t, []int{0, 1, 0}), `[0,1,0]`; got != want {
		t.Fatalf("dump = %s, want %s", got, want)
	}
}

func TestDumpStopsAtACycle(t *testing.T) {
	type node struct {
		Next *node
		N    int
	}
	n := &node{N: 1}
	n.Next = n
	if got, want := dumped(t, n), `{"N":1,"Next":"\u003ccycle\u003e"}`; got != want {
		t.Fatalf("dump = %s, want %s", got, want)
	}
}

// TestProbeReportsEverything checks that a full probe of a small program
// fills every section regress.py compares, so an empty one cannot pass for
// "no difference".
func TestProbeReportsEverything(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.mh")
	src := "workflow Hello {\n    input name: string = \"world\"\n    step Greet {\n        log.info(\"hello ${name}\")\n    }\n}\n"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	r := probe(path, true)
	if r["error"] != nil {
		t.Fatalf("parse error: %v", r["error"])
	}
	ast, _ := r["ast"].(map[string]any)
	if len(ast) == 0 {
		t.Fatalf("no program: %v", r["ast"])
	}
	if g, _ := r["graph"].(map[string]any); g["workflows"] == nil {
		t.Fatalf("no graph: %v", r["graph"])
	}
	ps, _ := r["pipelines"].(map[string]any)
	hello, _ := ps["Hello"].(map[string]any)
	if hello["digest"] == "" || hello["pipeline"] == nil {
		t.Fatalf("no digest or projection for Hello: %v", ps)
	}
	missing, _ := ps["no such pipeline"].(map[string]any)
	if missing["error"] == nil {
		t.Fatalf("an undeclared pipeline was found: %v", missing)
	}
}

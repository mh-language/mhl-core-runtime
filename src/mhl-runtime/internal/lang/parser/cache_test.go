package parser

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// withParseCache points the cache at a fresh directory and counts the parses
// ParseCached does itself.
func withParseCache(t *testing.T) (dir string, parses *int) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the parse cache is off on " + runtime.GOOS)
	}
	dir = t.TempDir()
	t.Setenv(CacheEnv, dir)
	n := 0
	prev := parseUncached
	parseUncached = func(src string) (*ast.Program, error) { n++; return prev(src) }
	t.Cleanup(func() { parseUncached = prev })
	return dir, &n
}

// records lists the records in dir.
func records(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

var indexes = regexp.MustCompile(`\[\d+\]`)

// sharedPointers lists every pointer of prog reached by more than one path,
// each as "path == first path", indexes kept.
func sharedPointers(prog *ast.Program) []string {
	type key struct {
		p uintptr
		t reflect.Type
	}
	seen := map[key]string{}
	var out []string
	var walk func(v reflect.Value, path string)
	walk = func(v reflect.Value, path string) {
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() {
				return
			}
			k := key{v.Pointer(), v.Type()}
			if first, ok := seen[k]; ok {
				out = append(out, path+" == "+first)
				return
			}
			seen[k] = path
			walk(v.Elem(), path)
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem(), path)
			}
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				walk(v.Field(i), path+"."+v.Type().Field(i).Name)
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i), fmt.Sprintf("%s[%d]", path, i))
			}
		case reflect.Map:
			it := v.MapRange()
			for it.Next() {
				walk(it.Value(), path+"{"+fmt.Sprint(it.Key())+"}")
			}
		}
	}
	walk(reflect.ValueOf(prog), "Program")
	slices.Sort(out)
	return out
}

// roundTrip writes prog as a record would and reads it back.
func roundTrip(t *testing.T, prog *ast.Program) *ast.Program {
	t.Helper()
	b, err := json.Marshal(cacheRecord{Version: cacheRecordVersion, Program: prog})
	if err != nil {
		t.Fatal(err)
	}
	var rec cacheRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	linkShared(rec.Program)
	return rec.Program
}

// TestCacheRecordRoundTrip reads back, from a record, every program of the
// repository Parse parses: the same program, sharing the same nodes.
func TestCacheRecordRoundTrip(t *testing.T) {
	kinds := map[string]bool{}
	forEachRepoSource(t, func(name, src string) {
		prog, err := Parse(src)
		if err != nil {
			return
		}
		got := roundTrip(t, prog)
		if !reflect.DeepEqual(got, prog) {
			t.Errorf("%s: the program read back differs from the one parsed", name)
			return
		}
		want := sharedPointers(prog)
		if shared := sharedPointers(got); !slices.Equal(shared, want) {
			t.Errorf("%s: shared nodes\n got %v\nwant %v", name, shared, want)
		}
		for _, s := range want {
			kinds[indexes.ReplaceAllString(s, "[]")] = true
		}
	})
	// The two kinds of sharing linkShared restores must be in the corpus, or
	// the comparison above checks nothing about them.
	for _, k := range []string{
		"Program.Decls[].Tool.Methods[] == Program.Decls[].Tool.Members[].Method",
		"Program.Decls[].Pipeline.Body[].Prop.OnParams[] == Program.Decls[].Pipeline.Body[].Prop.Value.Or.Head.Head.Head.Head.Head.Head.Operand.Primary.Lambda.Params[]",
	} {
		if !kinds[k] {
			t.Errorf("no program of the corpus shares %s", k)
		}
	}
}

const cachedSource = `
tool T {
    /// Doubles x.
    twice(x: number): number { return x * 2 }
}

workflow W {
    input n: number = 1
    var total = 0
    var label = ""

    on step_end(step) {
        log.info(step.name)
    }

    step S {
        total = T.twice(n)
    }
}
`

func TestParseCachedReusesARecord(t *testing.T) {
	dir, parses := withParseCache(t)
	file := filepath.Join(t.TempDir(), "w.mh")
	first, err := ParseCached(file, cachedSource)
	if err != nil {
		t.Fatal(err)
	}
	if len(records(t, dir)) != 1 {
		t.Fatalf("records after the first parse: %v", records(t, dir))
	}
	second, err := ParseCached(file, cachedSource)
	if err != nil {
		t.Fatal(err)
	}
	if *parses != 1 {
		t.Fatalf("parsed %d times, want once", *parses)
	}
	if !reflect.DeepEqual(second, first) {
		t.Fatal("the program read from the record differs from the one parsed")
	}
	if got, want := sharedPointers(second), sharedPointers(first); !slices.Equal(got, want) || len(want) != 2 {
		t.Fatalf("shared nodes %v, want %v (two)", got, want)
	}
	if second == first || second.Decls[0] == first.Decls[0] {
		t.Fatal("a record must give the caller a program of its own")
	}
}

func TestParseCachedRecordsEachFileOnce(t *testing.T) {
	dir, parses := withParseCache(t)
	file := filepath.Join(t.TempDir(), "w.mh")
	edited := strings.Replace(cachedSource, "var total = 0", "var total = 5", 1)
	for _, src := range []string{cachedSource, edited} {
		if _, err := ParseCached(file, src); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(records(t, dir)); n != 1 {
		t.Fatalf("%d records for one file, want the latest only", n)
	}
	// The edit's record replaced the first one: going back parses again.
	if _, err := ParseCached(file, cachedSource); err != nil {
		t.Fatal(err)
	}
	if *parses != 3 {
		t.Fatalf("parsed %d times, want 3", *parses)
	}
	// Another file is another record, even with the same source.
	if _, err := ParseCached(filepath.Join(t.TempDir(), "w.mh"), cachedSource); err != nil {
		t.Fatal(err)
	}
	if n := len(records(t, dir)); n != 2 {
		t.Fatalf("%d records for two files, want 2", n)
	}
}

func TestParseCachedRecordsNoFailure(t *testing.T) {
	dir, _ := withParseCache(t)
	file := filepath.Join(t.TempDir(), "w.mh")
	bad := "workflow W { step S { total = } }"
	_, want := Parse(bad)
	_, err := ParseCached(file, bad)
	if err == nil || want == nil || err.Error() != want.Error() {
		t.Fatalf("error %v, want Parse's %v", err, want)
	}
	// JSON would turn the invalid byte into U+FFFD: no record for it.
	if _, err := ParseCached(file, "workflow W { var s = \"\xff\" step S { } }"); err != nil {
		t.Fatal(err)
	}
	if r := records(t, dir); len(r) != 0 {
		t.Fatalf("records %v, want none", r)
	}
}

func TestParseCachedTrustsOnlyItsOwnRecords(t *testing.T) {
	dir, parses := withParseCache(t)
	file := filepath.Join(t.TempDir(), "w.mh")
	if _, err := ParseCached(file, cachedSource); err != nil {
		t.Fatal(err)
	}
	rec := records(t, dir)[0]
	info, err := os.Stat(rec)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("record mode %v, want 0600", perm)
	}
	if err := os.Chmod(rec, 0o620); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseCached(file, cachedSource); err != nil {
		t.Fatal(err)
	}
	if *parses != 2 {
		t.Fatal("a record its group can write was read")
	}
	// The parse that refused it wrote a record of its own in its place.
	if info, err := os.Stat(rec); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("record not replaced: %v %v", info, err)
	}
}

func TestParseCachedSkipsABrokenRecord(t *testing.T) {
	dir, parses := withParseCache(t)
	file := filepath.Join(t.TempDir(), "w.mh")
	c, ok := cacheEntry(file, cachedSource)
	if !ok {
		t.Fatal("no cache entry")
	}
	if err := os.WriteFile(c.path, []byte(`{"version": 1, "program": {"Decls": [{"Tool": `), 0o600); err != nil {
		t.Fatal(err)
	}
	stale, _ := json.Marshal(cacheRecord{Version: cacheRecordVersion + 1, Program: &ast.Program{}})
	for _, b := range [][]byte{nil, stale} {
		if b != nil {
			if err := os.WriteFile(c.path, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		prog, err := ParseCached(file, cachedSource)
		if err != nil {
			t.Fatal(err)
		}
		if len(prog.Decls) != 2 {
			t.Fatalf("program of %d declarations, want 2", len(prog.Decls))
		}
	}
	if *parses != 2 || len(records(t, dir)) != 1 {
		t.Fatalf("parses %d, records %v", *parses, records(t, dir))
	}
}

func TestParseCachedTellsBinariesApart(t *testing.T) {
	_, parses := withParseCache(t)
	file := filepath.Join(t.TempDir(), "w.mh")
	if _, err := ParseCached(file, cachedSource); err != nil {
		t.Fatal(err)
	}
	prev := binaryIdentity
	binaryIdentity = func() string { return "another build" }
	t.Cleanup(func() { binaryIdentity = prev })
	if _, err := ParseCached(file, cachedSource); err != nil {
		t.Fatal(err)
	}
	if *parses != 2 {
		t.Fatal("a record of another build was read")
	}
}

func TestParseCachedDropsOldRecords(t *testing.T) {
	dir, _ := withParseCache(t)
	old := filepath.Join(dir, "0000000000000000-00000000000000000000000000000000.json")
	recent := filepath.Join(dir, "1111111111111111-11111111111111111111111111111111.json")
	for _, p := range []string{old, recent} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-cacheTTL - time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	// Ages are looked at by the first write of a process only.
	agesPruned.Store(true)
	if _, err := ParseCached(filepath.Join(t.TempDir(), "a.mh"), cachedSource); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("a write after the first looked at ages: %v", err)
	}
	agesPruned.Store(false)
	if _, err := ParseCached(filepath.Join(t.TempDir(), "w.mh"), cachedSource); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("a record older than %v was kept: %v", cacheTTL, err)
	}
	if _, err := os.Stat(recent); err != nil {
		t.Fatalf("a recent record was removed: %v", err)
	}
}

func TestParseCachedIsOffUnlessAllowed(t *testing.T) {
	for _, value := range []string{"off", "", "unset under go test"} {
		t.Run(value, func(t *testing.T) {
			dir, parses := withParseCache(t)
			if value == "unset under go test" {
				os.Unsetenv(CacheEnv)
			} else {
				t.Setenv(CacheEnv, value)
			}
			file := filepath.Join(t.TempDir(), "w.mh")
			for range 2 {
				if _, err := ParseCached(file, cachedSource); err != nil {
					t.Fatal(err)
				}
			}
			if *parses != 2 || len(records(t, dir)) != 0 {
				t.Fatalf("parses %d, records %v: the cache was on", *parses, records(t, dir))
			}
		})
	}
}

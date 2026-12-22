// Command probe is the in-process half of the language regression suite
// (tools/regress/regress.py, `make regress`). regress.py builds it twice:
// in this tree, and copied into the tree of an earlier release. It feeds
// both builds the same files and compares what they print.
//
// It prints one JSON object per file named on stdin, one path per line:
//
//	{"file", "error"}                         -mode parse, a source that does not parse
//	{"file", "ast"}                           -mode parse, the program
//	{"file", "error" | "ast", "lint", "graph", "merged", "pipelines"}   -mode full
//
// "ast" is the parsed program with every zero field left out (dump), so a
// field a later version adds, and leaves unset, changes nothing. "pipelines"
// holds, per pipeline, workflow and alias of the file with its imports
// resolved, the definition digest and the runtime's projection (FindPipeline),
// dumped the same way.
//
// It calls only what every release since v3.10.0 exports with the same
// signature: parser.Parse, lint.File, cli.Run, interpreter.ResolveImports,
// runtime.DefinitionDigest and runtime.FindPipeline. A change to one of those
// that breaks this file must keep it compiling against the older tree too,
// or regress.py cannot build the base.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
	"github.com/mh-language/mhl-core-runtime/internal/engine/interpreter"
	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

func main() {
	mode := flag.String("mode", "full", "parse: the program or its parse error; full: also lint, graph and pipelines")
	flag.Parse()
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<20)
	out := bufio.NewWriter(os.Stdout)
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	for in.Scan() {
		path := in.Text()
		if path == "" {
			continue
		}
		if err := enc.Encode(probe(path, *mode == "full")); err != nil {
			fmt.Fprintln(os.Stderr, "probe:", path, err)
			os.Exit(1)
		}
	}
	if err := out.Flush(); err != nil {
		fmt.Fprintln(os.Stderr, "probe:", err)
		os.Exit(1)
	}
}

func probe(path string, full bool) map[string]any {
	r := map[string]any{"file": path}
	src, err := os.ReadFile(path)
	if err != nil {
		r["error"] = "read: " + err.Error()
		return r
	}
	prog, err := parser.Parse(string(src))
	if err != nil {
		r["error"] = err.Error()
	} else {
		r["ast"] = dump(reflect.ValueOf(prog), nil)
	}
	if !full {
		return r
	}
	var findings []any
	for _, f := range lint.File(path) {
		findings = append(findings, dump(reflect.ValueOf(f), nil))
	}
	r["lint"] = findings
	r["graph"] = graph(path)
	r["merged"] = graph(path, "--merged")
	if prog != nil {
		r["pipelines"] = pipelines(path, string(src))
	}
	return r
}

// graph is `mhl graph path [flags]`: its JSON, or the error it returns.
func graph(path string, flags ...string) any {
	var buf bytes.Buffer
	if err := cli.Run(append([]string{"graph", path}, flags...), &buf); err != nil {
		return map[string]any{"error": err.Error(), "output": buf.String()}
	}
	var v any
	if err := json.Unmarshal(buf.Bytes(), &v); err != nil {
		return map[string]any{"output": buf.String()}
	}
	return v
}

// pipelines is every pipeline, workflow and alias of the file, plus a name
// no file declares, with its imports resolved as a run resolves them.
func pipelines(path, src string) any {
	prog, err := parser.Parse(src)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	r := map[string]any{}
	if err := interpreter.ResolveImports(abs, prog); err != nil {
		r["imports"] = err.Error()
	}
	names := []string{"no such pipeline"}
	for _, d := range prog.Decls {
		switch {
		case d == nil:
		case d.Pipeline != nil:
			names = append(names, d.Pipeline.Name)
		case d.Alias != nil:
			names = append(names, d.Alias.Name)
		}
	}
	for _, name := range names {
		e := map[string]any{"digest": runtime.DefinitionDigest(prog, name)}
		if p, err := runtime.FindPipeline(prog, name); err != nil {
			e["error"] = err.Error()
		} else {
			e["pipeline"] = dump(reflect.ValueOf(p), nil)
		}
		r[name] = e
	}
	return r
}

// dump turns v into plain JSON values: a struct into an object of its
// exported fields that are not zero, a map into an object with its keys in
// order, a pointer into what it points at. A pointer met again inside itself
// prints as "<cycle>", a func or channel as "<func>". Shared pointers are
// printed in full each time, so aliasing does not show; the parser's own
// tests check that.
func dump(v reflect.Value, path []uintptr) any {
	switch v.Kind() {
	case reflect.Invalid:
		return nil
	case reflect.Pointer:
		if v.IsNil() {
			return nil
		}
		p := v.Pointer()
		for _, q := range path {
			if q == p {
				return "<cycle>"
			}
		}
		return dump(v.Elem(), append(path, p))
	case reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return map[string]any{"<" + v.Elem().Type().String() + ">": dump(v.Elem(), path)}
	case reflect.Struct:
		t := v.Type()
		o := map[string]any{}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() || v.Field(i).IsZero() {
				continue
			}
			o[f.Name] = dump(v.Field(i), path)
		}
		return o
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			return nil
		}
		if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
			return fmt.Sprintf("%x", v.Bytes())
		}
		a := make([]any, v.Len())
		for i := range a {
			a[i] = dump(v.Index(i), path)
		}
		return a
	case reflect.Map:
		if v.IsNil() {
			return nil
		}
		keys := v.MapKeys()
		o := make(map[string]any, len(keys))
		for _, k := range keys {
			o[fmt.Sprint(k.Interface())] = dump(v.MapIndex(k), path)
		}
		return o
	case reflect.Func, reflect.Chan, reflect.UnsafePointer:
		if v.IsNil() {
			return nil
		}
		return "<func>"
	case reflect.Bool:
		return v.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint()
	case reflect.Float32, reflect.Float64:
		return v.Float()
	case reflect.String:
		return v.String()
	default:
		return fmt.Sprint(v)
	}
}

package runtime_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"testing"

	"github.com/alecthomas/participle/v2/lexer"
	"github.com/mh-language/mhl-core-runtime/internal/engine/interpreter"
	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

// TestDefinitionDigestMatchesOracle checks DefinitionDigest against
// oracleDigest, the implementation it replaced, kept verbatim below: for
// every pipeline, workflow and alias of every .mh file of the repository,
// with its imports resolved (prompt bodies and frontmatter loaded) where they
// resolve, the same digest. A checkpoint stamped by an older build must keep
// resuming.
func TestDefinitionDigestMatchesOracle(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "src", "mhl-runtime", "go.mod")); err != nil {
		t.Skip("not inside the mhl-lang repository")
	}
	checked, resolved := 0, 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "target", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		if ext := filepath.Ext(path); ext != ".mh" && ext != ".mhl" {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		prog, err := parser.Parse(string(src))
		if err != nil {
			return nil
		}
		if full, err := parser.Parse(string(src)); err == nil && interpreter.ResolveImports(path, full) == nil {
			prog = full
			resolved++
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
		rel, _ := filepath.Rel(root, path)
		for _, name := range names {
			if got, want := runtime.DefinitionDigest(prog, name), oracleDigest(prog, name); got != want {
				t.Errorf("%s, %s: digest %s, the oracle's %s", rel, name, got, want)
			}
			checked++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A clean checkout (CI's) holds about 410 digests of 330 files; a working
	// copy may hold more (ignored runs, scratch files), never fewer.
	if checked < 300 || resolved < 200 {
		t.Fatalf("checked only %d digests (%d resolved files): is the corpus still where this test looks?", checked, resolved)
	}
}

func oracleDigest(prog *ast.Program, pipeline string) string {
	h := sha256.New()
	runs := pipeline // the declaration whose steps run
	for _, d := range prog.Decls {
		if d != nil && d.Alias != nil && d.Alias.Name == pipeline {
			runs = d.Alias.Target
			if real, ok := prog.AliasMap()[runs]; ok {
				runs = real
			}
		}
	}
	for _, d := range prog.Decls {
		if d == nil {
			continue
		}
		if d.Test != nil || d.Eval != nil {
			continue
		}
		if d.Pipeline != nil && d.Pipeline.Name != runs {
			continue
		}
		if d.Alias != nil && d.Alias.Name != pipeline {
			continue
		}
		oracleHashValue(h, reflect.ValueOf(d))
	}
	return hex.EncodeToString(h.Sum(nil))
}

var oraclePositionType = reflect.TypeOf(lexer.Position{})

// oracleHashValue writes a deterministic, position-free encoding of v into h.
func oracleHashValue(h interface{ Write([]byte) (int, error) }, v reflect.Value) {
	if !v.IsValid() {
		h.Write([]byte("nil;"))
		return
	}
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface:
		if v.IsNil() {
			h.Write([]byte("nil;"))
			return
		}
		oracleHashValue(h, v.Elem())
	case reflect.Struct:
		if v.Type() == oraclePositionType {
			return // positions are not part of a program's meaning
		}
		t := v.Type()
		for i := 0; i < v.NumField(); i++ {
			if t.Field(i).PkgPath != "" {
				continue // unexported
			}
			// A field added to the AST after checkpoints already exist is
			// tagged `digest:"omitzero"`: left unset, it is hashed as if it
			// didn't exist, so a program that doesn't use it keeps the
			// digest an older build stamped and its checkpoints still resume.
			if t.Field(i).Tag.Get("digest") == "omitzero" && v.Field(i).IsZero() {
				continue
			}
			// `digest:"-"`: environment-dependent data loaded after parsing
			// (ast.Schema.Path — where the checkout lives), never meaning.
			if t.Field(i).Tag.Get("digest") == "-" {
				continue
			}
			h.Write([]byte(t.Field(i).Name))
			h.Write([]byte{':'})
			oracleHashValue(h, v.Field(i))
			h.Write([]byte{';'})
		}
	case reflect.Slice, reflect.Array:
		h.Write([]byte("[" + strconv.Itoa(v.Len()) + "]"))
		for i := 0; i < v.Len(); i++ {
			oracleHashValue(h, v.Index(i))
		}
	case reflect.Map:
		keys := v.MapKeys()
		sort.Slice(keys, func(a, b int) bool {
			return fmt.Sprint(keys[a].Interface()) < fmt.Sprint(keys[b].Interface())
		})
		for _, k := range keys {
			h.Write([]byte(fmt.Sprint(k.Interface())))
			h.Write([]byte{'='})
			oracleHashValue(h, v.MapIndex(k))
		}
	case reflect.String:
		h.Write([]byte(strconv.Quote(v.String())))
	case reflect.Bool:
		if v.Bool() {
			h.Write([]byte{'T'})
		} else {
			h.Write([]byte{'F'})
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		h.Write([]byte(strconv.FormatInt(v.Int(), 10)))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		h.Write([]byte(strconv.FormatUint(v.Uint(), 10)))
	case reflect.Float32, reflect.Float64:
		h.Write([]byte(strconv.FormatFloat(v.Float(), 'g', -1, 64)))
	default:
		h.Write([]byte(v.String()))
	}
}

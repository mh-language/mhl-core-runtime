package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"reflect"
	"sort"
	"strconv"
	"sync"

	"github.com/alecthomas/participle/v2/lexer"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// Version is the runtime build version, stamped into every checkpoint so a
// --resume can report which build wrote the state it is continuing. internal/cli
// overwrites "dev" with the real version at startup; it is informational only —
// a mismatch does not block resume (only DefinitionDigest does).
var Version = "dev"

// StateSchemaVersion is the checkpoint on-disk format version. Bumped only when
// a change to the Checkpoint struct is not backward-readable; a resume of a
// checkpoint from a newer StateSchemaVersion than this build understands is
// refused. 2: variables may carry ref-object markers ({"$mhl_ref": id, ...},
// see internal/engine/value) that an older build would read as plain
// objects, losing identity; version-1 checkpoints still load unchanged.
// 3: enum values are written as {"$mhl_enum": name, "variant": v} (an older
// build would read them back as plain objects); version-1/2 checkpoints —
// where an enum was its bare variant string — still load unchanged.
const StateSchemaVersion = 3

// DefinitionDigest is a stable hash of the part of a resolved program that
// governs one pipeline's execution: the named pipeline/workflow's own
// declaration, plus every *shared* declaration it could reference — agents,
// tools, prompts, memory, extensions, type aliases, enums, imports (all
// merged into prog.Decls by ResolveImports). Source positions and comments
// are excluded, so a whitespace- or comment-only edit does not change it; a
// change to this pipeline's logic, or to a shared declaration, does.
//
// Deliberately NOT in the digest: other `pipeline`/`workflow` declarations
// and `test` blocks in the same file — editing a sibling pipeline or a test
// must not invalidate this pipeline's checkpoint.
//
// It is stamped into a checkpoint and checked on --resume: continuing a run
// against a definition whose digest no longer matches would splice old
// variable state into new control flow.
//
// A workflow alias's digest covers the alias itself and the declaration it
// targets (whose steps it runs): editing either invalidates its checkpoints.
func DefinitionDigest(prog *ast.Program, pipeline string) string {
	w := digestWriter{h: sha256.New(), buf: make([]byte, 0, digestBuffer)}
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
		w.value(reflect.ValueOf(d))
	}
	w.h.Write(w.buf)
	return hex.EncodeToString(w.h.Sum(nil))
}

var positionType = reflect.TypeOf(lexer.Position{})

// digestBuffer is how much encoding digestWriter gathers before it hashes it.
const digestBuffer = 16 << 10

// digestWriter writes a deterministic, position-free encoding of a value into
// h, gathered in buf so that the hash sees a few large writes rather than one
// per token. The encoding is the digest's meaning: a checkpoint stamped by an
// older build resumes only while it stays byte for byte the same
// (TestDefinitionDigestMatchesOracle keeps the implementation it replaced).
type digestWriter struct {
	h   hash.Hash
	buf []byte
}

func (w *digestWriter) value(v reflect.Value) {
	if !v.IsValid() {
		w.buf = append(w.buf, "nil;"...)
		return
	}
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface:
		if v.IsNil() {
			w.buf = append(w.buf, "nil;"...)
			return
		}
		w.value(v.Elem())
	case reflect.Struct:
		if v.Type() == positionType {
			return // positions are not part of a program's meaning
		}
		for _, f := range digestFieldsOf(v.Type()) {
			fv := v.Field(f.index)
			if f.omitzero && fv.IsZero() {
				continue
			}
			w.buf = append(w.buf, f.label...)
			w.value(fv)
			w.buf = append(w.buf, ';')
		}
	case reflect.Slice, reflect.Array:
		w.buf = append(w.buf, '[')
		w.buf = strconv.AppendInt(w.buf, int64(v.Len()), 10)
		w.buf = append(w.buf, ']')
		for i := 0; i < v.Len(); i++ {
			w.value(v.Index(i))
		}
	case reflect.Map:
		keys := v.MapKeys()
		sort.Slice(keys, func(a, b int) bool {
			return fmt.Sprint(keys[a].Interface()) < fmt.Sprint(keys[b].Interface())
		})
		for _, k := range keys {
			w.buf = append(w.buf, fmt.Sprint(k.Interface())...)
			w.buf = append(w.buf, '=')
			w.value(v.MapIndex(k))
		}
	case reflect.String:
		w.buf = strconv.AppendQuote(w.buf, v.String())
	case reflect.Bool:
		if v.Bool() {
			w.buf = append(w.buf, 'T')
		} else {
			w.buf = append(w.buf, 'F')
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		w.buf = strconv.AppendInt(w.buf, v.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		w.buf = strconv.AppendUint(w.buf, v.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		w.buf = strconv.AppendFloat(w.buf, v.Float(), 'g', -1, 64)
	default:
		w.buf = append(w.buf, v.String()...)
	}
	if len(w.buf) >= digestBuffer {
		w.h.Write(w.buf)
		w.buf = w.buf[:0]
	}
}

// digestField is one field of a struct the digest covers: its index, and
// its name as the encoding writes it.
type digestField struct {
	index int
	label string // "Name:"
	// omitzero: tagged `digest:"omitzero"`, a field added to the AST after
	// checkpoints already existed. Left unset, it is hashed as if it didn't
	// exist, so a program that doesn't use it keeps the digest an older
	// build stamped and its checkpoints still resume.
	omitzero bool
}

// digestFields caches digestFieldsOf, by struct type.
var digestFields sync.Map

// digestFieldsOf lists the fields of struct type t the digest covers, in
// order: the exported ones, but those tagged `digest:"-"` (data loaded after
// parsing that depends on where the checkout lives, like ast.Schema.Path,
// never meaning).
func digestFieldsOf(t reflect.Type) []digestField {
	if f, ok := digestFields.Load(t); ok {
		return f.([]digestField)
	}
	var fields []digestField
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue // unexported
		}
		tag := f.Tag.Get("digest")
		if tag == "-" {
			continue
		}
		fields = append(fields, digestField{index: i, label: f.Name + ":", omitzero: tag == "omitzero"})
	}
	digestFields.Store(t, fields)
	return fields
}

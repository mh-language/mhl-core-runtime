// Package types is mhl's type vocabulary for gradual/optional static typing.
// It has no dependency outside internal/lang — it depends on
// internal/lang/ast (to resolve a parsed *ast.TypeExpr into this vocabulary,
// see FromExpr) but nothing from internal/engine, internal/features, or
// internal/cli, so both internal/lang/lint (static checking) and
// internal/engine/interpreter (runtime enforcement) can still import it
// without violating the repo's one-way layering order.
package types

import (
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Kind is the closed tag of what shape of Type this is — mirroring
// internal/engine/interpreter's typeName runtime-value vocabulary
// (string/number/bool/array/object) plus Any, the untyped/dynamic default
// every var and unannotated param already behaves as today.
type Kind int

const (
	AnyKind Kind = iota
	StringKind
	NumberKind
	BoolKind
	ArrayKind
	ObjectKind
	EnumKind
)

// Type is mhl's statically-checkable type vocabulary. Kind says what shape
// of value this is; Elem/Fields optionally refine an Array/Object with
// structure the vocabulary had no way to express before array-element and
// object-shape types existed:
//
//   - Elem is non-nil only when Kind == ArrayKind. A nil Elem means "array of
//     unknown/any element type" — the same permissive behavior a bare
//     `: array` annotation always had.
//   - Fields is non-nil only when Kind == ObjectKind. A nil Fields map means
//     "any-shaped object" — the same permissive behavior a bare `: object`
//     annotation always had.
//
// The zero Type{} is Any (Kind defaults to AnyKind, Elem/Fields both nil) —
// the same permissive default an unannotated param already behaves as.
//
// Type is deliberately not comparable with == once Fields is populated (Go
// maps aren't comparable) — use Equal for structural comparison anywhere
// code used to compare two Type values directly.
type Type struct {
	Kind   Kind
	Elem   *Type
	Fields map[string]Type
	// Optional names the Fields a value may omit (`base?: string`); nil or a
	// missing key means required. Only meaningful alongside Fields. An
	// optional field that *is* present is still checked against its type.
	Optional map[string]bool
	// Name is set only when Kind == EnumKind: the declared `enum` name a
	// value must belong to. An enum type carries no variant list here —
	// variant validity is enforced where an enum value is constructed
	// (interpreter.resolveEnumAccess); this vocabulary only needs to answer
	// "is this a value of enum X".
	Name string
	// Format refines a string (`path`, `url`, `datetime`, `date`) or a
	// number (`int`): one of the Format* names, "" for a plain `string` or
	// `number`. A refinement is still its base type: it never separates two
	// types statically (Equal and CheckType ignore it, so a `string` flows
	// into a `path` and back, a `number` into an `int`), and its value is
	// validated only where a value is checked (Check; a `path` not even
	// there, since an output path does not exist yet). What it adds is what
	// a screen needs: String and JSONSchema carry it, so a form can offer a
	// file picker or a calendar, step a whole number, or check an address.
	Format string
}

// The string refinements a Type's Format may name.
const (
	FormatPath     = "path"
	FormatURL      = "url"
	FormatDatetime = "datetime"
	FormatDate     = "date"
	FormatInt      = "int"
)

// The refined strings: `path` is a file or directory path, `url` an absolute
// URL (scheme and host), `datetime` an RFC 3339 instant (what `time.now()`
// and `time.parse()` return), `date` a calendar day, `YYYY-MM-DD`.
var (
	Path     = Type{Kind: StringKind, Format: FormatPath}
	URL      = Type{Kind: StringKind, Format: FormatURL}
	Datetime = Type{Kind: StringKind, Format: FormatDatetime}
	Date     = Type{Kind: StringKind, Format: FormatDate}
)

// Int is the refined number: a whole one (`3`, `-2`, never `2.5`). mhl still
// has one numeric representation, float64; an `int` is a number checked to
// have no fraction.
var Int = Type{Kind: NumberKind, Format: FormatInt}

// EnumType builds a Type describing a value of the named declared enum.
func EnumType(name string) Type { return Type{Kind: EnumKind, Name: name} }

// EnumCarrier is implemented by a runtime enum value
// (interpreter.enumValue) so Of/Check can recognise one without this
// package importing internal/engine.
type EnumCarrier interface{ EnumName() string }

// ObjectCarrier is implemented by a runtime reference object
// (internal/engine/value.Ref) so Of/Check treat it as an object — checked
// field by field like a plain map — without this package importing
// internal/engine.
type ObjectCarrier interface{ ObjectFields() map[string]any }

// Any/String/Number/Bool/Array/Object are the unshaped base values for each
// Kind — Array/Object here mean "no declared element type / field shape",
// exactly matching a bare `: array` / `: object` annotation. Use ArrayOf/
// ObjectOf to build a shaped Type.
var (
	Any    = Type{Kind: AnyKind}
	String = Type{Kind: StringKind}
	Number = Type{Kind: NumberKind}
	Bool   = Type{Kind: BoolKind}
	Array  = Type{Kind: ArrayKind}
	Object = Type{Kind: ObjectKind}
)

// ArrayOf builds a Type describing an array whose elements must satisfy elem.
func ArrayOf(elem Type) Type {
	return Type{Kind: ArrayKind, Elem: &elem}
}

// ObjectOf builds a Type describing an object whose declared fields must be
// present with the given types — see Check's Object case for the permissive
// (structural, not exact) matching rule this enables.
func ObjectOf(fields map[string]Type) Type {
	return Type{Kind: ObjectKind, Fields: fields}
}

// ObjectOfOptional is ObjectOf with the named fields marked optional.
func ObjectOfOptional(fields map[string]Type, optional map[string]bool) Type {
	return Type{Kind: ObjectKind, Fields: fields, Optional: optional}
}

// IsOptional reports whether field name of an Object type may be omitted.
func (t Type) IsOptional(name string) bool { return t.Optional[name] }

// Equal reports whether t and other describe the same declared shape,
// structurally — the == replacement now that Type may hold a map. An
// unshaped Array/Object (Elem/Fields nil) is never Equal to a shaped one:
// that asymmetry is deliberate, see mergeVarType's use of Equal for the
// monotonic-downgrade-to-Any inference rule this backs. A string's Format
// or a number's Format is not part of its shape: `path`, `url`, `datetime`,
// `date` and `string` are Equal, and so are `int` and `number`.
func (t Type) Equal(other Type) bool {
	if t.Kind != other.Kind {
		return false
	}
	switch t.Kind {
	case EnumKind:
		return t.Name == other.Name
	case ArrayKind:
		if (t.Elem == nil) != (other.Elem == nil) {
			return false
		}
		if t.Elem == nil {
			return true
		}
		return t.Elem.Equal(*other.Elem)
	case ObjectKind:
		if (t.Fields == nil) != (other.Fields == nil) {
			return false
		}
		if len(t.Fields) != len(other.Fields) {
			return false
		}
		for k, v := range t.Fields {
			ov, ok := other.Fields[k]
			if !ok || !v.Equal(ov) || t.IsOptional(k) != other.IsOptional(k) {
				return false
			}
		}
		return true
	default:
		return true // Kind already matched; String/Number/Bool/Any have no further structure
	}
}

// String renders t's resolved/canonical spelling for error messages —
// "string", "string[]", "string[][]", "{age: number, name: string}" (field
// names sorted for deterministic output, since Go map iteration order is
// randomized). This is the resolved/canonical rendering (aliases like
// "integer" always print as "int", "float" as "number"); see ast.TypeExpr.String() for the surface-
// syntax renderer used when a diagnostic must quote back exactly what the
// user typed (e.g. an unrecognized-type typo).
func (t Type) String() string {
	switch t.Kind {
	case StringKind:
		if t.Format != "" {
			return t.Format
		}
		return "string"
	case NumberKind:
		if t.Format != "" {
			return t.Format
		}
		return "number"
	case BoolKind:
		return "bool"
	case EnumKind:
		return t.Name
	case ArrayKind:
		if t.Elem == nil {
			return "array"
		}
		return t.Elem.String() + "[]"
	case ObjectKind:
		if t.Fields == nil {
			return "object"
		}
		names := make([]string, 0, len(t.Fields))
		for k := range t.Fields {
			names = append(names, k)
		}
		sort.Strings(names)
		parts := make([]string, len(names))
		for i, name := range names {
			opt := ""
			if t.IsOptional(name) {
				opt = "?"
			}
			parts[i] = name + opt + ": " + t.Fields[name].String()
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return "any"
	}
}

// aliases maps every bare-keyword spelling a `: Ident` annotation may use to
// its canonical Type. "integer" spells `int`, "float" spells `number` and
// "boolean" spells `bool`: mhl has exactly one numeric runtime
// representation (float64), of which `int` is the whole numbers (Int).
var aliases = map[string]Type{
	"string":   String,
	"path":     Path,
	"url":      URL,
	"datetime": Datetime,
	"date":     Date,
	"number":   Number,
	"int":      Int,
	"integer":  Int,
	"float":    Number,
	"bool":     Bool,
	"boolean":  Bool,
	"array":    Array,
	"object":   Object,
	"any":      Any,

	// SessionContext/StepContext/FailureContext are the three builtin object
	// shapes a pipeline/workflow's five lifecycle hooks
	// (ast.PipelineBodyProperties, PipelineBodyProperty.ParamType) bind their
	// single lambda parameter to — see internal/execsvc/execsvc.go, which is
	// the one place these maps are actually constructed at runtime. Each
	// shape is the union of every field the hook family can carry, not just
	// the fields one specific firing populates (e.g. SessionContext carries
	// both session_start's `resumed`/`inputs` and session_end's
	// `vars`/`broke`/`break_reason`/`iterations`): execsvc.go always emits
	// every key, nil where a particular firing has nothing to say, so Check's
	// permissive `v == nil` bypass (below) accepts either shape against this
	// one declared type. Declaring these here — the same table a bare `:
	// SessionContext` annotation resolves through anywhere else in the
	// language (a tool method param/return, a pipeline `input`) — is what
	// makes them real global types, not just LSP-only metadata: internal/lsp
	// reads their `.Fields` (via Parse) to offer `session.`/`step.`/
	// `failure.` completion inside a hook body, with no separate,
	// hand-duplicated field list to keep in sync.
	"SessionContext": ObjectOf(map[string]Type{
		"pipeline":     String,
		"kind":         String,
		"session_id":   String,
		"resumed":      Bool,
		"inputs":       Object,
		"vars":         Object,
		"broke":        Bool,
		"break_reason": Any,
		"iterations":   Number,
	}),
	// stage is the named stage the step belongs to (null outside one) —
	// optional, so a StepContext built by hand without it still checks.
	"StepContext": ObjectOfOptional(map[string]Type{
		"pipeline": String,
		"step":     String,
		"index":    Number,
		"total":    Number,
		"error":    String,
		"stage":    String,
	}, map[string]bool{"stage": true}),
	"FailureContext": ObjectOf(map[string]Type{
		"pipeline": String,
		"kind":     String,
		"step":     String,
		"error":    String,
		"reason":   String,
	}),
}

// Parse resolves a bare keyword spelling to a Type — the base case FromExpr
// bottoms out at for a plain Ident with no `[]` suffix or `{ }` shape. ok is
// false for an unrecognized spelling (e.g. a typo like "sting"). name == ""
// resolves to Any, true — identical treatment to an explicit `: any`.
func Parse(name string) (Type, bool) {
	if name == "" {
		return Any, true
	}
	t, ok := aliases[name]
	return t, ok
}

// Of reports the Type that best describes v's dynamic Go representation — the
// same switch internal/engine/interpreter.typeName performs for error-text
// formatting, duplicated here (not imported — engine depends on lang, not the
// reverse) so both packages check values against one vocabulary. nil always
// reports (Any, true): null is assignable anywhere. ok is false for a Go type
// with no declarable static type in this vocabulary (e.g. a closure) — Check
// turns that into a mismatch.
//
// Of deliberately always returns the unshaped Array/Object (Elem/Fields
// nil), never attempting to infer an element type or field shape from v's
// actual contents (e.g. inferring string[] from []any{"a","b"}) — that is
// out of scope for this vocabulary's static-inference use (see
// internal/lang/lint/varinfer.go), which only ever needs "what flat Kind is
// this literal," not a full shape reconstruction.
func Of(v any) (Type, bool) {
	switch tv := v.(type) {
	case nil:
		return Any, true
	case string:
		return String, true
	case float64:
		return Number, true
	case bool:
		return Bool, true
	case []any:
		return Array, true
	case map[string]any:
		return Object, true
	case EnumCarrier:
		return EnumType(tv.EnumName()), true
	case ObjectCarrier:
		return Object, true
	default:
		return Any, false
	}
}

// Check reports whether v satisfies declared. Any accepts everything —
// untyped/dynamic stays exactly as permissive as it is today. Every other
// Kind requires v's dynamic Go type to match exactly (no widening, no
// number-string coercion here — see Coerce for the one place raw strings get
// converted). label is folded into the error only (e.g. "input \"count\"",
// "tool \"execution\": read_file: parameter \"path\"") — callers own their
// own message prefix.
//
// When declared is a shaped Array (Elem != nil), every element of v is
// checked recursively against Elem — this covers arbitrarily nested arrays
// (string[][]) for free, since Elem is itself a full Type tree. When
// declared is a shaped Object (Fields != nil), every declared field must be
// present in v with the right type; an extra field in v that isn't declared
// is NOT an error — this is deliberate structural (not exact) subtyping,
// matching how most structural type systems treat object shapes: an agent's
// JSON response routinely carries more fields than a caller declared
// interest in, and rejecting those would make the contract needlessly
// brittle. An Optional field may be absent; when present it is checked like
// any other. A refined string must also be what its Format says (see
// checkFormat); a `path` is any string.
func Check(label string, declared Type, v any) error {
	if declared.Kind == AnyKind || v == nil {
		return nil
	}
	actual, ok := Of(v)
	if !ok || actual.Kind != declared.Kind {
		name := "unknown"
		if ok {
			name = actual.String()
		}
		return fmt.Errorf("%s must be %s, got %s", label, declared, name)
	}
	switch declared.Kind {
	case StringKind:
		return checkFormat(label, declared.Format, v.(string))
	case NumberKind:
		if n := v.(float64); declared.Format == FormatInt && (n != math.Trunc(n) || math.IsInf(n, 0)) {
			return fmt.Errorf("%s must be int (a whole number), got %v", label, n)
		}
	case EnumKind:
		if actual.Name != declared.Name {
			return fmt.Errorf("%s must be %s, got %s", label, declared, actual.String())
		}
	case ArrayKind:
		if declared.Elem == nil {
			return nil
		}
		for i, item := range v.([]any) {
			if err := Check(fmt.Sprintf("%s[%d]", label, i), *declared.Elem, item); err != nil {
				return err
			}
		}
	case ObjectKind:
		if declared.Fields == nil {
			return nil
		}
		obj, isMap := v.(map[string]any)
		if !isMap {
			obj = v.(ObjectCarrier).ObjectFields()
		}
		names := make([]string, 0, len(declared.Fields))
		for k := range declared.Fields {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, name := range names {
			fieldType := declared.Fields[name]
			fv, present := obj[name]
			if !present {
				if declared.IsOptional(name) {
					continue
				}
				return fmt.Errorf("%s: missing field %q (must be %s)", label, name, fieldType)
			}
			if err := Check(fmt.Sprintf("%s.%s", label, name), fieldType, fv); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkFormat reports whether s is what a refined string of that format
// accepts. A plain string and a `path` accept everything.
//
//   - `datetime`: an RFC 3339 instant, offset included
//     (`2026-01-31T09:30:00Z`, `2026-01-31T09:30:00.5-03:00`), which is what
//     `time.now()`, `time.parse()` and `time.add()` return.
//   - `date`: a calendar day, `2026-01-31`, with no time and no offset.
func checkFormat(label, format, s string) error {
	switch format {
	case FormatURL:
		return checkURL(label, s)
	case FormatDatetime:
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			return fmt.Errorf("%s must be a datetime in RFC 3339 with its offset (like 2026-01-31T09:30:00Z), got %q", label, s)
		}
	case FormatDate:
		if _, err := time.Parse(time.DateOnly, s); err != nil {
			return fmt.Errorf("%s must be a date written YYYY-MM-DD (like 2026-01-31), got %q", label, s)
		}
	}
	return nil
}

// checkURL reports whether s is what a `url` accepts: an absolute URL, with a
// scheme and a host (`https://example.com/x`, `ws://localhost:8080`). A
// relative reference, a bare host or an empty string is refused. The value
// is never echoed whole: a URL may carry credentials.
func checkURL(label, s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%s must be a url with a scheme and a host (like https://example.com/path)", label)
	}
	return nil
}

// CheckType reports whether actual satisfies declared using the same
// exact-match rule Check applies to a runtime value — declared == Any (or
// actual == Any) always passes. Used where a caller has already reduced a
// binding to its static Type (lint's variable-type inference) instead of
// holding a boxed runtime value the way Check's callers do.
//
// When either side of a shaped Array/Object comparison is unshaped (Elem or
// Fields nil), CheckType stays permissive and reports no mismatch — lint's
// static inference (see internal/lang/lint/varinfer.go) never infers a
// shape from a literal's contents (see Of's doc comment), so a locally
// inferred `var tags = ["a", "b"]` is always unshaped Array; comparing it
// against a declared `tags: string[]` parameter can't be proven wrong
// statically even if the actual elements are bad — only the runtime Check
// (which has the real value) catches that case.
func CheckType(label string, declared, actual Type) error {
	if declared.Kind == AnyKind || actual.Kind == AnyKind {
		return nil
	}
	if declared.Kind != actual.Kind {
		return fmt.Errorf("%s must be %s, got %s", label, declared, actual)
	}
	switch declared.Kind {
	case EnumKind:
		if actual.Name != declared.Name {
			return fmt.Errorf("%s must be %s, got %s", label, declared, actual)
		}
	case ArrayKind:
		if declared.Elem == nil || actual.Elem == nil {
			return nil
		}
		return CheckType(label+"[]", *declared.Elem, *actual.Elem)
	case ObjectKind:
		if declared.Fields == nil || actual.Fields == nil {
			return nil
		}
		names := make([]string, 0, len(declared.Fields))
		for k := range declared.Fields {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, name := range names {
			dt := declared.Fields[name]
			at, present := actual.Fields[name]
			if !present {
				if declared.IsOptional(name) {
					continue
				}
				return fmt.Errorf("%s: missing field %q (must be %s)", label, name, dt)
			}
			if actual.IsOptional(name) && !declared.IsOptional(name) {
				return fmt.Errorf("%s: field %q is optional, but must be present (%s)", label, name, dt)
			}
			if err := CheckType(fmt.Sprintf("%s.%s", label, name), dt, at); err != nil {
				return err
			}
		}
	}
	return nil
}

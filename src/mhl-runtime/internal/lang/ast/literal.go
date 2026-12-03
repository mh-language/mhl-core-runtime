package ast

import (
	"math"
	"regexp"
	"strconv"
	"time"
)

// This file reads a literal Go value straight out of an already-parsed
// *Expr — a string, number, bool, string array, object, or duration —
// for the case where that Expr is nothing but a single literal, with no
// operator applied. It exists for the two engine packages
// (internal/engine/interpreter, internal/engine/runtime) that read
// declaration properties (agent/memory/pipeline config, tool arguments)
// directly off the AST instead of through full expression evaluation, so
// they share one reading of what counts as "a bare literal" rather than
// keeping their own, independently-maintained copies.

// BarePostfix unwraps e down to its Postfix node when no binary or unary
// operator is applied along the way (i.e. e is nothing but a single
// literal/identifier/call chain); it returns nil otherwise.
//
// A spread element (`...xs`) is never bare: it stands for zero or more
// values, not one, so no literal reader may take it for its operand.
func BarePostfix(e *Expr) *Postfix {
	if e == nil || e.Or == nil || e.Spread {
		return nil
	}
	if len(e.Tail) != 0 {
		return nil
	}
	or := e.Or
	if len(or.Tail) != 0 || or.Head == nil {
		return nil
	}
	and := or.Head
	if len(and.Tail) != 0 || and.Head == nil {
		return nil
	}
	eq := and.Head
	if len(eq.Tail) != 0 || eq.Head == nil {
		return nil
	}
	cmp := eq.Head
	if len(cmp.Tail) != 0 || cmp.Head == nil {
		return nil
	}
	add := cmp.Head
	if len(add.Tail) != 0 || add.Head == nil {
		return nil
	}
	mul := add.Head
	if len(mul.Tail) != 0 || mul.Head == nil {
		return nil
	}
	u := mul.Head
	if u.Op != "" || u.Operand == nil {
		return nil
	}
	return u.Operand
}

// barePrimary unwraps e down to its Primary when it is a bare literal with
// no trailing member-access/call trailers either.
func barePrimary(e *Expr) *Primary {
	pf := BarePostfix(e)
	if pf == nil || len(pf.Ops) != 0 || pf.Primary == nil {
		return nil
	}
	return pf.Primary
}

// BareObject returns the object literal of an expression that is a single
// primary with no operators or trailers applied, or nil.
func BareObject(e *Expr) *Object {
	if p := barePrimary(e); p != nil {
		return p.Object
	}
	return nil
}

// BareArray returns the array literal of an expression that is a single
// primary with no operators or trailers applied, or nil.
func BareArray(e *Expr) *Array {
	if p := barePrimary(e); p != nil {
		return p.Array
	}
	return nil
}

// BoolValue reads e as a bare `true`/`false` literal.
func BoolValue(e *Expr) (bool, bool) {
	p := barePrimary(e)
	if p == nil || p.Bool == nil {
		return false, false
	}
	return *p.Bool == "true", true
}

// StringValue reads e as a bare string or multi-line string literal.
func StringValue(e *Expr) (string, bool) {
	return StringFromPrimary(barePrimary(e))
}

// StringFromPrimary reads p as a string or multi-line string literal. It's
// the lower-level building block behind StringValue, exposed for a caller
// that has already unwrapped down to a *Primary itself (e.g. while walking
// a Postfix's trailers looking for something else, as
// internal/features/mcp's env()-aware string evaluator does).
func StringFromPrimary(p *Primary) (string, bool) {
	if p == nil {
		return "", false
	}
	switch {
	case p.Str != nil:
		return *p.Str, true
	case p.MultiStr != nil:
		return *p.MultiStr, true
	default:
		return "", false
	}
}

// NewMultilineStringExpr builds an *Expr that is nothing but s wrapped as a
// *Primary.MultiStr literal — the same shape StringValue reads off an
// inline """...""" body. It exists for a resolver that loads a prompt body
// from an external file (Prompt.Source, internal/engine/interpreter/imports.go,
// internal/lang/lint/imports.go) and needs to rewrite Prompt.Body so every
// downstream reader (prompt.Render, lint's static prompt checks) sees the
// loaded text exactly as it would see an inline literal, with no separate
// "where did this body come from" case to handle.
func NewMultilineStringExpr(s string) *Expr {
	return &Expr{Or: &OrExpr{Head: &AndExpr{Head: &EqExpr{Head: &CmpExpr{Head: &AddExpr{
		Head: &MulExpr{Head: &Unary{Operand: &Postfix{Primary: &Primary{MultiStr: &s}}}},
	}}}}}}
}

// IdentValue reads e as a bare identifier with no trailers or operators —
// e.g. an agent's bare-name entry in a `fallback: [...]` list, which names
// another declared agent rather than holding a literal value.
func IdentValue(e *Expr) (string, bool) {
	p := barePrimary(e)
	if p == nil || p.Ident == "" {
		return "", false
	}
	return p.Ident, true
}

// NumberValue reads e as a bare number literal.
func NumberValue(e *Expr) (float64, bool) {
	p := barePrimary(e)
	if p == nil || p.Number == nil {
		return 0, false
	}
	return *p.Number, true
}

// StringArrayValue reads e as a bare array literal whose every element is
// itself a bare string literal.
func StringArrayValue(e *Expr) ([]string, bool) {
	p := barePrimary(e)
	if p == nil || p.Array == nil {
		return nil, false
	}
	values := make([]string, 0, len(p.Array.Items))
	for _, item := range p.Array.Items {
		v, ok := StringValue(item)
		if !ok {
			return nil, false
		}
		values = append(values, v)
	}
	return values, true
}

// AgentValue reads e as a bare inline `agent { ... }` literal — the form
// used inside a `fallback: [...]` list (Primary.Agent).
func AgentValue(e *Expr) (*Agent, bool) {
	p := barePrimary(e)
	if p == nil || p.Agent == nil {
		return nil, false
	}
	return p.Agent, true
}

// LambdaValue reads e as a bare inline lambda literal (`(params) -> ...`) —
// used by static checks that need to look inside a hook body (e.g. a
// router's `select: (prompt) -> {...}`) without going through full
// expression evaluation. It returns ok=false for anything else, including a
// variable that merely holds a lambda at runtime — the same graceful
// degradation every other Bare*/*Value reader in this file already has.
func LambdaValue(e *Expr) (*Lambda, bool) {
	p := barePrimary(e)
	if p == nil || p.Lambda == nil {
		return nil, false
	}
	return p.Lambda, true
}

// DurationValue reads e as a bare duration literal (e.g. "120s", "7d").
func DurationValue(e *Expr) (time.Duration, bool) {
	p := barePrimary(e)
	if p == nil || p.Duration == "" {
		return 0, false
	}
	return ParseDuration(p.Duration)
}

// LiteralValue reads e as a bare, fully-literal value tree — nil, bool,
// float64, string, []any, or map[string]any — recursing into nested array
// and object literals so the whole thing round-trips through
// encoding/json. It exists for a caller that wants to treat an entire `.mh`
// literal (e.g. an extension's declarations_file sidecar) as plain JSON-
// shaped data rather than binding each field by hand the way the other
// Bare*/*Value readers in this file do. A duration literal reads as its
// original string form (e.g. "7d"), since callers of this function have no
// separate "duration" case of their own. An Ident, Agent, Lambda, IfExpr, or
// Match primary — none of them plain data — makes the whole read fail (ok
// is false), same as any operator or trailer applied along the way.
func LiteralValue(e *Expr) (any, bool) {
	p := barePrimary(e)
	if p == nil {
		return nil, false
	}
	switch {
	case p.Null:
		return nil, true
	case p.Bool != nil:
		return *p.Bool == "true", true
	case p.Str != nil:
		return *p.Str, true
	case p.MultiStr != nil:
		return *p.MultiStr, true
	case p.Number != nil:
		return *p.Number, true
	case p.Duration != "":
		return p.Duration, true
	case p.Array != nil:
		values := make([]any, 0, len(p.Array.Items))
		for _, item := range p.Array.Items {
			v, ok := LiteralValue(item)
			if !ok {
				return nil, false
			}
			values = append(values, v)
		}
		return values, true
	case p.Object != nil:
		obj := make(map[string]any, len(p.Object.Fields))
		for _, f := range p.Object.Fields {
			var key string
			switch {
			case f.KeyStr != nil:
				key = *f.KeyStr
			case f.KeyIdent != nil:
				key = *f.KeyIdent
			default:
				return nil, false
			}
			v, ok := LiteralValue(f.Value)
			if !ok {
				return nil, false
			}
			obj[key] = v
		}
		return obj, true
	default:
		return nil, false
	}
}

// durationNotation is the notation ParseDuration reads: the duration
// literal's own (`[0-9]+(ms|s|m|h|d)`, the lexer's Duration token), plus an
// optional sign and decimal fraction, which a duration string may carry
// ("-1h" for time.add, "1.5s" as tools.FormatDuration writes it). Anything
// else strconv.ParseFloat would take — "Inf", "NaN", "1e3", "0x1p4" — is
// not a duration.
var durationNotation = regexp.MustCompile(`^[+-]?[0-9]+(?:\.[0-9]+)?(ms|s|m|h|d)$`)

var durationUnits = map[string]time.Duration{
	"ms": time.Millisecond,
	"s":  time.Second,
	"m":  time.Minute,
	"h":  time.Hour,
	"d":  24 * time.Hour,
}

// ParseDuration parses a MHL duration literal (e.g. "2s", "45s", "24h",
// "7d"), or a duration string in the same notation with an optional sign
// and fraction ("-1h", "1.5m"). Go's time.ParseDuration has no day unit, so
// days are handled explicitly. ok is false for any other text, and for a
// value time.Duration cannot hold (about 292 years either way) — such a
// value used to come back as whatever the float conversion produced, which
// depends on the CPU: huge on arm64, negative on amd64.
func ParseDuration(s string) (time.Duration, bool) {
	m := durationNotation.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseFloat(s[:len(s)-len(m[1])], 64)
	if err != nil {
		return 0, false
	}
	return scaleDuration(n, durationUnits[m[1]])
}

// DurationFromSeconds converts a number of seconds — how a computed
// duration may also be given — to a duration. ok is false for NaN, an
// infinity, or a value time.Duration cannot hold.
func DurationFromSeconds(n float64) (time.Duration, bool) {
	return scaleDuration(n, time.Second)
}

// scaleDuration is n units as a time.Duration, refusing what an int64 of
// nanoseconds cannot hold instead of converting it: Go leaves an
// out-of-range float-to-int conversion's result to the implementation.
func scaleDuration(n float64, unit time.Duration) (time.Duration, bool) {
	ns := n * float64(unit)
	// float64(math.MaxInt64) rounds up to 2^63, one past the largest
	// int64, hence >=; -2^63 itself is representable, hence <.
	if math.IsNaN(ns) || ns >= float64(math.MaxInt64) || ns < float64(math.MinInt64) {
		return 0, false
	}
	return time.Duration(ns), true
}

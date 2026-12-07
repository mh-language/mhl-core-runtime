package ast

import (
	"fmt"

	"github.com/alecthomas/participle/v2/lexer"
)

// Extension declares a use of a runtime extension: a capability (an MCP
// server, an A2A agent, or a third-party provider) resolved by `Kind` at run
// time rather than by a dedicated grammar rule. The body is a property bag,
// like Memory; the extension owning `Kind` interprets the properties and the
// methods called on `Name`.
//
//	extension mcp GitHub { transport: "http", url: "..." }
//	extension a2a Translator { url: "..." }
//	extension crm Customer { endpoint: env("CRM_URL") }
//	extension data Cache from "mhl.data.redis" { url: env("REDIS_URL") }
//
// Provider is the optional `from "<id>"` clause: the id of the installed
// extension that serves Kind for this declaration. It is only required when
// more than one installed extension serves Kind; Kind stays the contract
// (properties and methods), Provider picks the implementation.
type Extension struct {
	Pos      lexer.Position
	Kind     string      `parser:"'extension' @Ident"`
	Name     string      `parser:"@Ident"`
	Provider string      `parser:"( 'from' @String )?" digest:"omitzero"`
	Props    []*Property `parser:"'{' @@* '}'"`
}

// CredentialRefs returns every credential reference — an `env("KEY")` or
// `vault(...)` call — reachable anywhere in e: as the whole expression, an
// operand of an operator chain (`"Bearer " + env("TOKEN")`), an item of an
// array literal, a value in an object literal, a call argument, or a
// parenthesised sub-expression. Each reference is returned in its canonical
// `env("KEY")` form, de-duplicated, in first-seen order.
//
// It is a purely syntactic scan with no environment access; the caller
// resolves each reference through internal/features/auth. The interpreter
// uses it to fail closed on an unset credential in an extension declaration's
// properties before the extension is bound.
func CredentialRefs(e *Expr) []string {
	refs := CredentialReferences(e)
	out := make([]string, len(refs))
	for i, r := range refs {
		out[i] = r.Ref
	}
	return out
}

// CredentialRef is one credential reference CredentialReferences found.
type CredentialRef struct {
	// Ref is the reference in its canonical form: env("KEY") or vault("KEY").
	Ref string
	// Masked is false only for an env() call the program declared
	// `sensitive: false` (the literal) at every place it names KEY: the
	// reference is still required (it fails closed when unset or blank),
	// but its value is not a secret by declaration, only by the rule any
	// env() read follows. Every other reference is masked.
	Masked bool
}

// CredentialReferences is CredentialRefs with each reference's Masked flag.
func CredentialReferences(e *Expr) []CredentialRef {
	index := map[string]int{}
	var out []CredentialRef
	add := func(ref string, masked bool) {
		if ref == "" {
			return
		}
		if i, seen := index[ref]; seen {
			out[i].Masked = out[i].Masked || masked
			return
		}
		index[ref] = len(out)
		out = append(out, CredentialRef{Ref: ref, Masked: masked})
	}

	var walkExpr func(*Expr)
	var walkPostfix func(*Postfix)

	walkExpr = func(x *Expr) {
		if x == nil || x.Or == nil {
			return
		}
		walkAnd := func(a *AndExpr) {
			if a == nil {
				return
			}
			// EqExpr -> CmpExpr -> AddExpr -> MulExpr -> Unary -> Postfix,
			// visiting each level's Head and every Tail Rhs.
			var walkAdd func(*AddExpr)
			walkMul := func(m *MulExpr) {
				if m == nil {
					return
				}
				if m.Head != nil {
					walkPostfix(m.Head.Operand)
				}
				for _, op := range m.Tail {
					if op.Rhs != nil {
						walkPostfix(op.Rhs.Operand)
					}
				}
			}
			walkAdd = func(ad *AddExpr) {
				if ad == nil {
					return
				}
				walkMul(ad.Head)
				for _, op := range ad.Tail {
					walkMul(op.Rhs)
				}
			}
			walkCmp := func(c *CmpExpr) {
				if c == nil {
					return
				}
				walkAdd(c.Head)
				for _, op := range c.Tail {
					walkAdd(op.Rhs)
				}
			}
			walkEq := func(eq *EqExpr) {
				if eq == nil {
					return
				}
				walkCmp(eq.Head)
				for _, op := range eq.Tail {
					walkCmp(op.Rhs)
				}
			}
			walkEq(a.Head)
			for _, op := range a.Tail {
				walkEq(op.Rhs)
			}
		}
		walkOr := func(o *OrExpr) {
			if o == nil {
				return
			}
			walkAnd(o.Head)
			for _, op := range o.Tail {
				walkAnd(op.Rhs)
			}
		}
		walkOr(x.Or)
		for _, op := range x.Tail {
			walkOr(op.Rhs)
		}
	}

	walkPostfix = func(pf *Postfix) {
		if pf == nil || pf.Primary == nil {
			return
		}
		p := pf.Primary
		// env("KEY") / vault("KEY") as `Primary Ident` + a single Call trailer.
		if (p.Ident == "env" || p.Ident == "vault") && len(pf.Ops) >= 1 && pf.Ops[0].Call != nil {
			if key, ok := credentialKey(p.Ident, pf.Ops[0].Call.Args); ok {
				add(p.Ident+`("`+key+`")`, p.Ident != "env" || !declaredNotSensitive(pf.Ops[0].Call.Args))
			}
		}
		// Recurse into every trailer's call arguments and index expressions.
		for _, op := range pf.Ops {
			if op.Call != nil {
				for _, a := range op.Call.Args {
					walkExpr(a.Value)
				}
			}
			if op.Index != nil {
				walkExpr(op.Index)
			}
			if op.OptIndex != nil {
				walkExpr(op.OptIndex)
			}
		}
		// Recurse into every `with { ... }` continuation's field values —
		// the same "reachable through any branch counts" reasoning as the
		// if/match handling below applies here too: `base with { token:
		// env("TOKEN") }` must not let that env() escape fail-closed/
		// redaction just because it's inside a with-override instead of a
		// top-level object literal.
		for _, op := range pf.WithTail {
			if op.Object != nil {
				for _, f := range op.Object.Fields {
					walkExpr(f.Value)
				}
			}
		}
		// Recurse into container / grouped primaries.
		if p.Sub != nil {
			walkExpr(p.Sub)
		}
		if p.Array != nil {
			for _, item := range p.Array.Items {
				walkExpr(item)
			}
		}
		if p.Object != nil {
			for _, f := range p.Object.Fields {
				walkExpr(f.Value)
			}
		}
		// A credential reference reachable only through one branch of an
		// `if`/`match` expression is just as much a real reference as one in
		// an unconditional position — a config value the author intends to
		// resolve through *some* branch at evaluation time. Without this, a
		// real secret hidden behind `if (cond) env("TOKEN") else "x"` would
		// silently skip both the fail-closed check and redaction — found
		// while testing MHL-Melhorias.md #1 (agent.command/args
		// expressions). The declarative way to make a reference genuinely
		// optional (skip credential treatment on purpose) is env's own
		// 2-argument form, `env(name, default)` — recognized above only at
		// `len(args) == 1`, so it is deliberately invisible to this scan
		// regardless of where it appears, `if`/`match` included.
		if p.IfExpr != nil {
			walkExpr(p.IfExpr.Cond)
			walkExpr(p.IfExpr.Then)
			walkExpr(p.IfExpr.Else)
		}
		if p.Match != nil {
			walkExpr(p.Match.Subject)
			for _, arm := range p.Match.Arms {
				walkExpr(arm.Pattern)
				walkExpr(arm.Body)
			}
		}
	}

	walkExpr(e)
	return out
}

// AsExtension yields the (kind, name, props) view of an `extension`
// declaration. ok is false (with zero values) for a nil declaration or any
// other kind of declaration — callers use it to filter Decls without a type
// switch of their own.
func AsExtension(decl *Declaration) (kind, name string, props []*Property, ok bool) {
	if decl == nil || decl.Extension == nil {
		return "", "", nil, false
	}
	return decl.Extension.Kind, decl.Extension.Name, decl.Extension.Props, true
}

// declaredNotSensitive reports whether an env() call passes the literal
// `sensitive: false`. Any other value, or none, leaves the reference masked.
func declaredNotSensitive(args []*Argument) bool {
	_, sensitive, err := EnvCallArgs(args)
	if err != nil || sensitive == nil {
		return false
	}
	b, literal := BoolValue(sensitive.Value)
	return literal && !b
}

// credentialKey reports the variable a call to env or vault requires: the
// literal name of a call without a default. env's default, by position or as
// `default:`, opts the call out of credential treatment on purpose; its
// `sensitive:` changes only masking (declaredNotSensitive), so
// `env("K", sensitive: true)` and `env("K", sensitive: false)` are both still
// required.
func credentialKey(fn string, args []*Argument) (string, bool) {
	if fn != "env" {
		if len(args) != 1 {
			return "", false
		}
		return StringValue(args[0].Value)
	}
	slots, _, err := EnvCallArgs(args)
	if err != nil || len(slots) != 1 {
		return "", false
	}
	return StringValue(slots[0].Value)
}

// EnvCallArgs binds an env() call's arguments to its signature, env(name,
// default?, sensitive?): name and default by position or by name, sensitive
// by name only. slots holds name and, when given, default, in that order;
// sensitive is nil when absent. The interpreter and CredentialRefs both read
// a call through it, so they agree on which calls have a default.
func EnvCallArgs(args []*Argument) (slots []*Argument, sensitive *Argument, err error) {
	var named [2]*Argument // name, default
	var positional []*Argument
	for _, a := range args {
		switch a.Name {
		case "":
			positional = append(positional, a)
		case "name", "default":
			i := 0
			if a.Name == "default" {
				i = 1
			}
			if named[i] != nil {
				return nil, nil, fmt.Errorf("env(): %s is given twice", a.Name)
			}
			named[i] = a
		case "sensitive":
			if sensitive != nil {
				return nil, nil, fmt.Errorf("env(): sensitive is given twice")
			}
			sensitive = a
		default:
			return nil, nil, fmt.Errorf("env(): unknown argument %q — env takes name, an optional default (each by position or by name) and sensitive:", a.Name)
		}
	}
	if len(positional) > 2 {
		return nil, nil, fmt.Errorf("env() requires the variable name and, optionally, a default value")
	}
	var bound [2]*Argument
	for i, a := range positional {
		bound[i] = a
	}
	for i, a := range named {
		if a == nil {
			continue
		}
		if bound[i] != nil {
			return nil, nil, fmt.Errorf("env(): %s is given twice, by position and by name", a.Name)
		}
		bound[i] = a
	}
	if bound[0] == nil {
		return nil, nil, fmt.Errorf("env() requires the variable name and, optionally, a default value")
	}
	slots = []*Argument{bound[0]}
	if bound[1] != nil {
		slots = append(slots, bound[1])
	}
	return slots, sensitive, nil
}

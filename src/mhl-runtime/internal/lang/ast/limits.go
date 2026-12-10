package ast

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/alecthomas/participle/v2/lexer"
)

// Limits is a named policy of operational limits — `limits Polling { ... }`
// — that a pipeline/workflow applies with a `limits Polling` header clause
// (Pipeline.Limits), and whose named timeouts a step or `parallel` group
// references with `timeout Polling.timeouts.deploy` (LimitRef). It is an
// alternative to the literal clauses, `max 5` and `timeout 30s`, which keep
// their meaning and win over the policy wherever both are written.
//
//	limits Polling {
//	    iterations: env("MAX_CHECKS", 5)
//	    timeouts: {
//	        default: env("CHECK_TIMEOUT", 30s)
//	        deploy:  5m
//	    }
//	}
//
// `iterations` is the ceiling of a `loop` declaration that applies the
// policy (ignored by one without `loop`: it runs once anyway);
// `timeouts.default` caps every step of that declaration — a parallel
// group's branches included, not the group's own barrier — that has no
// `timeout` clause of its own; any other `timeouts` entry is a named value
// only a LimitRef uses.
//
// Each value is a literal or `env("NAME", default?)` with literal arguments
// (ReadLimits), so lint, `mhl graph` and the LSP read it without the
// environment; only runtime.FindPipeline reads the environment, once per run
// (LimitValue.Count / LimitValue.Duration). A value read from the
// environment never enters the AST, so it never changes DefinitionDigest.
type Limits struct {
	Pos    lexer.Position
	EndPos lexer.Position `parser:"" digest:"-"` // set by the parser; read only by internal/lang/flow
	Name   string         `parser:"'limits' @Ident"`
	Props  []*Property    `parser:"'{' @@* '}'"`
}

// LimitRef is a header reference to one named value of a `limits`
// declaration: `timeout Polling.timeouts.deploy` (Step.TimeoutRef,
// ParallelGroup.TimeoutRef). Path is everything after the policy's name;
// only ["timeouts", <entry>] names a value (LimitsSpec.Ref).
type LimitRef struct {
	Pos    lexer.Position
	EndPos lexer.Position `parser:"" digest:"-"` // set by the parser; read only by internal/lang/flow
	Limits string         `parser:"@Ident"`
	Path   []string       `parser:"( '.' @Ident )+"`
}

// String is the reference as written: `Polling.timeouts.deploy`.
func (r *LimitRef) String() string {
	if r == nil {
		return ""
	}
	return r.Limits + "." + strings.Join(r.Path, ".")
}

// LimitKind is what a limit's value must be.
type LimitKind int

const (
	// LimitCount is a positive whole number (`iterations`).
	LimitCount LimitKind = iota
	// LimitDuration is a positive duration (a `timeouts` entry).
	LimitDuration
)

// LimitValue is one value of a `limits` declaration as written: a literal
// (Literal), or env(Env, Default) when Env is set.
type LimitValue struct {
	Pos lexer.Position
	// Policy is the declaration's name, Name the value's path in it
	// ("iterations", "timeouts.deploy").
	Policy string
	Name   string
	Kind   LimitKind
	// Literal is the value written literally ("5", "30s"); "" for env(...).
	Literal string
	// Env is the variable env(...) reads, Default its literal default
	// ("" when HasDefault is false).
	Env        string
	Default    string
	HasDefault bool
}

// Ref is the value's own name as a reference reads it: `Polling.timeouts.deploy`.
func (v *LimitValue) Ref() string { return v.Policy + "." + v.Name }

// Count resolves a LimitCount value, reading its variable through lookup
// (os.LookupEnv at run time). from says where the value came from, for a
// dry-run: "" for a literal, the variable's name, or "<NAME> unset, default".
// A variable that is set but blank reads as unset, as env() does.
func (v *LimitValue) Count(lookup func(string) (string, bool)) (n int, from string, err error) {
	raw, from, err := v.raw(lookup)
	if err != nil {
		return 0, "", err
	}
	n, ok := positiveCount(raw)
	if !ok {
		return 0, "", fmt.Errorf("limits %q: %s: %s=%q is not a positive whole number (e.g. 5)", v.Policy, v.Name, v.Env, raw)
	}
	return n, from, nil
}

// Duration resolves a LimitDuration value, as Count does.
func (v *LimitValue) Duration(lookup func(string) (string, bool)) (d time.Duration, from string, err error) {
	raw, from, err := v.raw(lookup)
	if err != nil {
		return 0, "", err
	}
	d, ok := positiveDuration(raw)
	if !ok {
		return 0, "", fmt.Errorf("limits %q: %s: %s=%q is not a positive duration (e.g. 30s, 5m, 2h)", v.Policy, v.Name, v.Env, raw)
	}
	return d, from, nil
}

// raw is the text the value resolves to before it is parsed. Only a value
// read from the environment can fail to parse: a literal and a default were
// checked by ReadLimits.
func (v *LimitValue) raw(lookup func(string) (string, bool)) (raw, from string, err error) {
	if v.Env == "" {
		return v.Literal, "", nil
	}
	if s, ok := lookup(v.Env); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s), v.Env, nil
	}
	if v.HasDefault {
		return v.Default, v.Env + " unset, default", nil
	}
	return "", "", fmt.Errorf("limits %q: %s: %s is not set and env(%q) has no default", v.Policy, v.Name, v.Env, v.Env)
}

// LimitsSpec is a `limits` declaration read by ReadLimits.
type LimitsSpec struct {
	Name string
	// Iterations is nil when the declaration has none.
	Iterations *LimitValue
	// Timeouts holds every `timeouts` entry by name, "default" included.
	Timeouts map[string]*LimitValue
}

// DefaultTimeout is the `timeouts.default` entry, nil without one.
func (s LimitsSpec) DefaultTimeout() *LimitValue { return s.Timeouts["default"] }

// Ref returns the value a LimitRef's Path names, or a message saying why it
// names none: only `timeouts.<entry>` is a reference target.
func (s LimitsSpec) Ref(path []string) (*LimitValue, string) {
	if len(path) != 2 || path[0] != "timeouts" {
		return nil, fmt.Sprintf("%s.%s does not name a timeout — write %s.timeouts.<name>", s.Name, strings.Join(path, "."), s.Name)
	}
	v, ok := s.Timeouts[path[1]]
	if !ok {
		return nil, fmt.Sprintf("limits %q declares no timeouts.%s", s.Name, path[1])
	}
	return v, ""
}

// LimitsProblem is one thing wrong with how a `limits` declaration is
// written (ReadLimits). Message names the declaration.
type LimitsProblem struct {
	Pos     lexer.Position
	Message string
}

// ReadLimits reads a `limits` declaration's values as written. A value it
// cannot read is reported and left out of the spec, so lint lists every
// problem and the runtime, which refuses a program lint would, never sees a
// half-read value.
func ReadLimits(l *Limits) (LimitsSpec, []LimitsProblem) {
	spec := LimitsSpec{Name: l.Name, Timeouts: map[string]*LimitValue{}}
	var problems []LimitsProblem
	add := func(pos lexer.Position, format string, args ...any) {
		problems = append(problems, LimitsProblem{Pos: pos, Message: fmt.Sprintf("limits %q: ", l.Name) + fmt.Sprintf(format, args...)})
	}
	seen := map[string]bool{}
	for _, p := range l.Props {
		if seen[p.Name] {
			add(p.Pos, "%s is declared twice", p.Name)
			continue
		}
		seen[p.Name] = true
		switch p.Name {
		case "iterations":
			v, msg := readLimitValue(l.Name, "iterations", LimitCount, p.Value, p.Pos)
			if msg != "" {
				add(p.Pos, "%s", msg)
				continue
			}
			spec.Iterations = v
		case "timeouts":
			obj := BareObject(p.Value)
			if obj == nil {
				add(p.Pos, "timeouts must be an object of named durations, e.g. timeouts: { default: 30s, deploy: 5m }")
				continue
			}
			for _, f := range obj.Fields {
				key := ""
				switch {
				case f.KeyIdent != nil:
					key = *f.KeyIdent
				case f.KeyStr != nil:
					key = *f.KeyStr
				}
				if key == "" || f.Value == nil {
					add(f.Pos, "each timeouts entry is `name: duration`")
					continue
				}
				if _, dup := spec.Timeouts[key]; dup {
					add(f.Pos, "timeouts.%s is declared twice", key)
					continue
				}
				v, msg := readLimitValue(l.Name, "timeouts."+key, LimitDuration, f.Value, f.Pos)
				if msg != "" {
					add(f.Pos, "%s", msg)
					continue
				}
				spec.Timeouts[key] = v
			}
		default:
			add(p.Pos, "unknown property %q — a limits declaration takes iterations and timeouts", p.Name)
		}
	}
	return spec, problems
}

// readLimitValue reads one value: a literal of kind, or env("NAME",
// default?) whose name is a string literal and whose default is a literal of
// kind (or a string in its notation: "5", "30s").
func readLimitValue(policy, name string, kind LimitKind, e *Expr, pos lexer.Position) (*LimitValue, string) {
	v := &LimitValue{Pos: pos, Policy: policy, Name: name, Kind: kind}
	want := "a positive whole number (e.g. 5)"
	if kind == LimitDuration {
		want = "a positive duration (e.g. 30s, 5m, 2h)"
	}
	if lit, ok := limitLiteral(kind, e, false); ok {
		v.Literal = lit
		return v, ""
	}
	if _, isLit := LiteralValue(e); isLit {
		return nil, fmt.Sprintf("%s must be %s", name, want)
	}
	pf := BarePostfix(e)
	if pf == nil || pf.Primary == nil || pf.Primary.Ident != "env" || len(pf.Ops) != 1 || pf.Ops[0].Call == nil {
		return nil, fmt.Sprintf("%s must be a literal or env(\"NAME\", default) — it is read before the run starts, so it cannot be computed", name)
	}
	slots, sensitive, err := EnvCallArgs(pf.Ops[0].Call.Args)
	if err != nil {
		return nil, fmt.Sprintf("%s: %s", name, err)
	}
	if sensitive != nil {
		return nil, fmt.Sprintf("%s: env() takes no sensitive: here — a limit is not a secret", name)
	}
	env, ok := StringValue(slots[0].Value)
	if !ok || strings.TrimSpace(env) == "" {
		return nil, fmt.Sprintf("%s: the variable's name must be a string literal, as in env(\"NAME\", default)", name)
	}
	v.Env = env
	if len(slots) == 2 {
		def, ok := limitLiteral(kind, slots[1].Value, true)
		if !ok {
			return nil, fmt.Sprintf("%s: the default of env(%q) must be %s", name, env, want)
		}
		v.Default, v.HasDefault = def, true
	}
	return v, ""
}

// limitLiteral reads e as a literal of kind, normalised to the text Count /
// Duration parse; a string in that notation is accepted only when
// allowString (an env() default, which env() itself takes as a string).
func limitLiteral(kind LimitKind, e *Expr, allowString bool) (string, bool) {
	if allowString {
		if s, ok := StringValue(e); ok {
			s = strings.TrimSpace(s)
			switch kind {
			case LimitCount:
				if _, ok := positiveCount(s); ok {
					return s, true
				}
			case LimitDuration:
				if _, ok := positiveDuration(s); ok {
					return s, true
				}
			}
			return "", false
		}
	}
	switch kind {
	case LimitCount:
		if n, ok := PositiveIntValue(e); ok {
			return strconv.Itoa(n), true
		}
	case LimitDuration:
		if p := barePrimary(e); p != nil && p.Duration != "" {
			if _, ok := positiveDuration(p.Duration); ok {
				return p.Duration, true
			}
		}
	}
	return "", false
}

func positiveCount(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && n > 0
}

func positiveDuration(s string) (time.Duration, bool) {
	d, ok := ParseDuration(s)
	return d, ok && d > 0
}

// LimitsDecl returns the `limits` declaration name names in p, following
// import aliases (`import { Polling as P } from "..."`); nil when there is
// none. An alias is looked up in p's alias map and, for a program a pass
// rebuilt without that map (lint's partial merge), in the import clauses p
// still holds.
func (p *Program) LimitsDecl(name string) *Limits {
	if p == nil {
		return nil
	}
	seen := map[string]bool{}
	for !seen[name] {
		seen[name] = true
		for _, d := range p.Decls {
			if d != nil && d.Limits != nil && d.Limits.Name == name {
				return d.Limits
			}
		}
		next, ok := p.AliasMap()[name]
		if !ok {
			next, ok = p.importedAs(name)
		}
		if !ok {
			return nil
		}
		name = next
	}
	return nil
}

// importedAs returns the name an `import { Name as alias }` clause of p
// binds alias to.
func (p *Program) importedAs(alias string) (string, bool) {
	for _, d := range p.Decls {
		if d == nil || d.Import == nil {
			continue
		}
		for _, item := range d.Import.Items {
			if item.Alias == alias {
				return item.Name, true
			}
		}
	}
	return "", false
}

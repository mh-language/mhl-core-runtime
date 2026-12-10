package lint

import (
	"fmt"

	"github.com/alecthomas/participle/v2/lexer"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// checkLimits reports how each `limits` declaration is written
// (ast.ReadLimits: its properties, and each value a literal or env("NAME",
// default) with literal arguments) and how a pipeline/workflow uses one:
// the `limits <Name>` header clause and a `timeout <Name>.timeouts.<entry>`
// reference must name a declared policy and value. runtime.FindPipeline
// refuses the same at `mhl run`. Writing a literal `max N` (or a `repeat {
// max_iterations }`) next to a policy with `iterations` is only a warning:
// the literal wins, as a literal `timeout` on a step wins over the policy's
// `timeouts.default` — which, being the point of a default, is no finding.
func checkLimits(file string, prog *ast.Program) []Finding {
	var findings []Finding
	add := func(pos lexer.Position, sev Severity, msg string) {
		findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column, Severity: sev, Message: msg})
	}
	type read struct {
		spec ast.LimitsSpec
		ok   bool // the declaration has no problem of its own
	}
	specs := map[*ast.Limits]read{}
	for _, decl := range prog.Decls {
		if decl.Limits == nil {
			continue
		}
		spec, problems := ast.ReadLimits(decl.Limits)
		for _, pr := range problems {
			add(pr.Pos, SeverityError, pr.Message)
		}
		specs[decl.Limits] = read{spec: spec, ok: len(problems) == 0}
	}
	lookup := func(name string) (read, bool) {
		l := prog.LimitsDecl(name)
		if l == nil {
			return read{}, false
		}
		r, ok := specs[l]
		if !ok { // declared in a module whose own findings are reported there
			spec, problems := ast.ReadLimits(l)
			r = read{spec: spec, ok: len(problems) == 0}
		}
		return r, true
	}

	for _, decl := range prog.Decls {
		p := decl.Pipeline
		if p == nil {
			continue
		}
		kind := pipelineKind(p)
		if p.Limits != "" {
			_, ok := lookup(p.Limits)
			switch {
			case !ok:
				add(p.Pos, SeverityError, fmt.Sprintf("%s %q: limits %q is not declared", kind, p.Name, p.Limits))
			case p.Loop && hasIterations(prog.LimitsDecl(p.Limits)):
				if p.Max != "" {
					add(p.Pos, SeverityWarning, fmt.Sprintf("%s %q: both `max %s` and `limits %s` set the iteration ceiling — `max %s` wins; drop one", kind, p.Name, p.Max, p.Limits, p.Max))
				}
				for _, m := range p.Body {
					if m.Prop != nil && m.Prop.Name == "repeat" && repeatMaxIterationsExpr(m.Prop.Value) != nil {
						add(m.Prop.Pos, SeverityWarning, fmt.Sprintf("%s %q: both `repeat { max_iterations }` and `limits %s` set the iteration ceiling — the repeat block wins; drop one", kind, p.Name, p.Limits))
						break
					}
				}
			}
		}
		checkRef := func(what, name string, ref *ast.LimitRef) {
			if ref == nil {
				return
			}
			r, ok := lookup(ref.Limits)
			if !ok {
				add(ref.Pos, SeverityError, fmt.Sprintf("%s %q: timeout %s: limits %q is not declared", what, name, ref, ref.Limits))
				return
			}
			v, msg := r.spec.Ref(ref.Path)
			// An entry the declaration writes but could not read is reported
			// against the declaration; a reference to it is not a second
			// problem.
			if v == nil && (r.ok || len(ref.Path) != 2 || ref.Path[0] != "timeouts" || !writesTimeout(prog.LimitsDecl(ref.Limits), ref.Path[1])) {
				add(ref.Pos, SeverityError, fmt.Sprintf("%s %q: timeout %s: %s", what, name, ref, msg))
			}
		}
		for _, m := range p.Body {
			if m.Parallel != nil {
				checkRef("parallel group", m.Parallel.Name, m.Parallel.TimeoutRef)
			}
			for _, s := range pipelineMemberSteps(m) {
				checkRef("step", s.Name, s.TimeoutRef)
			}
		}
	}
	return findings
}

// hasIterations reports whether l declares `iterations` — written at all,
// valid or not: an invalid one is reported against the declaration, and
// still means its author gave the loop a ceiling.
func hasIterations(l *ast.Limits) bool {
	if l == nil {
		return false
	}
	for _, p := range l.Props {
		if p.Name == "iterations" {
			return true
		}
	}
	return false
}

// writesTimeout reports whether l writes a `timeouts` entry named key,
// whether or not its value is valid.
func writesTimeout(l *ast.Limits, key string) bool {
	if l == nil {
		return false
	}
	for _, p := range l.Props {
		if p.Name != "timeouts" {
			continue
		}
		if obj := ast.BareObject(p.Value); obj != nil {
			for _, f := range obj.Fields {
				if (f.KeyIdent != nil && *f.KeyIdent == key) || (f.KeyStr != nil && *f.KeyStr == key) {
					return true
				}
			}
		}
	}
	return false
}

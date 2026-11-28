package ast

// NotAssignable is the error the interpreter raises, and the finding lint
// reports, for an assignment whose target AssignTarget rejects.
const NotAssignable = "assignment target must be a variable or a field or index of one (x, x.field, x[i]), not a call, a slice or an optional access"

// AssignTarget reads an assignment target — the left side of `=`/`+=`, or
// the receiver of a statement-level `recv.append(x)` (which means `recv =
// recv.append(x)`) — when it has one of the two assignable shapes:
//
//   - a variable, then any chain of `.field` and `[index]` trailers: `x`,
//     `x.f`, `arr[i]`, `cfg.models[0].name`;
//   - `self.name` or `base.name` — a pipeline-scoped input/var/mem — then
//     the same kind of chain: `self.spec.attempts`, `base.pool[0]`.
//
// name is the variable (for `self.`/`base.`, the member right after it),
// pipeline reports the `self.`/`base.` form, and path is the chain written
// through on top of name — empty for a whole-value assignment. A call, a
// slice, an optional (`?.`) trailer or a `with` anywhere makes the target
// not assignable (ok false), and so does a bare `self`.
//
// `base.name` is reported as the pipeline form whatever the scope holds:
// where a variable named `base` is in scope, `base.x` is a field of that
// variable instead (as on the read side), and only the caller knows the
// scope — interpreter.execAssign and lint.checkAssignTarget both check it.
// This is the one definition of an assignable target the interpreter and
// lint share, so the two cannot drift.
func AssignTarget(p *Postfix) (name string, pipeline bool, path []*Trailer, ok bool) {
	if p == nil || p.Primary == nil || p.Primary.Ident == "" || len(p.WithTail) > 0 {
		return "", false, nil, false
	}
	for _, op := range p.Ops {
		if op.Index == nil && (op.Member == "" || op.Optional) {
			return "", false, nil, false
		}
	}
	id := p.Primary.Ident
	if (id == "self" || id == "base") && len(p.Ops) > 0 && p.Ops[0].Member != "" {
		return p.Ops[0].Member, true, p.Ops[1:], true
	}
	if id == "self" {
		return "", false, nil, false
	}
	return id, false, p.Ops, true
}

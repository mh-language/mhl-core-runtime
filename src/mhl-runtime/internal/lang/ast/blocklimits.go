package ast

import (
	"math"

	"github.com/alecthomas/participle/v2/lexer"
)

// PositiveIntValue reads e as a bare positive integer literal (`3`). ok is
// false for anything else: a computed expression (`env("N")`,
// `json.parse(...)`), zero, a negative or a fractional number.
func PositiveIntValue(e *Expr) (int, bool) {
	n, ok := NumberValue(e)
	if !ok || n <= 0 || n != math.Trunc(n) {
		return 0, false
	}
	return int(n), true
}

// BlockLimitProblem is one limit of a deprecated `repeat:` / `spawn:` body
// block that the runtime cannot honour (Pipeline.BlockLimitProblems).
// Message names the block, not the declaration: callers prefix it.
type BlockLimitProblem struct {
	Pos     lexer.Position
	Message string
}

// blockLimits are the deprecated body blocks whose fields are limits, each
// with the one field that is: what the runtime does when it cannot read the
// value, and where the limit is written today.
var blockLimits = []struct {
	prop, field, unread, instead string
}{
	{"repeat", "max_iterations", "the loop would have no ceiling",
		"write the ceiling in the header: `loop workflow X max N`"},
	{"spawn", "max_concurrency", "the default of 4 would apply",
		"put the limit on the statement: `spawn xs concurrency N = Agent.run(...) for item in items`"},
}

// BlockLimitProblems reports each `repeat: { max_iterations }` / `spawn: {
// max_concurrency }` limit that is not a positive integer literal, and each
// of those blocks that is not an object literal. runtime.PipelineFromAST
// reads them off the AST before the run starts (repeatConfigFromExpr,
// spawnConfigFromExpr), so it cannot evaluate a computed value: without
// this check such a value — `max_iterations: json.parse(env("N"))` — was
// silently dropped and the loop ran with no ceiling. internal/lang/lint
// reports these; runtime.FindPipeline refuses to run a pipeline that has
// one, since `mhl run` does not lint.
func (p *Pipeline) BlockLimitProblems() []BlockLimitProblem {
	var out []BlockLimitProblem
	for _, m := range p.Body {
		if m.Prop == nil {
			continue
		}
		for _, bl := range blockLimits {
			if m.Prop.Name != bl.prop {
				continue
			}
			obj := BareObject(m.Prop.Value)
			if obj == nil {
				out = append(out, BlockLimitProblem{Pos: m.Prop.Pos,
					Message: "`" + bl.prop + ": { ... }` must be an object literal — it is read before the run starts, so a computed value cannot be honoured; " + bl.instead})
				continue
			}
			v, ok := objectField(obj, bl.field)
			if !ok {
				continue
			}
			if _, ok := PositiveIntValue(v); !ok {
				out = append(out, BlockLimitProblem{Pos: v.Pos,
					Message: "`" + bl.prop + ": { " + bl.field + " }` must be a positive integer literal (e.g. 3) — it is read before the run starts, so any other value cannot be honoured and " + bl.unread + "; " + bl.instead})
			}
		}
	}
	return out
}

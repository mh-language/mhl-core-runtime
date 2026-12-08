package ast

import (
	"fmt"
	"math"
	"strings"

	"github.com/alecthomas/participle/v2/lexer"
)

// Eval declares a quality measurement of a workflow over a set of cases. Only
// `mhl eval` runs it; `mhl run`, `mhl test` and the servers ignore it:
//
//	eval TicketSummary {
//	    workflow: Summarize
//	    cases: "tickets.jsonl"
//	    repeat: 3
//	    score: {
//	        mentions_id: (c, run) -> run.output.text.contains(c.expected.id)
//	        brevity: Rubric.brevity
//	    }
//	    threshold: { mentions_id: 0.9 }
//	}
//
// Its properties are read by ReadEvalConfig (lint and internal/engine/interpreter's
// eval_suite.go).
type Eval struct {
	Pos   lexer.Position
	Name  string      `parser:"'eval' @Ident"`
	Props []*Property `parser:"'{' @@* '}'"`
}

// EvalBodyProperty is one property an eval body may declare.
type EvalBodyProperty struct {
	Name string
	// Doc is the one-line detail shown in editor completion.
	Doc string
}

// EvalBodyProperties is the allow-list of eval body properties, in the order
// the "unknown property" diagnostic lists them.
var EvalBodyProperties = []EvalBodyProperty{
	{Name: "workflow", Doc: "Name — required; the pipeline or workflow each case runs, as Name.run(inputs: case.input) would in a test"},
	{Name: "cases", Doc: `"cases.jsonl" (one {input, expected, id?, decisions?} object per line, relative to this file) or an expression yielding an array of such objects — required`},
	{Name: "repeat", Doc: "positive integer (default 1): runs per case, to measure variation; mhl eval --repeat overrides it"},
	{Name: "concurrency", Doc: "positive integer (default 1): runs at once; mhl eval --concurrency overrides it"},
	{Name: "score", Doc: "{ name: (case, run) -> ..., name: Tool.method } — required; each scorer returns a number from 0 to 1, or true (1) / false (0)"},
	{Name: "threshold", Doc: "{ name: 0.9 } — the lowest mean score a scorer may reach; below it mhl eval fails"},
}

// EvalConfig is an eval's properties, read from the literals in its body.
type EvalConfig struct {
	// Workflow names the pipeline or workflow each case runs.
	Workflow string
	// Cases is the `cases:` value: CasesFile when it is a string literal,
	// else an expression the interpreter evaluates.
	Cases     *Expr
	CasesFile string
	// Repeat and Concurrency default to 1.
	Repeat      int
	Concurrency int
	Scorers     []EvalScorer
	// Thresholds maps a scorer's name to the lowest mean it may reach.
	Thresholds map[string]float64
}

// EvalScorer is one entry of an eval's `score:` object: a two-parameter
// lambda, `(case, run) -> ...`, or a reference to a tool method,
// `Rubric.brevity`, called with the case and the run.
type EvalScorer struct {
	Name   string
	Pos    lexer.Position
	Expr   *Expr
	Lambda *Lambda
	// Tool and Method name the referenced tool method when Lambda is nil.
	Tool, Method string
}

// ReadEvalConfig reads eval's properties. Every problem is an error: an unknown
// or repeated property, a missing required one, or a value of the wrong
// shape.
func ReadEvalConfig(e *Eval) (EvalConfig, error) {
	cfg := EvalConfig{Repeat: 1, Concurrency: 1}
	known := map[string]bool{}
	for _, p := range EvalBodyProperties {
		known[p.Name] = true
	}
	seen := map[string]bool{}
	fail := func(format string, args ...any) (EvalConfig, error) {
		return EvalConfig{}, fmt.Errorf("eval %q: "+format, append([]any{e.Name}, args...)...)
	}
	for _, p := range e.Props {
		if !known[p.Name] {
			return fail("unknown property %q — an eval reads only %s", p.Name, EvalPropertyList())
		}
		if seen[p.Name] {
			return fail("%s is declared twice", p.Name)
		}
		seen[p.Name] = true
		switch p.Name {
		case "workflow":
			name, ok := IdentValue(p.Value)
			if !ok {
				return fail("workflow must name a declared pipeline or workflow")
			}
			cfg.Workflow = name
		case "cases":
			cfg.Cases = p.Value
			if path, ok := StringValue(p.Value); ok {
				if path == "" {
					return fail("cases must not be empty")
				}
				cfg.CasesFile = path
			}
		case "repeat", "concurrency":
			n, ok := NumberValue(p.Value)
			if !ok || n < 1 || n != math.Trunc(n) {
				return fail("%s must be a positive integer", p.Name)
			}
			if p.Name == "repeat" {
				cfg.Repeat = int(n)
			} else {
				cfg.Concurrency = int(n)
			}
		case "score":
			scorers, err := evalScorers(e.Name, p.Value)
			if err != nil {
				return EvalConfig{}, err
			}
			cfg.Scorers = scorers
		case "threshold":
			obj := BareObject(p.Value)
			if obj == nil {
				return fail("threshold must be an object: threshold: { scorer: 0.9 }")
			}
			cfg.Thresholds = map[string]float64{}
			for _, f := range obj.Fields {
				key, ok := objectFieldKey(f)
				if !ok {
					return fail("threshold must be an object: threshold: { scorer: 0.9 }")
				}
				n, ok := NumberValue(f.Value)
				if !ok || n < 0 || n > 1 {
					return fail("threshold.%s must be a number from 0 to 1", key)
				}
				cfg.Thresholds[key] = n
			}
		}
	}
	switch {
	case cfg.Workflow == "":
		return fail("has no workflow: workflow: Name")
	case cfg.Cases == nil:
		return fail(`has no cases: cases: "cases.jsonl"`)
	case len(cfg.Scorers) == 0:
		return fail("has no scorers: score: { name: (case, run) -> ... }")
	}
	for key := range cfg.Thresholds {
		if !cfg.hasScorer(key) {
			return fail("threshold.%s names no scorer of score", key)
		}
	}
	return cfg, nil
}

func (c EvalConfig) hasScorer(name string) bool {
	for _, s := range c.Scorers {
		if s.Name == name {
			return true
		}
	}
	return false
}

func evalScorers(evalName string, value *Expr) ([]EvalScorer, error) {
	obj := BareObject(value)
	if obj == nil {
		return nil, fmt.Errorf("eval %q: score must be an object: score: { name: (case, run) -> ... }", evalName)
	}
	var scorers []EvalScorer
	seen := map[string]bool{}
	for _, f := range obj.Fields {
		key, ok := objectFieldKey(f)
		if !ok {
			return nil, fmt.Errorf("eval %q: score must be an object: score: { name: (case, run) -> ... }", evalName)
		}
		if seen[key] {
			return nil, fmt.Errorf("eval %q: scorer %s is declared twice", evalName, key)
		}
		seen[key] = true
		s := EvalScorer{Name: key, Pos: f.Pos, Expr: f.Value}
		if l, ok := LambdaValue(f.Value); ok {
			if len(l.Params) != 2 {
				return nil, fmt.Errorf("eval %q: scorer %s takes the case and the run: (case, run) -> ..., not %d parameter(s)", evalName, key, len(l.Params))
			}
			s.Lambda = l
		} else if recv, member, ok := MemberRef(f.Value); ok {
			s.Tool, s.Method = recv, member
		} else {
			return nil, fmt.Errorf("eval %q: scorer %s must be a lambda, (case, run) -> ..., or a tool method, Tool.method", evalName, key)
		}
		scorers = append(scorers, s)
	}
	return scorers, nil
}

// objectFieldKey is f's key, written as an identifier or a string; ok is
// false for a shorthand field.
func objectFieldKey(f *ObjectField) (string, bool) {
	switch {
	case f.KeyIdent != nil:
		return *f.KeyIdent, true
	case f.KeyStr != nil:
		return *f.KeyStr, true
	}
	return "", false
}

// EvalPropertyList renders EvalBodyProperties for a diagnostic.
func EvalPropertyList() string {
	names := make([]string, len(EvalBodyProperties))
	for i, p := range EvalBodyProperties {
		names[i] = p.Name
	}
	return strings.Join(names, ", ")
}

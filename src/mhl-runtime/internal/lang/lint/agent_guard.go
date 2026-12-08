package lint

import (
	"fmt"

	"github.com/alecthomas/participle/v2/lexer"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// checkAgentGuard reports an agent's `guard:` the runtime would refuse
// (interpreter/agent_guard.go): a shape ast.AgentGuardConfig rejects, and a
// `Tool.method` check that names no declared method, an internal one, or one
// that cannot take the text as its only argument. Undefined names inside a
// lambda check are undefWalker's.
func checkAgentGuard(file string, prog *ast.Program, name string, a *ast.Agent) []Finding {
	var prop *ast.Property
	for _, p := range a.Props {
		if p.Name == "guard" {
			prop = p
		}
	}
	if prop == nil {
		return nil
	}
	at := func(pos lexer.Position, format string, args ...any) Finding {
		return Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column, Message: fmt.Sprintf(format, args...)}
	}
	named := *a
	named.Name = name
	cfg, _, err := ast.AgentGuardConfig(&named)
	if err != nil {
		return []Finding{at(prop.Pos, "%v", err)}
	}
	var findings []Finding
	for _, list := range []struct {
		phase  string
		checks []ast.GuardCheck
	}{{ast.GuardInput, cfg.Input}, {ast.GuardOutput, cfg.Output}} {
		for _, c := range list.checks {
			if c.Lambda != nil {
				continue
			}
			pos := c.Expr.Pos
			tool, ok := findTool(prog, c.Tool)
			if !ok {
				findings = append(findings, at(pos, "agent %q: %s guard %s: %s is not a declared tool", name, list.phase, c.Label(0), c.Tool))
				continue
			}
			var method *ast.ToolMethod
			for _, m := range tool.Methods {
				if m.Name == c.Method {
					method = m
				}
			}
			switch {
			case method == nil:
				findings = append(findings, at(pos, "agent %q: %s guard %s: tool %s has no method %q", name, list.phase, c.Label(0), tool.Name, c.Method))
			case method.Internal:
				findings = append(findings, at(pos, "agent %q: %s guard %s is internal to tool %s", name, list.phase, c.Label(0), tool.Name))
			default:
				if required := ast.RequiredParamCount(method.Params); required > 1 || len(method.Params) < 1 {
					findings = append(findings, at(pos, "agent %q: %s guard %s is called with the text as its only argument, but it %s",
						name, list.phase, c.Label(0), paramArityText(required, len(method.Params))))
				}
			}
		}
	}
	return findings
}

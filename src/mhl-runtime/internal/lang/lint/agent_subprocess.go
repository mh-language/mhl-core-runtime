package lint

import (
	"fmt"
	"strings"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// checkAgentSubprocess validates the properties that shape an agent's
// subprocess beyond command/args — `cwd:`, `env:`, `env_remove:`,
// `env_clear:`, `sandbox:`, `log:` and `log_mode:` — when they are written as literals,
// mirroring the interpreter (agent_process.go, process_env.go): cwd and log
// must be strings, log_mode must be "append" or "truncate" and means nothing
// without log, env/env_remove/env_clear must be an object of strings, an
// array of names and a bool, and cwd and the env properties only apply to a
// subprocess (cli/*), never to an ollama/* HTTP call. An expression is only
// known at run time and is left to the interpreter.
func checkAgentSubprocess(file, name string, a *ast.Agent) []Finding {
	var findings []Finding
	add := func(p *ast.Property, msg string) {
		findings = append(findings, Finding{File: fileAt(file, p.Pos), Line: p.Pos.Line, Column: p.Pos.Column,
			Message: fmt.Sprintf("agent %q: %s", name, msg)})
	}
	engine, _ := ast.AgentEngine(a)
	var logProp, modeProp *ast.Property
	for _, p := range a.Props {
		switch p.Name {
		case "cwd":
			if strings.HasPrefix(engine, "ollama/") {
				add(p, "cwd applies only to a subprocess (cli/*) agent, not to "+engine)
			}
			if v, literal := ast.LiteralValue(p.Value); literal {
				if _, ok := v.(string); !ok {
					add(p, "cwd must be a string (a directory path)")
				}
			}
		case "env", "env_remove", "env_clear":
			if strings.HasPrefix(engine, "ollama/") {
				add(p, p.Name+" applies only to a subprocess (cli/*) agent, not to "+engine)
			}
			if msg := processEnvLiteralProblem(p.Name, p.Value); msg != "" {
				add(p, msg)
			}
		case "sandbox":
			if strings.HasPrefix(engine, "ollama/") {
				add(p, "sandbox applies only to a subprocess (cli/*) agent, not to "+engine)
			}
			for _, msg := range ast.SandboxExprProblems(p.Value) {
				add(p, msg)
			}
		case "log":
			logProp = p
			if v, literal := ast.LiteralValue(p.Value); literal {
				if _, ok := v.(string); !ok {
					add(p, "log must be a string (a file path)")
				}
			}
		case "log_mode":
			modeProp = p
		case "args":
			findings = append(findings, checkArgsElements(file, name, p)...)
		}
	}
	if modeProp != nil {
		if _, err := ast.AgentLogMode(a); err != nil {
			add(modeProp, `log_mode must be "append" or "truncate"`)
		} else if logProp == nil {
			add(modeProp, "log_mode has no effect without log")
		}
	}
	return findings
}

// checkArgsElements reports an `args:` array literal element the runtime
// would reject because it is a literal of some other type than string — a
// plain element (`42`) or an element of a spread literal (`...[1]`). A
// non-array spread operand is checkSpreadLiterals' finding.
func checkArgsElements(file, name string, p *ast.Property) []Finding {
	arr := ast.BareArray(p.Value)
	if arr == nil {
		return nil
	}
	var findings []Finding
	add := func(item *ast.Expr, msg string) {
		findings = append(findings, Finding{File: fileAt(file, item.Pos), Line: item.Pos.Line, Column: item.Pos.Column,
			Message: fmt.Sprintf("agent %q: %s", name, msg)})
	}
	for i, item := range arr.Items {
		if v, literal := spreadOperandLiteral(item); literal {
			if elems, ok := v.([]any); ok {
				for j, e := range elems {
					if _, isString := e.(string); !isString {
						add(item, fmt.Sprintf("args: element %d of a spread (...) must be a string, got %s", j, literalTypeName(e)))
					}
				}
			}
			continue
		}
		if v, literal := ast.LiteralValue(item); literal {
			if _, isString := v.(string); !isString {
				add(item, fmt.Sprintf("args[%d] must be a string, got %s", i, literalTypeName(v)))
			}
		}
	}
	return findings
}

// processEnvLiteralProblem reports what the interpreter (processEnv) would
// refuse in a literal `env:` (an object of strings), `env_remove:` (an array
// of names) or `env_clear:` (a bool); "" when the value is fine or is only
// known at run time.
func processEnvLiteralProblem(name string, e *ast.Expr) string {
	if name == "env" {
		if obj := ast.BareObject(e); obj != nil {
			for _, f := range obj.Fields {
				if f.Value == nil {
					continue
				}
				v, literal := ast.LiteralValue(f.Value)
				if _, isString := v.(string); literal && !isString {
					key := ""
					switch {
					case f.KeyStr != nil:
						key = *f.KeyStr
					case f.KeyIdent != nil:
						key = *f.KeyIdent
					}
					return fmt.Sprintf("env: the value of %q must be a string, got %s", key, literalTypeName(v))
				}
			}
			return ""
		}
	}
	v, literal := ast.LiteralValue(e)
	if !literal || v == nil {
		return ""
	}
	switch name {
	case "env":
		return "env must be an object of strings, got " + literalTypeName(v)
	case "env_remove":
		items, ok := v.([]any)
		if !ok {
			return "env_remove must be an array of variable names, got " + literalTypeName(v)
		}
		for i, item := range items {
			if _, isString := item.(string); !isString {
				return fmt.Sprintf("env_remove[%d] must be a string, got %s", i, literalTypeName(item))
			}
		}
	case "env_clear":
		if _, ok := v.(bool); !ok {
			return "env_clear must be a bool, got " + literalTypeName(v)
		}
	}
	return ""
}

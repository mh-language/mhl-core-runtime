package lint

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/alecthomas/participle/v2/lexer"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// checkEvals reports an `eval` that `mhl eval` would refuse
// (interpreter/eval_suite.go): a shape ast.ReadEvalConfig rejects, a workflow
// that is not a declared non-loop pipeline or workflow, a `cases:` file that
// does not exist beside the declaring file, and a `Tool.method` scorer that
// names no declared method, an internal one, or one that cannot take the case
// and the run. Undefined names in a lambda scorer are undefWalker's.
func checkEvals(file string, prog *ast.Program) []Finding {
	var findings []Finding
	at := func(pos lexer.Position, format string, args ...any) {
		findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column, Message: fmt.Sprintf(format, args...)})
	}
	for _, decl := range prog.Decls {
		e := decl.Eval
		if e == nil {
			continue
		}
		cfg, err := ast.ReadEvalConfig(e)
		if err != nil {
			at(e.Pos, "%v", err)
			continue
		}
		prop := func(name string) lexer.Position {
			for _, p := range e.Props {
				if p.Name == name {
					return p.Pos
				}
			}
			return e.Pos
		}
		switch runnable, loop := runnableKind(prog, cfg.Workflow); {
		case !runnable:
			at(prop("workflow"), "eval %q: workflow %s is not a declared pipeline or workflow", e.Name, cfg.Workflow)
		case loop:
			at(prop("workflow"), "eval %q: %s is a loop workflow, which an eval cannot run yet", e.Name, cfg.Workflow)
		}
		if cfg.CasesFile != "" {
			path := cfg.CasesFile
			if !filepath.IsAbs(path) {
				path = filepath.Join(filepath.Dir(fileAt(file, e.Pos)), path)
			}
			if _, err := os.Stat(path); err != nil {
				at(prop("cases"), "eval %q: cases file %s not found", e.Name, cfg.CasesFile)
			}
		}
		for _, s := range cfg.Scorers {
			if s.Lambda != nil {
				continue
			}
			tool, ok := findTool(prog, s.Tool)
			if !ok {
				at(s.Pos, "eval %q: scorer %s: %s is not a declared tool", e.Name, s.Name, s.Tool)
				continue
			}
			var method *ast.ToolMethod
			for _, m := range tool.Methods {
				if m.Name == s.Method {
					method = m
				}
			}
			switch {
			case method == nil:
				at(s.Pos, "eval %q: scorer %s: tool %s has no method %q", e.Name, s.Name, tool.Name, s.Method)
			case method.Internal:
				at(s.Pos, "eval %q: scorer %s: %s.%s is internal to tool %s", e.Name, s.Name, tool.Name, s.Method, tool.Name)
			default:
				if required := ast.RequiredParamCount(method.Params); required > 2 || len(method.Params) < 2 {
					at(s.Pos, "eval %q: scorer %s: %s.%s is called with the case and the run, but it %s",
						e.Name, s.Name, tool.Name, s.Method, paramArityText(required, len(method.Params)))
				}
			}
		}
	}
	return findings
}

// runnableKind reports whether name (an import alias allowed) is a declared
// pipeline, workflow or workflow alias, and whether it is a loop one.
func runnableKind(prog *ast.Program, name string) (runnable, loop bool) {
	name = resolveName(prog, name)
	for _, d := range prog.Decls {
		switch {
		case d.Pipeline != nil && d.Pipeline.Name == name:
			runnable, loop = true, loop || d.Pipeline.Loop
		case d.Alias != nil && d.Alias.Name == name:
			runnable = true
		}
	}
	return runnable, loop
}

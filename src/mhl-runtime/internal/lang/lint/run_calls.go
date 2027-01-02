package lint

import (
	"fmt"
	"reflect"

	"github.com/alecthomas/participle/v2/lexer"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/types"
)

// checkRunCallArguments holds every `Agent.run(...)` and `Router.delegate(...)`
// call in the program to the arguments the runtime accepts (runArgProblems:
// named only, a run argument or a declared input, every required input
// present) — wherever the call is written: a workflow step, a tool method
// (block or single-expression body), a test, a lambda, a hook, an agent's
// own before/after, or nested inside another expression
// (`json.parse(Coder.run(...))`). checkAgentCall only ever saw a bare call
// statement inside a pipeline step, so the same typo passed silently from a
// tool method — where a host calling agents through a `tool` keeps all of
// them.
//
// It walks the AST by reflection, like parser.checkSpreadPlacement, so a
// call site in a node added to the grammar later is covered too. The same
// walk checks a literal `sandbox:` of every cmd.exec/cmd.exec_all call.
func checkRunCallArguments(file string, prog *ast.Program, aliases map[string]types.Type) []Finding {
	w := runCallWalker{file: file, prog: prog, aliases: aliases, seen: map[*ast.Call]bool{}}
	w.walk(reflect.ValueOf(prog), lexer.Position{})
	return w.findings
}

type runCallWalker struct {
	file     string
	prog     *ast.Program
	aliases  map[string]types.Type
	seen     map[*ast.Call]bool
	findings []Finding
}

var (
	lintExprType    = reflect.TypeOf(ast.Expr{})
	lintPostfixType = reflect.TypeOf(ast.Postfix{})
)

// walk visits v; pos is the position of the innermost enclosing Expr — a
// Postfix carries none of its own.
func (w *runCallWalker) walk(v reflect.Value, pos lexer.Position) {
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface:
		if !v.IsNil() {
			w.walk(v.Elem(), pos)
		}
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			w.walk(v.Index(i), pos)
		}
	case reflect.Struct:
		switch v.Type() {
		case lintExprType:
			pos = v.Addr().Interface().(*ast.Expr).Pos
		case lintPostfixType:
			w.postfix(v.Addr().Interface().(*ast.Postfix), pos)
		}
		t := v.Type()
		for i := 0; i < v.NumField(); i++ {
			if t.Field(i).PkgPath == "" {
				w.walk(v.Field(i), pos)
			}
		}
	}
}

func (w *runCallWalker) postfix(p *ast.Postfix, pos lexer.Position) {
	if msg := deprecatedName(p); msg != "" {
		w.findings = append(w.findings, Finding{File: fileAt(w.file, pos), Line: pos.Line, Column: pos.Column, Severity: SeverityWarning, Message: msg})
	}
	if p.Primary == nil || p.Primary.Ident == "" || len(p.Ops) < 2 || p.Ops[1].Call == nil || p.Ops[0].Optional {
		return
	}
	call := p.Ops[1].Call
	if w.seen[call] {
		return
	}
	w.seen[call] = true
	name := resolveName(w.prog, p.Primary.Ident)
	var problems []string
	switch p.Ops[0].Member {
	case "run":
		agent, ok := findAgent(w.prog, name)
		if !ok {
			// A router's run accepts what delegate does.
			if router, isRouter := findRouter(w.prog, name); isRouter {
				problems = runArgProblems(p.Primary.Ident+".run", call, w.aliases, routerAgentDecls(w.prog, router)...)
				break
			}
			return // "agent not found" is checkAgentCall's / the undefined-name check's
		}
		problems = runArgProblems(p.Primary.Ident+".run", call, w.aliases, agent)
	case "delegate":
		router, ok := findRouter(w.prog, name)
		if !ok {
			return
		}
		problems = runArgProblems(p.Primary.Ident+".delegate", call, w.aliases, routerAgentDecls(w.prog, router)...)
		w.findings = append(w.findings, Finding{File: fileAt(w.file, pos), Line: pos.Line, Column: pos.Column, Severity: SeverityWarning,
			Message: fmt.Sprintf("`%s.delegate(...)` is deprecated — a router is called like an agent: `%s.run(...)`", p.Primary.Ident, p.Primary.Ident)})
	case "exec", "exec_all":
		if p.Primary.Ident != "cmd" {
			return
		}
		for _, arg := range call.Args {
			if arg.Name == "sandbox" && arg.Value != nil {
				for _, msg := range ast.SandboxExprProblems(arg.Value) {
					problems = append(problems, "cmd."+p.Ops[0].Member+": "+msg)
				}
			}
		}
	default:
		problems = misnamedToolArgs(w.prog, name, p.Ops[0].Member, call)
	}
	for _, msg := range problems {
		w.findings = append(w.findings, Finding{File: fileAt(w.file, pos), Line: pos.Line, Column: pos.Column, Message: msg})
	}
}

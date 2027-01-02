package lint

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// paramNames lists params by name, comma-separated, for a message.
func paramNames(params []*ast.Param) string {
	names := make([]string, len(params))
	for i, p := range params {
		names[i] = p.Name
	}
	return strings.Join(names, ", ")
}

// checkLoopControl reports the two loop statements other languages have and
// mhl does not, which otherwise only show at run time:
//
//   - `continue` does not exist: the statement reads an undefined variable,
//     and fails only when the loop reaches it — an error;
//   - `break` inside a `for`/`while` does not leave the loop: it ends the
//     whole run — a warning, since ending the run from inside a loop is also
//     a thing a program may mean.
func checkLoopControl(file string, prog *ast.Program) []Finding {
	var findings []Finding
	reported := map[*ast.Statement]bool{}
	var inLoop func(body []*ast.Statement)
	inLoop = func(body []*ast.Statement) {
		for _, s := range body {
			switch {
			case s.Break != nil && !reported[s]:
				reported[s] = true
				findings = append(findings, Finding{File: fileAt(file, s.Pos), Line: s.Pos.Line, Column: s.Pos.Column, Severity: SeverityWarning,
					Message: "`break` inside a loop does not leave the loop: it ends the whole run — to stop iterating, select the items first (`.find(...)`, `.filter(...)`) or loop `while` a flag holds"})
			case s.If != nil:
				inLoop(s.If.Then)
				inLoop(s.If.Else)
			case s.Try != nil:
				inLoop(s.Try.Body)
				inLoop(s.Try.Catch)
				inLoop(s.Try.Finally)
			case s.While != nil:
				inLoop(s.While.Body)
			case s.ForIn != nil:
				inLoop(s.ForIn.Body)
			}
		}
	}
	walkStatements(reflect.ValueOf(prog), func(s *ast.Statement) {
		switch {
		case s.While != nil:
			inLoop(s.While.Body)
		case s.ForIn != nil:
			inLoop(s.ForIn.Body)
		case s.Expr != nil:
			if pf := ast.BarePostfix(s.Expr.Expr); pf != nil && pf.Primary != nil && pf.Primary.Ident == "continue" && len(pf.Ops) == 0 && len(pf.WithTail) == 0 {
				findings = append(findings, Finding{File: fileAt(file, s.Pos), Line: s.Pos.Line, Column: s.Pos.Column,
					Message: "`continue` does not exist in mhl — skip an item with an `if` around the rest of the body, or `.filter(...)` the items before the loop"})
			}
		}
	})
	return findings
}

// checkAfterHookRefusals warns on an agent's `after` hook that calls
// `fail(...)`: it runs once, on the final response, after the retries, the
// fallbacks and the cache — so a response refused there is already cached,
// is never retried and never reaches a fallback, and the failure is not a
// guardrail's. A check that refuses a response belongs in `guard: { output:
// [...] }`; `after` is for reading or rewriting the response.
func checkAfterHookRefusals(file string, prog *ast.Program) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Agent == nil {
			continue
		}
		lambda, ok := agentHookLambda(decl.Agent, "after")
		if !ok {
			continue
		}
		walkStatements(reflect.ValueOf(lambda), func(s *ast.Statement) {
			if s.Expr == nil {
				return
			}
			pf := ast.BarePostfix(s.Expr.Expr)
			if pf == nil || pf.Primary == nil || pf.Primary.Ident != "fail" || len(pf.Ops) != 1 || pf.Ops[0].Call == nil {
				return
			}
			findings = append(findings, Finding{File: fileAt(file, s.Pos), Line: s.Pos.Line, Column: s.Pos.Column, Severity: SeverityWarning,
				Message: "agent \"" + decl.Agent.Name + "\": `after` refuses the response with fail(...), after the retries, the fallbacks and the cache — a response refused here is already cached and gets no retry; check it in `guard: { output: [...] }`, which refuses it before it is accepted"})
		})
	}
	return findings
}

// misnamedToolArgs reports the arguments of a `Tool.method(...)` call whose
// name is not the parameter at their position. Tool methods bind by
// position and never read an argument's name, so `T.sub(b: 1, a: 10)` puts 1
// in `a`: the name says one thing and the call does another. A name that
// matches its position is only a label and is left alone.
func misnamedToolArgs(prog *ast.Program, toolName, method string, call *ast.Call) []string {
	tool, ok := findTool(prog, toolName)
	if !ok {
		return nil
	}
	for _, m := range tool.Methods {
		if m.Name != method {
			continue
		}
		var problems []string
		for i, arg := range call.Args {
			if arg.Name == "" || i >= len(m.Params) || arg.Name == m.Params[i].Name {
				continue
			}
			problems = append(problems, fmt.Sprintf("%s.%s: argument %d is named %q, but tool methods bind by position and parameter %d is %q — pass the arguments in the declared order: %s(%s)",
				toolName, method, i+1, arg.Name, i+1, m.Params[i].Name, method, paramNames(m.Params)))
		}
		return problems
	}
	return nil
}

// deprecatedName is the warning for a call by a name that has a twin: the
// assertion `not_equal`, which `are_not_equal` is, and the native op
// `fs.list`, which `dir.list` is. "" for any other call. Each is reported
// once: w.seen is not consulted, since neither is a call runCallWalker
// otherwise checks.
func deprecatedName(p *ast.Postfix) string {
	if p.Primary == nil || len(p.Ops) == 0 {
		return ""
	}
	switch {
	case p.Primary.Ident == "not_equal" && p.Ops[0].Call != nil:
		return "`not_equal(...)` is deprecated — it is the assertion `are_not_equal(...)` under a second name; write that one"
	case p.Primary.Ident == "fs" && len(p.Ops) >= 2 && p.Ops[0].Member == "list" && !p.Ops[0].Optional && p.Ops[1].Call != nil:
		return "`fs.list(...)` is deprecated — it is `dir.list(...)` under a second name; write that one"
	}
	return ""
}

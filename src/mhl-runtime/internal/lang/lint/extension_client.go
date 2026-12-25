package lint

import (
	"fmt"
	"strings"

	"github.com/alecthomas/participle/v2/lexer"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/types"
)

// checkExtensionCallerScope warns on an extension property that reads a name
// the declaration cannot resolve on its own. Properties are evaluated at each
// call, in the caller's scope, so such a name is whatever the caller happens
// to have under it: nothing in the declaration says so, and a caller without
// it fails only at run time. `Name with { ... }` sets the property where the
// value is.
//
// A warning, since the program may work. An `extension model` is skipped: an
// agent's `engine:` takes a bare name, so it has no `with` to move to.
func checkExtensionCallerScope(file string, prog *ast.Program) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		kind, name, props, ok := ast.AsExtension(decl)
		if !ok || kind == extension.ModelKind {
			continue
		}
		for _, p := range props {
			if p == nil {
				continue
			}
			var free []string
			seen := map[string]bool{}
			u := &undefWalker{file: file, prog: prog, free: func(n string) {
				if !seen[n] {
					seen[n] = true
					free = append(free, fmt.Sprintf("%q", n))
				}
			}}
			u.expr(p.Value, map[string]types.Type{})
			if len(free) == 0 {
				continue
			}
			findings = append(findings, Finding{
				File: fileAt(file, p.Pos), Line: p.Pos.Line, Column: p.Pos.Column, Severity: SeverityWarning,
				Message: fmt.Sprintf("extension %s %s: property %q reads %s from the scope of whoever calls %s; set it where the value is: var client = %s with { %s: ... }",
					kind, name, p.Name, strings.Join(free, ", "), name, name, p.Name),
			})
		}
	}
	return findings
}

// extensionWithDecl returns the extension declaration p configures when p is
// `Name with { ... }` and no name in scope shadows Name.
func extensionWithDecl(prog *ast.Program, p *ast.Postfix, scope map[string]types.Type) (*ast.Declaration, bool) {
	if p == nil || p.Primary == nil || p.Primary.Ident == "" || len(p.Ops) != 0 || len(p.WithTail) == 0 {
		return nil, false
	}
	if _, shadowed := scope[p.Primary.Ident]; shadowed {
		return nil, false
	}
	name := resolveName(prog, p.Primary.Ident)
	for _, decl := range prog.Decls {
		if _, declName, _, ok := ast.AsExtension(decl); ok && declName == name {
			return decl, true
		}
	}
	return nil, false
}

// extensionWith checks the properties `Name with { ... }` sets by the same
// rules as the declaration's own (checkExtensions).
func (u *undefWalker) extensionWith(p *ast.Postfix, scope map[string]types.Type) {
	decl, ok := extensionWithDecl(u.prog, p, scope)
	if !ok {
		return
	}
	ext := decl.Extension
	spec, ok := extensionSpec(fileAt(u.file, ext.Pos), ext.Kind, ext.Provider)
	if !ok {
		return
	}
	for _, op := range p.WithTail {
		for _, f := range op.Object.Fields {
			if message := extensionPropertyProblem(spec, ext.Kind, ext.Name, f.Key(), f.Value); message != "" {
				u.report(f.Pos, "%s", message)
			}
		}
	}
}

// checkExtensionClients reports the direct ways an extension client leaves
// the scope it was created in, which the runtime refuses: stored in a
// pipeline's own state (checkpointed) or returned by a tool method. A client
// that gets there indirectly is left to the runtime.
func checkExtensionClients(file string, prog *ast.Program) []Finding {
	var findings []Finding
	report := func(pos lexer.Position, format string, args ...any) {
		findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf(format, args...) + ": an extension client (Name with { ... }) can't leave the scope it is created in"})
	}
	isClient := func(e *ast.Expr, locals map[string]bool) bool {
		p := ast.BarePostfix(e)
		if p == nil || p.Primary == nil || len(p.Ops) != 0 || p.Primary.Ident == "" {
			return false
		}
		if client, local := locals[p.Primary.Ident]; local {
			return client
		}
		_, ok := extensionWithDecl(prog, p, nil)
		return ok
	}

	// walk visits a step's or method's statements in order; locals maps each
	// name declared so far to whether it holds a client.
	var walk func(stmts []*ast.Statement, locals map[string]bool, shared map[string]types.Type, inTool bool)
	walk = func(stmts []*ast.Statement, locals map[string]bool, shared map[string]types.Type, inTool bool) {
		for _, s := range stmts {
			switch {
			case s.Var != nil:
				locals[s.Var.Name] = isClient(s.Var.Value, locals)
			case s.Const != nil:
				locals[s.Const.Name] = isClient(s.Const.Value, locals)
			case s.Assign != nil:
				name, self, path, ok := ast.AssignTarget(s.Assign.Target)
				if !ok {
					continue
				}
				client := isClient(s.Assign.Value, locals)
				_, local := locals[name]
				_, pipelineVar := shared[name]
				if client && (self || (!local && pipelineVar)) {
					report(s.Pos, "cannot assign to %q", name)
				} else if local && len(path) == 0 {
					locals[name] = client
				}
			case s.Return != nil:
				if inTool && isClient(s.Return.Value, locals) {
					report(s.Pos, "cannot return")
				}
			case s.If != nil:
				walk(s.If.Then, locals, shared, inTool)
				walk(s.If.Else, locals, shared, inTool)
			case s.While != nil:
				walk(s.While.Body, locals, shared, inTool)
			case s.ForIn != nil:
				locals[s.ForIn.VarName] = false
				walk(s.ForIn.Body, locals, shared, inTool)
			case s.Try != nil:
				walk(s.Try.Body, locals, shared, inTool)
				walk(s.Try.Catch, locals, shared, inTool)
				walk(s.Try.Finally, locals, shared, inTool)
			}
		}
	}

	for _, decl := range prog.Decls {
		switch {
		case decl.Pipeline != nil:
			shared := collectPipelineVarNames(prog, decl.Pipeline)
			for name, t := range collectPipelineMemNames(prog, decl.Pipeline) {
				shared[name] = t
			}
			for _, m := range decl.Pipeline.Body {
				switch {
				case m.Var != nil && isClient(m.Var.Value, nil):
					report(m.Pos, "cannot declare the pipeline var %q", m.Var.Name)
				case m.Const != nil && isClient(m.Const.Value, nil):
					report(m.Pos, "cannot declare the pipeline const %q", m.Const.Name)
				}
				for _, step := range pipelineMemberSteps(m) {
					walk(step.Body, map[string]bool{}, shared, false)
				}
			}
		case decl.Tool != nil:
			for _, m := range decl.Tool.Methods {
				locals := map[string]bool{}
				for _, p := range m.Params {
					locals[p.Name] = false
				}
				if isClient(m.Body, locals) {
					report(m.Pos, "%s.%s cannot return", decl.Tool.Name, m.Name)
				}
				walk(m.Block, locals, nil, true)
			}
		}
	}
	return findings
}

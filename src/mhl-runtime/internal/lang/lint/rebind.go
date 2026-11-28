package lint

import (
	"fmt"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// checkRebindings reports a pipeline-level name declared twice — two `var`s,
// a `var` and a `const`, a `mem` and an `input`, ... — in one declaration or
// across the fragments of a partial one (ast.Pipeline.Rebindings, over the
// merged body): one would silently replace the other at run time. Two
// `input`s of one name are checkStageInputs' to report.
func checkRebindings(file string, prog *ast.Program) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		p := decl.Pipeline
		if p == nil {
			continue
		}
		for _, r := range p.Rebindings() {
			if r.First.Kind == "input" && r.Again.Kind == "input" {
				continue
			}
			var msg string
			if r.First.Kind == r.Again.Kind {
				msg = fmt.Sprintf("%s %q: %s %q is declared twice (first at %s) — one would silently replace the other; declare it once",
					p.Kind, p.Name, r.Again.Kind, r.Again.Name, shortPos(file, r.First.Pos))
			} else {
				msg = fmt.Sprintf("%s %q: %s %q has the name of %s %q (%s) — one would silently replace the other; rename one",
					p.Kind, p.Name, r.Again.Kind, r.Again.Name, r.First.Kind, r.First.Name, shortPos(file, r.First.Pos))
			}
			at := r.Again.Pos
			findings = append(findings, Finding{File: fileAt(file, at), Line: at.Line, Column: at.Column, Message: msg})
		}
	}
	return findings
}

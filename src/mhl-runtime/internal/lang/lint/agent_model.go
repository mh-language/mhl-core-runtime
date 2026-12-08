package lint

import (
	"fmt"

	"github.com/alecthomas/participle/v2/lexer"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// checkAgentModel checks an agent whose `engine:` names a model extension
// (`engine: Claude`), mirroring interpreter/agent_model.go: the name must be
// a declared `extension model`, the agent may not carry a property only a
// subprocess reads, and each `tools:` entry must be a declared tool, or one
// of its methods that is not `internal`. `tools:` on any other agent is an
// error: a cli/* agent's CLI runs its own tools.
func checkAgentModel(file string, prog *ast.Program, name string, a *ast.Agent) []Finding {
	var findings []Finding
	at := func(pos lexer.Position, msg string) {
		findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("agent %q: %s", name, msg)})
	}
	toolsProp := agentProp(a, "tools")
	engine, isModel := ast.AgentModelEngine(a)
	refs, _, err := ast.AgentTools(a)
	if err != nil {
		findings = append(findings, Finding{File: fileAt(file, toolsProp.Pos), Line: toolsProp.Pos.Line,
			Column: toolsProp.Pos.Column, Message: err.Error()})
	}
	if !isModel {
		if toolsProp != nil {
			at(toolsProp.Pos, "tools needs a model engine (engine: Name, a declared extension model); a cli/* agent's CLI runs its own tools")
		}
		return findings
	}
	enginePos := agentProp(a, "engine").Pos
	ext, found := findExtension(prog, engine)
	switch {
	case !found:
		at(enginePos, fmt.Sprintf("engine %s is not a declared extension: declare extension model %s from \"...\" { ... }", engine, engine))
	case ext.Kind != ast.ModelExtensionKind:
		at(enginePos, fmt.Sprintf("engine %s is an extension %s, not an extension %s", engine, ext.Kind, ast.ModelExtensionKind))
	}
	if p, refused := ast.AgentModelRefusedProperty(a); refused {
		at(p.Pos, fmt.Sprintf("%s does not apply to a model engine (engine: %s); its model and settings are the extension's", p.Name, engine))
	}
	for _, ref := range refs {
		tool, found := findTool(prog, ref.Tool)
		if !found {
			at(ref.Pos, fmt.Sprintf("tools: %s is not a declared tool", ref.Tool))
			continue
		}
		if ref.Method == "" {
			continue
		}
		var method *ast.ToolMethod
		for _, m := range tool.Methods {
			if m.Name == ref.Method {
				method = m
			}
		}
		switch {
		case method == nil:
			at(ref.Pos, fmt.Sprintf("tools: tool %s has no method %s", ref.Tool, ref.Method))
		case method.Internal:
			at(ref.Pos, fmt.Sprintf("tools: %s.%s is internal to its tool", ref.Tool, ref.Method))
		}
	}
	return findings
}

// agentProp returns the agent's property of that name, or nil.
func agentProp(a *ast.Agent, name string) *ast.Property {
	for _, p := range a.Props {
		if p.Name == name {
			return p
		}
	}
	return nil
}

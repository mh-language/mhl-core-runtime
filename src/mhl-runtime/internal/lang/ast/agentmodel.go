package ast

import (
	"fmt"

	"github.com/alecthomas/participle/v2/lexer"
)

// ModelExtensionKind is the extension kind an agent's `engine:` names when it
// is an identifier: `extension model Claude from "mhl.model.anthropic" { ... }`
// then `agent A { engine: Claude }`. (internal/extension.ModelKind is the same
// string; this package cannot import that one.)
const ModelExtensionKind = "model"

// AgentModelEngine reports the model extension an agent's `engine:` names —
// a bare identifier (`engine: Claude`), as opposed to a string engine
// (`"cli/claude-code"`, `"ollama/qwen2.5-coder"`).
func AgentModelEngine(agent *Agent) (string, bool) {
	for _, p := range agent.Props {
		if p.Name == "engine" {
			return IdentValue(p.Value)
		}
	}
	return "", false
}

// AgentToolRef is one entry of an agent's `tools:`: a tool method
// (`Repo.read_file`), or a whole tool (`Repo`, Method "": every method that
// is not `internal`).
type AgentToolRef struct {
	Tool   string
	Method string
	Pos    lexer.Position
}

// AgentToolsShape is how an error names what `tools:` takes.
const AgentToolsShape = "an array of tool methods or tools, e.g. tools: [Repo.read_file, Search]"

// AgentTools reads an agent's `tools:` — the tools its model may call. It
// must be an array literal whose entries are `Tool.method` or `Tool`
// references, read statically: lint checks each one, and the tool schemas
// the model sees come from their declarations. ok is false when the agent
// declares no `tools:`.
func AgentTools(agent *Agent) (refs []AgentToolRef, ok bool, err error) {
	for _, p := range agent.Props {
		if p.Name != "tools" {
			continue
		}
		arr := BareArray(p.Value)
		if arr == nil {
			return nil, true, fmt.Errorf("agent %q: tools must be %s", agent.Name, AgentToolsShape)
		}
		for i, item := range arr.Items {
			if item.Spread {
				return nil, true, fmt.Errorf("agent %q: tools[%d]: a spread is not allowed; list each tool", agent.Name, i)
			}
			if recv, member, isRef := MemberRef(item); isRef {
				refs = append(refs, AgentToolRef{Tool: recv, Method: member, Pos: item.Pos})
				continue
			}
			if name, isIdent := IdentValue(item); isIdent {
				refs = append(refs, AgentToolRef{Tool: name, Pos: item.Pos})
				continue
			}
			return nil, true, fmt.Errorf("agent %q: tools[%d] must be a tool method (Tool.method) or a tool (Tool)", agent.Name, i)
		}
		return refs, true, nil
	}
	return nil, false, nil
}

// subprocessAgentProperties are the agent properties that shape a process or
// an ollama request; an agent whose engine is a model extension refuses them
// (its model, temperature and limits are the extension declaration's).
var subprocessAgentProperties = []string{
	"command", "args", "stdin", "cwd", "env", "env_remove", "env_clear", "sandbox",
	"log", "log_mode", "kill_grace", "endpoint", "temperature",
}

// AgentModelRefusedProperty returns the first property of agent that a model
// engine cannot use, if any.
func AgentModelRefusedProperty(agent *Agent) (*Property, bool) {
	for _, p := range agent.Props {
		for _, name := range subprocessAgentProperties {
			if p.Name == name {
				return p, true
			}
		}
	}
	return nil, false
}

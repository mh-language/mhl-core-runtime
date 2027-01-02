package lint

import (
	"fmt"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// checkAgentHookSpelling checks the hooks of one agent body (ast.AgentHooks).
// An `on <event> { ... }` handler must name an agent event and take the
// parameters that event has; an event is handled at most once. A hook written
// as a property — `before: () -> { ... }` — still works, with a warning to
// write it as an event handler instead.
func checkAgentHookSpelling(file, name string, a *ast.Agent) []Finding {
	var findings []Finding
	at := func(prop *ast.Property, sev Severity, msg string) {
		findings = append(findings, Finding{File: fileAt(file, prop.Pos), Line: prop.Pos.Line, Column: prop.Pos.Column, Severity: sev,
			Message: fmt.Sprintf("agent %q: %s", name, msg)})
	}
	seen := map[string]bool{}
	for _, prop := range a.Props {
		hook, isHook := ast.AgentHookNamed(prop.Name)
		if !isHook {
			if prop.On {
				at(prop, SeverityError, fmt.Sprintf("`on %s`: not an agent event — the events are %s", prop.Name, ast.AgentHookList()))
			}
			continue
		}
		if seen[prop.Name] {
			at(prop, SeverityError, fmt.Sprintf("%s is handled twice — only one handler would run; merge them into one `%s`", prop.Name, hook.Spelling()))
		}
		seen[prop.Name] = true
		lambda, ok := ast.LambdaValue(prop.Value)
		if ok {
			if n := len(lambda.Params); n < hook.MinParams || n > hook.MaxParams {
				at(prop, SeverityError, fmt.Sprintf("%s %s — write `%s`, got %d", prop.Name, agentHookArity(hook), hook.Spelling(), n))
			}
		}
		if !prop.On {
			at(prop, SeverityWarning, fmt.Sprintf("`%s: (...) -> { ... }` is deprecated — write the hook as an event handler: `%s`", prop.Name, hook.Spelling()))
		}
	}
	return findings
}

// agentHookArity says how many parameters hook takes, for a message.
func agentHookArity(hook ast.AgentHook) string {
	switch {
	case hook.MaxParams == 0:
		return "takes no parameters"
	case hook.MinParams == hook.MaxParams:
		return fmt.Sprintf("takes exactly %d parameters (%s)", hook.MaxParams, hook.Params)
	default:
		return fmt.Sprintf("takes at most %d parameter (%s)", hook.MaxParams, hook.Params)
	}
}

package ast

import "fmt"

// Guard phases: which text an agent's guard check reads.
const (
	// GuardInput checks the prompt, once per call, before the first attempt.
	GuardInput = "input"
	// GuardOutput checks each response, live or cached, before it is
	// accepted.
	GuardOutput = "output"
)

// AgentGuard is an agent's `guard: { input: [...], output: [...] }`: the
// checks its calls must pass, in order. Read by internal/lang/lint
// (checkAgentGuard) and internal/engine/interpreter (agent_guard.go).
type AgentGuard struct {
	Input  []GuardCheck
	Output []GuardCheck
}

// GuardCheck is one item of a guard list: a one-parameter lambda,
// `(text) -> ...`, or a reference to a tool method, `Policy.no_pii`, called
// with the text as its only argument.
type GuardCheck struct {
	Expr   *Expr
	Lambda *Lambda
	// Tool and Method name the referenced tool method when Lambda is nil.
	Tool, Method string
}

// Label names the check in diagnostics and events: the tool method it
// references, else its 1-based position in its list.
func (c GuardCheck) Label(index int) string {
	if c.Lambda == nil {
		return c.Tool + "." + c.Method
	}
	return fmt.Sprintf("#%d", index+1)
}

// AgentGuardConfig reads agent's `guard` property. ok is false, with a nil
// error, when the agent declares none.
func AgentGuardConfig(agent *Agent) (guard AgentGuard, ok bool, err error) {
	for _, prop := range agent.Props {
		if prop.Name != "guard" {
			continue
		}
		obj := BareObject(prop.Value)
		if obj == nil {
			return AgentGuard{}, false, fmt.Errorf("agent %q guard must be an object: guard: { input: [...], output: [...] }", agent.Name)
		}
		for _, f := range obj.Fields {
			key := ""
			switch {
			case f.KeyIdent != nil:
				key = *f.KeyIdent
			case f.KeyStr != nil:
				key = *f.KeyStr
			}
			checks, err := guardChecks(agent.Name, key, f.Value)
			if err != nil {
				return AgentGuard{}, false, err
			}
			switch key {
			case GuardInput:
				guard.Input = checks
			case GuardOutput:
				guard.Output = checks
			}
		}
		return guard, true, nil
	}
	return AgentGuard{}, false, nil
}

func guardChecks(agentName, key string, value *Expr) ([]GuardCheck, error) {
	if key != GuardInput && key != GuardOutput {
		return nil, fmt.Errorf("agent %q guard has no %q: its lists are input and output", agentName, key)
	}
	arr := BareArray(value)
	if arr == nil {
		return nil, fmt.Errorf("agent %q guard.%s must be a list of checks: [(text) -> ..., Tool.method]", agentName, key)
	}
	checks := make([]GuardCheck, 0, len(arr.Items))
	for i, item := range arr.Items {
		if l, ok := LambdaValue(item); ok {
			if len(l.Params) != 1 {
				return nil, fmt.Errorf("agent %q guard.%s[%d] takes the text as its one parameter: (text) -> ..., not %d", agentName, key, i, len(l.Params))
			}
			checks = append(checks, GuardCheck{Expr: item, Lambda: l})
			continue
		}
		if recv, member, ok := MemberRef(item); ok {
			checks = append(checks, GuardCheck{Expr: item, Tool: recv, Method: member})
			continue
		}
		return nil, fmt.Errorf("agent %q guard.%s[%d] must be a one-parameter lambda, (text) -> ..., or a tool method, Tool.method", agentName, key, i)
	}
	return checks, nil
}

// MemberRef reads e as a bare `Name.member` reference — an identifier with
// one member access and nothing else (no call, index or operator).
func MemberRef(e *Expr) (recv, member string, ok bool) {
	pf := BarePostfix(e)
	if pf == nil || pf.Primary == nil || pf.Primary.Ident == "" || len(pf.WithTail) != 0 || len(pf.Ops) != 1 {
		return "", "", false
	}
	op := pf.Ops[0]
	if op.Member == "" || op.Optional {
		return "", "", false
	}
	return pf.Primary.Ident, op.Member, true
}

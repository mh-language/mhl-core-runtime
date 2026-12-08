package interpreter

import (
	"fmt"

	"github.com/mh-language/mhl-core-runtime/internal/engine/value"
	"github.com/mh-language/mhl-core-runtime/internal/features/tools"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// resolveSandbox turns an evaluated `sandbox:` value — an agent's property
// or cmd.exec/cmd.exec_all's named argument — into the tools.Sandbox its
// process runs in, or nil for none (absent or null). The container runtime
// is looked up here, before anything starts: a machine without Docker or
// Podman fails the call as a configuration error, never retried and never
// run on the host instead. owner prefixes every error.
func resolveSandbox(owner string, v any) (*tools.Sandbox, error) {
	v, err := value.Materialize(v)
	if err != nil {
		return nil, fmt.Errorf("%s: sandbox: %w", owner, err)
	}
	if _, isObject := v.(map[string]any); !isObject && v != nil {
		return nil, fmt.Errorf("%s: sandbox must be %s, got %s", owner, ast.SandboxShape, typeName(v))
	}
	cfg, err := ast.ReadSandbox(v)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", owner, err)
	}
	if cfg == nil {
		return nil, nil
	}
	var credentials []string
	for _, p := range cfg.Credentials {
		rel, err := tools.SandboxCredential(p)
		if err != nil {
			return nil, fmt.Errorf("%s: sandbox: %w", owner, err)
		}
		credentials = append(credentials, rel)
	}
	runtime, err := tools.FindSandboxRuntime()
	if err != nil {
		return nil, fmt.Errorf("%s: sandbox: %w", owner, err)
	}
	return &tools.Sandbox{Runtime: runtime, Image: cfg.Image, Network: cfg.Network, ReadOnly: cfg.ReadOnly, Credentials: credentials}, nil
}

// sandbox reads cmd.exec/cmd.exec_all's optional named `sandbox:`.
func (a callArgs) sandbox(op string) (*tools.Sandbox, error) {
	return resolveSandbox(op, a.named["sandbox"])
}

// resolveAgentSandbox reads a cli/* agent's `sandbox:` property, once per
// leg like `cwd:` — any expression, evaluated with the call's scope.
func resolveAgentSandbox(ctx *evalCtx, agentName string, agent *ast.Agent, depth int) (*tools.Sandbox, error) {
	owner := fmt.Sprintf("agent %q", agentName)
	for _, p := range agent.Props {
		if p.Name != "sandbox" {
			continue
		}
		if ctx == nil {
			return nil, fmt.Errorf("%s: sandbox needs a run scope", owner)
		}
		v, err := evalExprAt(ctx, p.Value, depth)
		if err != nil {
			return nil, fmt.Errorf("%s: sandbox: %w", owner, err)
		}
		return resolveSandbox(owner, v)
	}
	return nil, nil
}

// agentSandboxKey is the part of a cli/* agent's cache key its sandbox
// contributes: nil without one, so keys computed before `sandbox:` existed
// are unchanged. The runtime is left out: docker and podman running the
// same image answer the same request.
func agentSandboxKey(s *tools.Sandbox) *agentSandboxCacheKey {
	if s == nil {
		return nil
	}
	return &agentSandboxCacheKey{Image: s.Image, Network: s.Network, ReadOnly: s.ReadOnly, Credentials: s.Credentials}
}

type agentSandboxCacheKey struct {
	Image       string   `json:"image"`
	Network     bool     `json:"network,omitempty"`
	ReadOnly    bool     `json:"read_only,omitempty"`
	Credentials []string `json:"credentials,omitempty"`
}

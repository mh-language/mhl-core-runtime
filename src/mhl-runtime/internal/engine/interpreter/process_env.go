package interpreter

import (
	"fmt"

	"github.com/mh-language/mhl-core-runtime/internal/engine/value"
	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
	"github.com/mh-language/mhl-core-runtime/internal/features/tools"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// processEnvNames are the options that shape a child process's environment,
// read the same way by cmd.exec/cmd.exec_all (named arguments) and by a
// cli/* agent (properties): `env:` an object of string values to set,
// `env_remove:` an array of names to drop, `env_clear:` a bool that starts
// from an empty environment. See tools.Env for the order they apply in.
var processEnvNames = [3]string{"env", "env_remove", "env_clear"}

// processEnv builds a tools.Env from the evaluated values of `env:`,
// `env_remove:` and `env_clear:` (nil where absent or null) and validates
// it. owner prefixes every error ("cmd.exec", `agent "X"`). An error names
// the offending variable, never a value: a value set here is often a
// credential.
func processEnv(owner string, set, remove, clear any) (tools.Env, error) {
	var env tools.Env
	set, err := value.Materialize(set)
	if err != nil {
		return tools.Env{}, fmt.Errorf("%s: env: %w", owner, err)
	}
	remove, err = value.Materialize(remove)
	if err != nil {
		return tools.Env{}, fmt.Errorf("%s: env_remove: %w", owner, err)
	}
	switch v := set.(type) {
	case nil:
	case map[string]any:
		env.Set = make(map[string]string, len(v))
		for name, fv := range v {
			s, ok := fv.(string)
			if !ok {
				return tools.Env{}, fmt.Errorf("%s: env: the value of %q must be a string, got %s", owner, name, typeName(fv))
			}
			env.Set[name] = s
		}
	default:
		return tools.Env{}, fmt.Errorf("%s: env must be an object of strings, got %s", owner, typeName(set))
	}
	switch v := remove.(type) {
	case nil:
	case []any:
		for i, item := range v {
			s, ok := item.(string)
			if !ok {
				return tools.Env{}, fmt.Errorf("%s: env_remove[%d] must be a string, got %s", owner, i, typeName(item))
			}
			env.Remove = append(env.Remove, s)
		}
	default:
		return tools.Env{}, fmt.Errorf("%s: env_remove must be an array of variable names, got %s", owner, typeName(remove))
	}
	switch v := clear.(type) {
	case nil:
	case bool:
		env.Clear = v
	default:
		return tools.Env{}, fmt.Errorf("%s: env_clear must be a bool, got %s", owner, typeName(clear))
	}
	if err := env.Validate(); err != nil {
		return tools.Env{}, fmt.Errorf("%s: %w", owner, err)
	}
	return env, nil
}

// processEnv reads cmd.exec/cmd.exec_all's `env:`, `env_remove:` and
// `env_clear:` named arguments.
func (a callArgs) processEnv(op string) (tools.Env, error) {
	return processEnv(op, a.named["env"], a.named["env_remove"], a.named["env_clear"])
}

// resolveAgentEnv reads a cli/* agent's `env:`, `env_remove:` and
// `env_clear:` properties, once per leg like `cwd:`. Each may be any
// expression; an `env("NAME")` inside one is a credential reference, as in
// `command:`/`args:` — resolved fail-closed and masked whatever its length.
func resolveAgentEnv(ctx *evalCtx, agentName string, agent *ast.Agent, depth int) (tools.Env, error) {
	var vals [3]any
	owner := fmt.Sprintf("agent %q", agentName)
	for _, p := range agent.Props {
		for i, name := range processEnvNames {
			if p.Name != name {
				continue
			}
			if ctx == nil {
				return tools.Env{}, fmt.Errorf("%s: %s needs a run scope", owner, name)
			}
			for _, ref := range ast.CredentialRefs(p.Value) {
				if _, err := auth.Resolve(ref); err != nil {
					return tools.Env{}, fmt.Errorf("%s: %s: %w", owner, name, err)
				}
			}
			v, err := evalExprAt(ctx, p.Value, depth)
			if err != nil {
				return tools.Env{}, fmt.Errorf("%s: %s: %w", owner, name, err)
			}
			vals[i] = v
		}
	}
	return processEnv(owner, vals[0], vals[1], vals[2])
}

// agentHasEnvProps reports whether agent declares any of processEnvNames —
// they shape a subprocess, so an ollama/* agent refuses them.
func agentHasEnvProps(agent *ast.Agent) (string, bool) {
	for _, p := range agent.Props {
		for _, name := range processEnvNames {
			if p.Name == name {
				return name, true
			}
		}
	}
	return "", false
}

// agentEnvKey is the part of a cli/* agent's cache key its environment
// contributes: nil for an inherited one (so keys computed before `env:`
// existed are unchanged), else the spec itself. The key is a SHA-256 of the
// whole request (traffic.RequestKey), so no value is stored.
func agentEnvKey(env tools.Env) *agentEnvCacheKey {
	if env.IsZero() {
		return nil
	}
	k := &agentEnvCacheKey{Clear: env.Clear, Remove: append([]string(nil), env.Remove...)}
	for _, name := range env.SetNames() {
		k.Set = append(k.Set, [2]string{name, env.Set[name]})
	}
	return k
}

type agentEnvCacheKey struct {
	Clear  bool        `json:"clear,omitempty"`
	Remove []string    `json:"remove,omitempty"`
	Set    [][2]string `json:"set,omitempty"`
}

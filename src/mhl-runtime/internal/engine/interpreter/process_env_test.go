package interpreter

import (
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/features/tools"
	"github.com/mh-language/mhl-core-runtime/internal/features/traffic"
)

func TestProcessEnv(t *testing.T) {
	env, err := processEnv("cmd.exec",
		map[string]any{"A": "1", "B": "two"}, []any{"GITHUB_TOKEN"}, true)
	if err != nil {
		t.Fatalf("processEnv: %v", err)
	}
	if !env.Clear || len(env.Remove) != 1 || env.Set["A"] != "1" || env.Set["B"] != "two" {
		t.Fatalf("processEnv = %+v", env)
	}
	if env, err := processEnv("cmd.exec", nil, nil, nil); err != nil || !env.IsZero() {
		t.Fatalf("absent options: env %+v, err %v; want the zero Env", env, err)
	}

	bad := []struct {
		set, remove, clear any
		want               string
	}{
		{map[string]any{"PORT": 8080.0}, nil, nil, `the value of "PORT" must be a string, got number`},
		{[]any{"A=1"}, nil, nil, "env must be an object of strings"},
		{nil, "GITHUB_TOKEN", nil, "env_remove must be an array"},
		{nil, []any{"A", 1.0}, nil, "env_remove[1] must be a string"},
		{nil, nil, "yes", "env_clear must be a bool"},
		{map[string]any{"A": "s3cr3t-value"}, []any{"A"}, nil, `"A" is both set in env and listed in env_remove`},
	}
	for _, b := range bad {
		_, err := processEnv("cmd.exec", b.set, b.remove, b.clear)
		if err == nil || !strings.Contains(err.Error(), b.want) || !strings.HasPrefix(err.Error(), "cmd.exec: ") {
			t.Errorf("processEnv(%v, %v, %v): err = %v, want %q", b.set, b.remove, b.clear, err, b.want)
		}
		if err != nil && strings.Contains(err.Error(), "s3cr3t-value") {
			t.Errorf("error leaks a value: %v", err)
		}
	}
}

// An agent without env options computes the same cache key as before the
// options existed; with them, the key changes with the values.
func TestAgentEnvCacheKey(t *testing.T) {
	base := agentCacheParams{Command: "codex", Args: []string{"exec"}}
	withNil := base
	withNil.Env = agentEnvKey(processEnvMust(t, nil, nil, nil))
	if traffic.RequestKey("cli/x", "p", base) != traffic.RequestKey("cli/x", "p", withNil) {
		t.Fatal("an inherited environment changed the cache key")
	}
	a, b := base, base
	a.Env = agentEnvKey(processEnvMust(t, map[string]any{"MODE": "a"}, nil, nil))
	b.Env = agentEnvKey(processEnvMust(t, map[string]any{"MODE": "b"}, nil, nil))
	if traffic.RequestKey("cli/x", "p", a) == traffic.RequestKey("cli/x", "p", b) {
		t.Fatal("different env values share a cache key")
	}
}

func processEnvMust(t *testing.T, set, remove, clear any) tools.Env {
	t.Helper()
	e, err := processEnv("agent", set, remove, clear)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

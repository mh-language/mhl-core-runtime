package interpreter

import (
	"context"
	"strings"

	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
	"github.com/mh-language/mhl-core-runtime/internal/features/tools"
)

// tracedNamespaces are the native-op namespaces whose calls get a span: the
// ones that block on another process or the network.
var tracedNamespaces = map[string]bool{"cmd": true, "git": true, "http": true}

// enterSpan makes goctx — a context carrying a span the caller just started —
// govern everything evaluated under ctx until the returned func restores the
// previous one, so nested agent calls and ops become that span's children.
// ctx is single-goroutine (spawns and closures get derived contexts), so the
// swap needs no lock; contexts derived meanwhile keep the span, as they
// should. A nil ctx (agent_test.go's direct attempt calls) has nothing to
// carry it.
func enterSpan(ctx *evalCtx, goctx context.Context) (restore func()) {
	if ctx == nil {
		return func() {}
	}
	prev := ctx.goctx
	ctx.goctx = goctx
	return func() { ctx.goctx = prev }
}

// withTraceEnv returns env with the TRACEPARENT/TRACESTATE a child process
// needs to join the trace in goctx, so a traced CLI agent or command reports
// its spans under the step that started it. A variable the call sets or
// removes itself keeps the call's choice, and a call that clears the
// environment gets only what it sets. env is not modified: its Set map may be
// shared with the cache key and other attempts.
func withTraceEnv(env tools.Env, goctx context.Context) tools.Env {
	if env.Clear {
		return env
	}
	vars := telemetry.InjectEnv(goctx)
	if len(vars) == 0 {
		return env
	}
	set := make(map[string]string, len(env.Set)+len(vars))
	for k, v := range env.Set {
		set[k] = v
	}
	for name, value := range vars {
		if envNamed(name, env.Remove) || envNamed(name, keysOf(env.Set)) {
			continue
		}
		set[name] = value
	}
	env.Set = set
	return env
}

// envNamed reports whether names holds name, case ignored: a variable name is
// case-insensitive on Windows, and being conservative elsewhere only means a
// call's own `traceparent` also keeps TRACEPARENT out.
func envNamed(name string, names []string) bool {
	for _, n := range names {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}

func keysOf(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

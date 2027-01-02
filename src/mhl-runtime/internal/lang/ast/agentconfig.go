package ast

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// This file holds the AST-literal-reading (not runtime-value-checking) parts
// of an agent declaration's config properties, shared by internal/lang/lint
// (static checking) and internal/engine/interpreter (runtime, which wraps
// each of these into its own stateful type — traffic.Retrier/Cache/Limiter —
// see agent.go's agentRetry/agentCache/agentLimiter/agentFallback). These
// functions only ever read literals already present in the parse tree; they
// have no side effects and never execute anything.

// AgentCommand statically shape-checks an agent's `command`/`args`
// properties for internal/lang/lint. `command`/`args` may be any expression
// — `command: env("MODEL_CMD")`, `args: ["-p", env("MODEL_FLAG")]` — not
// just a string literal, so a value that fails to unwrap as one is not by
// itself an error; only a genuinely missing `command`, or an `args` that is
// a literal of some other shape (a string, a number, an object), is. `args`
// may also be a whole expression that yields the array at run time —
// `args: Flags.for(model)` — which is likewise left to the interpreter. The literal command/args are still returned
// when they happen to be literals (lint's only use of them: checking
// err == nil), but resolving a non-literal value is
// interpreter.resolveAgentCommand's job (agent.go) — it evaluates the full
// expression against a real evalCtx, which this purely-syntactic reader has
// no access to.
func AgentCommand(agent *Agent) (command string, args []string, err error) {
	var hasCommand bool
	for _, prop := range agent.Props {
		switch prop.Name {
		case "command":
			hasCommand = true
			command, _ = StringValue(prop.Value)
		case "args":
			if a, ok := StringArrayValue(prop.Value); ok {
				args = a
			} else if v, literal := LiteralValue(prop.Value); literal && !isAnyArray(v) {
				return "", nil, fmt.Errorf("agent %q args must be an array of strings", agent.Name)
			}
		}
	}
	if !hasCommand {
		return "", nil, fmt.Errorf("agent %q has no command", agent.Name)
	}
	return command, args, nil
}

func isAnyArray(v any) bool {
	_, ok := v.([]any)
	return ok
}

// AgentEngine reads the agent's engine property. ok is false when the
// property is absent or not a string.
func AgentEngine(agent *Agent) (string, bool) {
	for _, prop := range agent.Props {
		if prop.Name == "engine" {
			return StringValue(prop.Value)
		}
	}
	return "", false
}

// AgentDescription reads an agent's optional description — the `///` lines
// above its declaration (Agent.Doc), or the deprecated `description`
// property, which wins while a declaration still carries both — a
// human-authored summary of what the agent is for. It carries no runtime
// behavior of its own; a `router`'s LLM decision cascade (routerDecide,
// internal/engine/interpreter/router.go) is the one reader, folding it into
// the decision prompt alongside each agent's bare name so the decider has
// more than a name to go on. ok is false when it has neither, or the
// property is not a string.
func AgentDescription(agent *Agent) (string, bool) {
	for _, prop := range agent.Props {
		if prop.Name == "description" {
			return StringValue(prop.Value)
		}
	}
	return agent.Doc, agent.Doc != ""
}

// AgentOllamaConfig reads the endpoint/temperature configuration for an
// ollama/* engine agent. model is derived from engine (the part after
// "ollama/"). temperature is nil when the agent declares no temperature
// property.
func AgentOllamaConfig(agent *Agent, engine string) (endpoint, model string, temperature *float64, err error) {
	model = strings.TrimPrefix(engine, "ollama/")
	for _, prop := range agent.Props {
		switch prop.Name {
		case "endpoint":
			endpoint, _ = StringValue(prop.Value)
		case "temperature":
			t, ok := NumberValue(prop.Value)
			if !ok {
				return "", "", nil, fmt.Errorf("agent %q temperature must be a number", agent.Name)
			}
			temperature = &t
		}
	}
	if endpoint == "" {
		return "", "", nil, fmt.Errorf("agent %q has no endpoint", agent.Name)
	}
	return endpoint, model, temperature, nil
}

// objectField looks up a field by name (string or bare-identifier key) in an
// already-unwrapped object literal, e.g. the `{ max_attempts: 3, ... }` value
// of a `retry:` property.
func objectField(obj *Object, name string) (*Expr, bool) {
	if obj == nil {
		return nil, false
	}
	for _, f := range obj.Fields {
		if (f.KeyIdent != nil && *f.KeyIdent == name) || (f.KeyStr != nil && *f.KeyStr == name) {
			return f.Value, true
		}
	}
	return nil, false
}

// stringOrNumberArray reads an array literal whose elements may mix string
// and bare-number literals (e.g. `retry_on: [500, 503, "rate_limit"]`),
// stringifying numbers so both forms can be matched uniformly.
func stringOrNumberArray(e *Expr) ([]string, bool) {
	arr := BareArray(e)
	if arr == nil {
		return nil, false
	}
	values := make([]string, 0, len(arr.Items))
	for _, item := range arr.Items {
		if s, ok := StringValue(item); ok {
			values = append(values, s)
			continue
		}
		if n, ok := NumberValue(item); ok {
			values = append(values, strconv.FormatFloat(n, 'f', -1, 64))
			continue
		}
		return nil, false
	}
	return values, true
}

// Computed reports whether e is an expression rather than a literal value —
// `env("RETRIES", "3")`, `Config.ttl()`. Besides a literal, an agent's limit
// fields (retry.max_attempts/delay, cache.ttl,
// rate_limit.requests_per_minute/concurrency) and a wait's `timeout` may be
// one: only the interpreter can evaluate it, so a reader here hands it back
// instead of a value. A literal of the wrong kind (`max_attempts: "three"`)
// is still a static error.
func Computed(e *Expr) bool {
	_, literal := LiteralValue(e)
	return !literal
}

// countField reads a count-valued limit field: a number literal into n
// (int(n), as always — a literal keeps its old meaning), an expression into
// expr for the interpreter. ok is false for a literal of any other kind.
func countField(v *Expr) (n int, expr *Expr, ok bool) {
	if f, isNum := NumberValue(v); isNum {
		return int(f), nil, true
	}
	if Computed(v) {
		return 0, v, true
	}
	return 0, nil, false
}

// durationField is countField for a duration-valued limit field.
func durationField(v *Expr) (d time.Duration, expr *Expr, ok bool) {
	if lit, isDur := DurationValue(v); isDur {
		return lit, nil, true
	}
	if Computed(v) {
		return 0, v, true
	}
	return 0, nil, false
}

// implementedBackoff is the only `retry.backoff` value traffic.Retrier
// actually implements today.
const implementedBackoff = "exponential"

// AgentRetry is an agent's `retry:` policy as declared. A limit field
// written as an expression is left in its *Expr field (MaxAttemptsExpr,
// DelayExpr) for the interpreter to evaluate on each call, and the plain
// field then holds the default.
type AgentRetry struct {
	MaxAttempts     int
	MaxAttemptsExpr *Expr
	Delay           time.Duration
	DelayExpr       *Expr
	RetryOn         []string
}

// AgentRetryConfig reads an agent's `retry: { max_attempts, delay, retry_on
// }` property. Absent `retry` yields the same defaults a Retrier that runs
// the call exactly once would use (MaxAttempts=1, Delay=1s), so callers can
// apply the result unconditionally.
//
// `max_attempts` and `delay` are a literal or an expression (AgentRetry);
// `retry_on` and `backoff` are literals only — they choose behaviour, they
// are not limits.
//
// `backoff` is validated, not silently accepted: traffic.Retrier only
// implements exponential backoff today, so declaring any other value (e.g.
// `backoff: "linear"`) is rejected here rather than quietly running
// exponential anyway — a caller has no other way to discover the mismatch.
func AgentRetryConfig(agent *Agent) (AgentRetry, error) {
	cfg := AgentRetry{MaxAttempts: 1, Delay: time.Second}
	for _, prop := range agent.Props {
		if prop.Name != "retry" {
			continue
		}
		obj := BareObject(prop.Value)
		if obj == nil {
			return AgentRetry{}, fmt.Errorf("agent %q retry must be an object", agent.Name)
		}
		if v, ok := objectField(obj, "max_attempts"); ok {
			n, expr, valid := countField(v)
			if !valid {
				return AgentRetry{}, fmt.Errorf("agent %q retry.max_attempts must be a number", agent.Name)
			}
			if expr != nil {
				cfg.MaxAttemptsExpr = expr
			} else {
				cfg.MaxAttempts = n
			}
		}
		if v, ok := objectField(obj, "delay"); ok {
			d, expr, valid := durationField(v)
			if !valid {
				return AgentRetry{}, fmt.Errorf("agent %q retry.delay must be a duration", agent.Name)
			}
			if expr != nil {
				cfg.DelayExpr = expr
			} else {
				cfg.Delay = d
			}
		}
		if v, ok := objectField(obj, "retry_on"); ok {
			codes, arrOk := stringOrNumberArray(v)
			if !arrOk {
				return AgentRetry{}, fmt.Errorf("agent %q retry.retry_on must be an array of strings/numbers", agent.Name)
			}
			cfg.RetryOn = codes
		}
		if v, ok := objectField(obj, "backoff"); ok {
			backoff, strOk := StringValue(v)
			if !strOk {
				return AgentRetry{}, fmt.Errorf("agent %q retry.backoff must be a string", agent.Name)
			}
			if backoff != implementedBackoff {
				return AgentRetry{}, fmt.Errorf("agent %q retry.backoff %q is not implemented — only %q is supported today", agent.Name, backoff, implementedBackoff)
			}
		}
		break
	}
	return cfg, nil
}

// implementedCacheStrategy is the only `cache.strategy` value traffic.Cache
// actually implements today.
const implementedCacheStrategy = "exact"

// AgentCache is an agent's `cache:` property as declared. A `ttl` written
// as an expression is left in TTLExpr for the interpreter to evaluate on
// each call; TTL then holds the default.
type AgentCache struct {
	TTL         time.Duration
	TTLExpr     *Expr
	DiskStorage bool
}

// AgentCacheConfig reads an agent's `cache: { ttl, storage, strategy }`
// property. hasCache is false when the agent declares no `cache` property
// at all. `ttl` is a literal or an expression (AgentCache); `storage` and
// `strategy` are literals only.
//
// `strategy` is validated, not silently accepted: traffic.Cache only
// implements exact-match caching (SHA-256 of engine+prompt+parameters)
// today, so declaring any other value (e.g. `strategy: "semantic"`) is
// rejected here rather than quietly falling back to exact-match anyway.
func AgentCacheConfig(agent *Agent) (cfg AgentCache, hasCache bool, err error) {
	for _, prop := range agent.Props {
		if prop.Name != "cache" {
			continue
		}
		obj := BareObject(prop.Value)
		if obj == nil {
			return AgentCache{}, false, fmt.Errorf("agent %q cache must be an object", agent.Name)
		}
		cfg.TTL = 24 * time.Hour
		if v, ok := objectField(obj, "ttl"); ok {
			d, expr, valid := durationField(v)
			if !valid {
				return AgentCache{}, false, fmt.Errorf("agent %q cache.ttl must be a duration", agent.Name)
			}
			if expr != nil {
				cfg.TTLExpr = expr
			} else {
				cfg.TTL = d
			}
		}
		if v, ok := objectField(obj, "storage"); ok {
			storage, strOk := StringValue(v)
			if !strOk {
				return AgentCache{}, false, fmt.Errorf("agent %q cache.storage must be a string", agent.Name)
			}
			cfg.DiskStorage = storage == "disk"
		}
		if v, ok := objectField(obj, "strategy"); ok {
			strategy, strOk := StringValue(v)
			if !strOk {
				return AgentCache{}, false, fmt.Errorf("agent %q cache.strategy must be a string", agent.Name)
			}
			if strategy != implementedCacheStrategy {
				return AgentCache{}, false, fmt.Errorf("agent %q cache.strategy %q is not implemented — only %q is supported today", agent.Name, strategy, implementedCacheStrategy)
			}
		}
		return cfg, true, nil
	}
	return AgentCache{}, false, nil
}

// implementedOnExceeded is the only `rate_limit.on_exceeded` value
// traffic.Limiter actually implements today.
const implementedOnExceeded = "queue"

// AgentLimit is an agent's `rate_limit:` property as declared. A limit
// written as an expression is left in its *Expr field
// (RequestsPerMinuteExpr, ConcurrencyExpr) for the interpreter, which
// evaluates it once, when it builds the agent's shared limiter.
type AgentLimit struct {
	RequestsPerMinute     int
	RequestsPerMinuteExpr *Expr
	Concurrency           int
	ConcurrencyExpr       *Expr
	OnExceeded            string
}

// AgentLimiterConfig reads an agent's `rate_limit: { requests_per_minute,
// concurrency, on_exceeded }` property. hasLimit is false when the agent
// declares no `rate_limit` at all. `requests_per_minute` and `concurrency`
// are a literal or an expression (AgentLimit); `on_exceeded` is a literal
// only.
//
// `on_exceeded` is validated, not silently accepted: traffic.Limiter.Acquire
// only implements one behavior (block and wait, i.e. "queue") regardless of
// this value, so declaring anything else (e.g. `on_exceeded: "reject"`) is
// rejected here rather than quietly queuing anyway.
func AgentLimiterConfig(agent *Agent) (cfg AgentLimit, hasLimit bool, err error) {
	for _, prop := range agent.Props {
		if prop.Name != "rate_limit" {
			continue
		}
		obj := BareObject(prop.Value)
		if obj == nil {
			return AgentLimit{}, false, fmt.Errorf("agent %q rate_limit must be an object", agent.Name)
		}
		if v, ok := objectField(obj, "requests_per_minute"); ok {
			n, expr, valid := countField(v)
			if !valid {
				return AgentLimit{}, false, fmt.Errorf("agent %q rate_limit.requests_per_minute must be a number", agent.Name)
			}
			cfg.RequestsPerMinute, cfg.RequestsPerMinuteExpr = n, expr
		}
		if v, ok := objectField(obj, "concurrency"); ok {
			n, expr, valid := countField(v)
			if !valid {
				return AgentLimit{}, false, fmt.Errorf("agent %q rate_limit.concurrency must be a number", agent.Name)
			}
			cfg.Concurrency, cfg.ConcurrencyExpr = n, expr
		}
		if v, ok := objectField(obj, "on_exceeded"); ok {
			s, strOk := StringValue(v)
			if !strOk {
				return AgentLimit{}, false, fmt.Errorf("agent %q rate_limit.on_exceeded must be a string", agent.Name)
			}
			if s != implementedOnExceeded {
				return AgentLimit{}, false, fmt.Errorf("agent %q rate_limit.on_exceeded %q is not implemented — only %q is supported today", agent.Name, s, implementedOnExceeded)
			}
			cfg.OnExceeded = s
		}
		return cfg, true, nil
	}
	return AgentLimit{}, false, nil
}

// FallbackRef is one entry of `fallback: [...]`: either an inline agent{...}
// literal or a bare name referring to another declared agent. Resolving Name
// against the program (including import-alias handling) stays in each
// caller's own package — that resolution logic is itself already separately
// duplicated between internal/lang/lint and internal/engine/interpreter, a
// pre-existing duplication this type doesn't attempt to fix.
type FallbackRef struct {
	Inline *Agent
	Name   string
}

// AgentFallbackRefs reads an agent's `fallback: [...]` property. Each item is
// either an inline `agent { ... }` literal or a bare identifier naming
// another agent.
func AgentFallbackRefs(agent *Agent) ([]FallbackRef, error) {
	for _, prop := range agent.Props {
		if prop.Name != "fallback" {
			continue
		}
		arr := BareArray(prop.Value)
		if arr == nil {
			return nil, fmt.Errorf("agent %q fallback must be an array", agent.Name)
		}
		refs := make([]FallbackRef, 0, len(arr.Items))
		for _, item := range arr.Items {
			if fb, ok := AgentValue(item); ok {
				refs = append(refs, FallbackRef{Inline: fb})
				continue
			}
			if name, ok := IdentValue(item); ok {
				refs = append(refs, FallbackRef{Name: name})
				continue
			}
			return nil, fmt.Errorf("agent %q fallback entries must be an inline agent {...} block or a declared agent name", agent.Name)
		}
		return refs, nil
	}
	return nil, nil
}

// AgentSkillRefs reads an agent's `skills: [...]` property — the allow-list
// of declared `skill` names this agent may receive via `run(skills:
// [...])`. Unlike fallback (AgentFallbackRefs), every entry must be a bare
// identifier naming a declared skill — there is no inline-literal form.
func AgentSkillRefs(agent *Agent) ([]string, error) {
	for _, prop := range agent.Props {
		if prop.Name != "skills" {
			continue
		}
		arr := BareArray(prop.Value)
		if arr == nil {
			return nil, fmt.Errorf("agent %q skills must be an array", agent.Name)
		}
		names := make([]string, 0, len(arr.Items))
		for _, item := range arr.Items {
			name, ok := IdentValue(item)
			if !ok {
				return nil, fmt.Errorf("agent %q skills entries must be a declared skill name, not a string or expression", agent.Name)
			}
			names = append(names, name)
		}
		return names, nil
	}
	return nil, nil
}

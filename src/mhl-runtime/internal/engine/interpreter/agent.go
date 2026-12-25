package interpreter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/features/adapters"
	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
	"github.com/mh-language/mhl-core-runtime/internal/features/tools"
	"github.com/mh-language/mhl-core-runtime/internal/features/traffic"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

func findAgent(prog *ast.Program, name string) (*ast.Agent, bool) {
	name = resolveName(prog, name)
	for _, decl := range prog.Decls {
		if decl.Agent != nil && decl.Agent.Name == name {
			return decl.Agent, true
		}
	}
	return nil, false
}

func findSkill(prog *ast.Program, name string) (*ast.Skill, bool) {
	name = resolveName(prog, name)
	for _, decl := range prog.Decls {
		if decl.Skill != nil && decl.Skill.Name == name {
			return decl.Skill, true
		}
	}
	return nil, false
}

func findSchema(prog *ast.Program, name string) (*ast.Schema, bool) {
	name = resolveName(prog, name)
	for _, decl := range prog.Decls {
		if decl.Schema != nil && decl.Schema.Name == name {
			return decl.Schema, true
		}
	}
	return nil, false
}

// skillValue builds the object system_prompt's `skills` parameter binds
// each selected skill to: `name` is the MHL declaration identifier (the
// same string nameof(CodeReview) resolves to, letting a hook write `s.name
// == nameof(CodeReview)`), `frontmatter` is a copy of the parsed
// frontmatter block, and `content` is the Markdown body with the
// frontmatter stripped out.
func skillValue(s *ast.Skill) map[string]any {
	fm := make(map[string]any, len(s.Frontmatter))
	for k, v := range s.Frontmatter {
		fm[k] = v
	}
	return map[string]any{"name": s.Name, "frontmatter": fm, "content": s.Content}
}

// resolveCallSkillsArg reads call's `skills: [...]` argument, if present —
// a bare array of identifiers naming declared `skill`s, read directly off
// the AST like nameof's argument, never a dynamic expression. ok is false
// (with a nil error) when the call supplies no `skills:` argument at all,
// letting a call that never mentions skills behave exactly as it did before
// this argument existed.
func resolveCallSkillsArg(call *ast.Call) (names []string, ok bool, err error) {
	for _, arg := range call.Args {
		if arg.Name != "skills" {
			continue
		}
		arr := ast.BareArray(arg.Value)
		if arr == nil {
			return nil, false, fmt.Errorf("skills must be an array of declared skill names")
		}
		names = make([]string, 0, len(arr.Items))
		for _, item := range arr.Items {
			name, identOk := ast.IdentValue(item)
			if !identOk {
				return nil, false, fmt.Errorf("skills entries must be a declared skill name, not a string or expression")
			}
			names = append(names, name)
		}
		return names, true, nil
	}
	return nil, false, nil
}

// resolveSkillObjects validates selected (the names a `.run(skills: [...])`
// call chose, in call order) against agent's `skills:` allow-list and
// resolves each to its skillValue object. A selection that names a skill
// the agent didn't permit, repeats a name, or names something not declared
// at all fails before any model call is attempted — mirroring the existing
// "agent %q fallback: agent %q is not declared" shape for an analogous
// static-reference mistake.
func resolveSkillObjects(prog *ast.Program, agent *ast.Agent, agentName string, selected []string) ([]any, error) {
	allowed, err := ast.AgentSkillRefs(agent)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", agentName, err)
	}
	if len(allowed) == 0 {
		return nil, fmt.Errorf("%s.run: skills selected but agent %q declares no skills property", agentName, agentName)
	}
	allowedSet := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		allowedSet[a] = true
	}
	seen := make(map[string]bool, len(selected))
	objs := make([]any, 0, len(selected))
	for _, name := range selected {
		if !allowedSet[name] {
			return nil, fmt.Errorf("%s.run: skill %q not permitted (declared skills: %s)", agentName, name, strings.Join(allowed, ", "))
		}
		if seen[name] {
			return nil, fmt.Errorf("%s.run: skill %q selected more than once", agentName, name)
		}
		seen[name] = true
		skill, found := findSkill(prog, name)
		if !found {
			return nil, fmt.Errorf("%s.run: skill %q is not declared", agentName, name)
		}
		objs = append(objs, skillValue(skill))
	}
	return objs, nil
}

// runAgent executes agent's `.run(...)` call and returns its response. It is
// the single place this happens — reached both for a bare top-level
// `Agent.run(...)` statement and for `Agent.run(...)` used as a
// sub-expression (e.g. `var x = Agent.run(...)`) — so tracing
// ("agent %s response:\n%s\n" on ctx.out) and error behavior are identical
// either way. Tracing itself is opt-in per agent (see agentTrace): each leg
// that actually ran — the primary agent, or whichever fallback ended up
// succeeding — gates its own "response:" line on its own `trace` property,
// the same way it already has its own independent cache/retry/rate_limit.
//
// A declared `before` hook runs first (runAgentBeforeHook, agent_hooks.go):
// its returned object's fields become extra bindings visible to the
// `prompt:`/`schema:` arguments' own "${...}" interpolation (promptCtx,
// below) — this is what lets `prompt: "Review: ${mcp_result}"` resolve
// against data before/after actually fetched, not a template variable that
// happens to already exist in the calling step. A declared `after` hook
// runs once, against whichever leg (primary or fallback) produced the
// final response, immediately before this returns — not once per attempt.
func runAgent(ctx *evalCtx, agentName string, agent *ast.Agent, call *ast.Call, depth int) (string, error) {
	return runAgentArgs(ctx, agentName, agent, runCallArgs(ctx, agentName, agent, call, depth), depth)
}

// agentCallArgs is what one call supplies to an agent, each read when
// runAgentArgs reaches it — in the order a `.run(...)` call's arguments have
// always been evaluated. A nil func is an argument the call does not carry.
// `.run(...)` fills it from the call (runCallArgs); a router's decider is called
// with a prompt and a schema it built itself (routerDecide).
type agentCallArgs struct {
	// inputs checks the call's argument names and evaluates the ones that
	// fill an input, in the caller's scope.
	inputs func() (map[string]any, error)
	// prompt and schema are resolved in the caller's scope plus the fields
	// the agent's `before` hook returned.
	prompt func(promptCtx *evalCtx) (string, bool, error)
	schema func(promptCtx *evalCtx) (string, error)
	// skills is the names `skills:` selects, and whether it was given.
	skills  func() ([]string, bool, error)
	timeout func() (time.Duration, error)
}

// runCallArgs reads agentCallArgs from a `.run(...)` call.
func runCallArgs(ctx *evalCtx, agentName string, agent *ast.Agent, call *ast.Call, depth int) agentCallArgs {
	return agentCallArgs{
		inputs: func() (map[string]any, error) {
			if err := checkRunArgs(agentName, agent, call); err != nil {
				return nil, err
			}
			return callInputArgs(ctx, agentName, call, depth)
		},
		prompt: func(promptCtx *evalCtx) (string, bool, error) {
			return resolvePromptArgument(promptCtx, call, depth)
		},
		schema: func(promptCtx *evalCtx) (string, error) {
			text, _, err := resolveAgentStringArg(promptCtx, call, "schema", depth)
			return text, err
		},
		skills:  func() ([]string, bool, error) { return resolveCallSkillsArg(call) },
		timeout: func() (time.Duration, error) { return resolveCallTimeoutArg(ctx, agentName, call, depth) },
	}
}

// runAgentArgs is one whole call of agent — hooks, guard, retries, cache and
// fallbacks — with the arguments args supplies.
func runAgentArgs(ctx *evalCtx, agentName string, agent *ast.Agent, args agentCallArgs, depth int) (response string, err error) {
	// One span per .run() call: its hooks, every attempt of every leg and
	// whatever those evaluate are its children.
	engine, _ := agentEngine(agent)
	if name, ok := ast.AgentModelEngine(agent); ok {
		engine = "model/" + name
	} else if engine == "" {
		engine = "cli"
	}
	spanCtx, span := telemetry.Start(goctxOf(ctx), "mhl.agent "+agentName,
		telemetry.Agent.String(agentName), telemetry.Engine.String(engine))
	defer enterSpan(ctx, spanCtx)()
	defer func() { telemetry.End(span, err) }()

	// Input arguments are evaluated once, in the caller's scope; agentCtx is
	// that scope plus the agent's own inputs, which every expression the
	// agent declares (args, cwd, stdin, log, timeout, its hooks) reads.
	// prompt:/schema: are the caller's expressions and never see them.
	var passed map[string]any
	if args.inputs != nil {
		if passed, err = args.inputs(); err != nil {
			return "", err
		}
	}
	agentCtx, err := bindAgentInputs(ctx, agentName, agent, passed, depth)
	if err != nil {
		return "", err
	}
	beforeResult, err := runAgentBeforeHook(agentCtx, agentName, agent, depth)
	if err != nil {
		return "", err
	}
	promptCtx := withBindings(ctx, beforeResult)

	promptText, ok, err := args.prompt(promptCtx)
	if err != nil {
		return "", fmt.Errorf("%s.run: %w", agentName, err)
	}
	if !ok || promptText == "" {
		return "", fmt.Errorf("%s.run requires a non-empty prompt", agentName)
	}
	var schemaText string
	if args.schema != nil {
		if schemaText, err = args.schema(promptCtx); err != nil {
			return "", fmt.Errorf("%s.run: %w", agentName, err)
		}
	}

	// Skills are composed once, here — before the primary attempt and
	// before any retry/fallback — so every leg (a retried primary call, or
	// a fallback agent) receives the exact same already-composed
	// promptText, the same way schemaText already is threaded to all of
	// them. A call that selects no skills never invokes system_prompt at
	// all: promptText stays exactly what the prompt argument produced,
	// so the request sent is identical to today's for any agent this
	// feature doesn't touch.
	var selectedSkillNames []string
	var hasSkills bool
	if args.skills != nil {
		if selectedSkillNames, hasSkills, err = args.skills(); err != nil {
			return "", fmt.Errorf("%s.run: %w", agentName, err)
		}
	}
	// The prompt a router fallback decides on is the call's, not the one
	// this agent's skills composed.
	callPrompt := promptText
	var skillObjs []any
	if hasSkills && len(selectedSkillNames) > 0 {
		skillObjs, err = resolveSkillObjects(ctx.prog, agent, agentName, selectedSkillNames)
		if err != nil {
			return "", err
		}
		promptText, err = runAgentSystemPromptHook(withBindings(agentCtx, beforeResult), agentName, agent, skillObjs, promptText, depth)
		if err != nil {
			return "", err
		}
	}

	var callTimeout time.Duration
	if args.timeout != nil {
		if callTimeout, err = args.timeout(); err != nil {
			return "", err
		}
	}
	opts := agentCallOptions{timeout: callTimeout}

	// The guard is the called agent's: its input checks see the final
	// prompt once, before any leg runs; its output checks run on every
	// response any leg would return (agent_guard.go).
	guard, err := resolveAgentGuard(agentCtx, agentName, agent, depth)
	if err != nil {
		return "", err
	}
	if guard != nil {
		if err := guard.checkInput(promptText); err != nil {
			return "", err
		}
		opts.checkOutput = guard.outputCheck()
	}

	response, err = runAgentAttemptWith(agentCtx, agentName, agent, promptText, schemaText, depth, opts)
	if err == nil {
		if agentTrace(agent) {
			fmt.Fprintf(ctx.out, "agent %s response:\n%s\n", agentName, auth.Redact(response))
		}
		return runAgentAfterHook(agentCtx, agentName, agent, response, depth)
	}

	if isGuardFault(err) {
		// A check that cannot decide would meet every leg the same way.
		return "", err
	}
	fallbacks, fbErr := agentFallback(ctx.prog, agent)
	if fbErr != nil {
		return "", fbErr
	}
	for i, leg := range fallbacks {
		fb, fbName := leg.agent, leg.name
		if leg.router != nil {
			// A router in `fallback:` decides, for this call, which of its
			// agents is the leg. One that cannot decide is a leg that
			// failed: the next fallback is tried.
			chosen, routeErr := routerLeafAgent(ctx, leg.name, leg.router, callPrompt, routeCallOf(passed, schemaText, selectedSkillNames), depth)
			if routeErr != nil {
				err = routeErr
				continue
			}
			fb, fbName = chosen, chosen.Name
		}
		if fbName == "" {
			fbName = fmt.Sprintf("%s.fallback[%d]", agentName, i)
		}
		// A fallback receives the same input values the call passed (not
		// the primary's defaults — it applies its own).
		fbCtx, bindErr := bindAgentInputs(ctx, fbName, fb, passed, depth)
		if bindErr != nil {
			return "", bindErr
		}
		response, fbAttemptErr := runAgentAttemptWith(fbCtx, fbName, fb, promptText, schemaText, depth, opts)
		if fbAttemptErr == nil {
			span.SetAttributes(telemetry.AnsweredBy.String(fbName))
			if agentTrace(fb) {
				fmt.Fprintf(ctx.out, "agent %s response (via %s):\n%s\n", agentName, fbName, auth.Redact(response))
			}
			return runAgentAfterHook(agentCtx, agentName, agent, response, depth)
		}
		err = fbAttemptErr // report the last fallback's error if every leg fails
		if isGuardFault(err) {
			return "", err
		}
	}
	return "", err
}

// resolveAgentStringArg reads call's `name:` argument as an ordinary
// expression — a variable, a json.stringify(...) call, string
// concatenation, or a plain literal (still interpolated for "${...}" spans,
// since that happens for any string literal through the normal evaluator) —
// and requires the result to be a string. Unlike resolvePromptArgument's
// plain-string branch, this doesn't restrict the argument to a literal
// string token: `prompt:` has that restriction because a bare identifier
// there would be ambiguous with the prompt-template-reference shape
// (`prompt: SecurityAuditPrompt(...)`), but `schema:` has no competing
// shape to disambiguate against, and a schema built at runtime (e.g.
// `schema: json.stringify({...})`) is the common case, not the exception.
// ok is false (with a nil error) when the named argument is absent, so a
// call that doesn't supply it behaves exactly as before this argument
// existed.
func resolveAgentStringArg(ctx *evalCtx, call *ast.Call, name string, depth int) (string, bool, error) {
	for _, arg := range call.Args {
		if arg.Name != name {
			continue
		}
		v, err := evalExprAt(ctx, arg.Value, depth)
		if err != nil {
			return "", false, err
		}
		s, ok := v.(string)
		if !ok {
			return "", false, fmt.Errorf("%s must be a string, got %s", name, typeName(v))
		}
		return s, true, nil
	}
	return "", false, nil
}

// agentCacheParams is the invocation identity folded into an agent response
// cache key (via traffic.RequestKey's `parameters`). It captures every input
// that can change the response for a given engine+prompt, so two agents that
// share a cache directory (`storage: "disk"`) but differ in how they call out
// resolve to different keys. Field order/names are part of the on-disk key —
// changing them invalidates existing cache entries.
type agentCacheParams struct {
	Command     string   `json:"command,omitempty"`
	Args        []string `json:"args,omitempty"`
	Stdin       string   `json:"stdin,omitempty"`
	Endpoint    string   `json:"endpoint,omitempty"`
	Model       string   `json:"model,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
	Schema      string   `json:"schema,omitempty"`
	// Cwd is last and omitempty so every key computed before `cwd:` existed
	// (no cwd) is byte-identical to what it was.
	Cwd string `json:"cwd,omitempty"`
	// Env likewise: nil (an inherited environment) leaves the key unchanged.
	Env *agentEnvCacheKey `json:"env,omitempty"`
	// Sandbox likewise: nil (the host) leaves the key unchanged.
	Sandbox *agentSandboxCacheKey `json:"sandbox,omitempty"`
	// ModelEngine likewise: nil (a cli/* or ollama/* agent).
	ModelEngine *agentModelCacheKey `json:"model_engine,omitempty"`
}

// runAgentAttempt executes a single agent (primary or one fallback leg)
// against its own cache and retry policy, without considering fallback —
// that's runAgent's job, since a fallback agent has its own independent
// retry/cache config and must not recurse into fallbacks of its own.
func runAgentAttempt(ctx *evalCtx, agentName string, agent *ast.Agent, promptText, schemaText string, depth int) (string, error) {
	return runAgentAttemptWith(ctx, agentName, agent, promptText, schemaText, depth, agentCallOptions{})
}

// runAgentAttemptWith is runAgentAttempt with the per-call overrides one
// `.run(...)` call supplied (see agentCallOptions).
func runAgentAttemptWith(ctx *evalCtx, agentName string, agent *ast.Agent, promptText, schemaText string, depth int, opts agentCallOptions) (string, error) {
	if err := checkAgentProps(agentName, agent); err != nil {
		return "", err
	}
	engine, _ := agentEngine(agent)

	// The agent's own property expressions (args, stdin, cwd, log, timeout)
	// see the call's prompt as `prompt`, so a declaration can pick the
	// prompt variant for its harness/model itself — `stdin:
	// prompt.target("claude/" + model)` — on every leg, fallbacks included
	// (prompt_variants.go). picks collects those selections for `trace`.
	propCtx := ctx
	var picks []string
	if ctx != nil {
		propCtx = withBindings(ctx, map[string]any{"prompt": promptText})
		propCtx.promptPicks = &picks
	}
	placement := agentPromptPlacement(agent)

	var command string
	var cmdArgs []string
	var stdinTemplate string
	var endpoint, model string
	var temperature *float64
	var cwd string
	var procEnv tools.Env
	var sandbox *tools.Sandbox
	var stdinText string
	var logCfg agentLog
	var hasLog bool
	var modelEng *modelEngine

	modelName, isModel := ast.AgentModelEngine(agent)
	if _, hasTools, _ := ast.AgentTools(agent); hasTools && !isModel {
		return "", fmt.Errorf("agent %q: tools needs a model engine (engine: Name, a declared extension model); a cli/* agent's CLI runs its own tools", agentName)
	}

	switch {
	case isModel:
		var cfgErr error
		if modelEng, cfgErr = resolveModelEngine(propCtx, agentName, agent, modelName, depth); cfgErr != nil {
			return "", cfgErr
		}
	case engine == "" || strings.HasPrefix(engine, "cli/"):
		var cfgErr error
		command, cmdArgs, stdinTemplate, cfgErr = resolveAgentCommand(propCtx, agent, depth)
		if cfgErr != nil {
			return "", cfgErr
		}
		if cmdArgs, cfgErr = resolveArgsPromptTargets(propCtx, agent, cmdArgs, promptText, &placement); cfgErr != nil {
			return "", fmt.Errorf("agent %q: %w", agentName, cfgErr)
		}
		// cwd and log are resolved once per leg, before any attempt: a bad
		// expression or a missing directory is a configuration error, never
		// something a retry could fix.
		if cwd, cfgErr = resolveAgentCwd(propCtx, agentName, agent, depth); cfgErr != nil {
			return "", cfgErr
		}
		if sandbox, cfgErr = resolveAgentSandbox(propCtx, agentName, agent, depth); cfgErr != nil {
			return "", cfgErr
		}
		if sandbox == nil {
			// In a sandbox the command is found in the image, and a
			// relative one under the mounted cwd.
			command = commandForCwd(command, cwd)
		}
		if procEnv, cfgErr = resolveAgentEnv(propCtx, agentName, agent, depth); cfgErr != nil {
			return "", cfgErr
		}
		if logCfg, hasLog, cfgErr = resolveAgentLog(propCtx, agentName, agent, depth); cfgErr != nil {
			return "", fmt.Errorf("agent %q: %w", agentName, cfgErr)
		}
		// stdin is resolved once per leg too — before the cache key, which
		// must see the variant a `${prompt.target(X)}` span picked.
		if stdinText, cfgErr = resolveAgentStdin(propCtx, agent, stdinTemplate, promptText, schemaText, &placement); cfgErr != nil {
			return "", fmt.Errorf("agent %q: %w", agentName, cfgErr)
		}
	case strings.HasPrefix(engine, "ollama/"):
		var cfgErr error
		endpoint, model, temperature, cfgErr = agentOllamaConfig(agent, engine)
		if cfgErr != nil {
			return "", cfgErr
		}
		for _, p := range agent.Props {
			if p.Name == "cwd" || p.Name == "sandbox" {
				return "", fmt.Errorf("agent %q: %s applies only to a subprocess (cli/*) agent, not to %s", agentName, p.Name, engine)
			}
		}
		if name, ok := agentHasEnvProps(agent); ok {
			return "", fmt.Errorf("agent %q: %s applies only to a subprocess (cli/*) agent, not to %s", agentName, name, engine)
		}
	default:
		return "", fmt.Errorf("agent %q: engine %q is not supported yet", agentName, engine)
	}

	if ctx != nil && agentTrace(agent) {
		for _, pick := range picks {
			fmt.Fprintf(ctx.out, "agent %s: %s\n", agentName, pick)
		}
	}

	cache, ttl, hasCache, err := agentCache(ctx, agentName, agent, depth)
	if err != nil {
		return "", err
	}
	var cacheKey string
	if hasCache {
		// The cache key must vary with everything that changes the response,
		// not just engine+prompt+schema: two `cli/*` agents differing only in
		// `command`/`args` (or two `ollama/*` agents differing in endpoint,
		// model or temperature) are distinct requests and must never hit each
		// other's entry on disk. traffic.RequestKey folds this whole struct
		// into the SHA-256 alongside engine and prompt.
		keyStdin := stdinTemplate
		if placement.stdinTargeted {
			// The template alone (`${prompt.target(model)}`) would let two
			// different variants share a key.
			keyStdin = stdinText
		}
		params := agentCacheParams{
			Command:     command,
			Args:        cmdArgs,
			Stdin:       keyStdin,
			Endpoint:    endpoint,
			Model:       model,
			Temperature: temperature,
			Schema:      schemaText,
			Cwd:         cwd,
			Env:         agentEnvKey(procEnv),
			Sandbox:     agentSandboxKey(sandbox),
		}
		if modelEng != nil {
			params.ModelEngine = modelEng.cacheKey()
		}
		cacheKey = traffic.RequestKey(engine, promptText, params)
		if !agentCacheBypassed(goctxOf(ctx)) {
			if cached, hit := cache.Get(cacheKey); hit {
				if response, ok := cached.(string); ok {
					// A cached response passes the output guard like a
					// live one; one it refuses is asked for again.
					checkErr := error(nil)
					if opts.checkOutput != nil {
						checkErr = opts.checkOutput(response)
					}
					if checkErr == nil {
						telemetry.Annotate(goctxOf(ctx), "", telemetry.CacheHit.Bool(true))
						return response, nil
					}
					if isGuardFault(checkErr) {
						return "", checkErr
					}
				}
			}
		}
	}

	retrier, err := agentRetry(ctx, agentName, agent, depth)
	if err != nil {
		return "", err
	}

	limiter, err := agentLimiter(ctx, agentName, agent, depth)
	if err != nil {
		return "", err
	}

	deadline, err := agentTimeout(propCtx, agentName, agent, depth)
	if err != nil {
		return "", err
	}
	if opts.timeout > 0 {
		deadline.timeout = opts.timeout
	}

	// once runs one attempt under goctx, the attempt's own span.
	once := func(goctx context.Context) (traffic.Result, error) {
		if err := limiter.Acquire(goctx); err != nil {
			return traffic.Result{}, fmt.Errorf("agent %q: rate limit: %w", agentName, err)
		}
		defer limiter.Release()

		// A subprocess/HTTP call can easily take longer than a human's
		// patience for silent output — without this, `mhl run` gives no
		// sign anything is happening between "step: X" and the eventual
		// "agent %s response:" line, which prints only once the call has
		// already returned. This fires right before the blocking call
		// starts (never on a cache hit, which returns above before `call`
		// is ever invoked, and once per retry attempt if the agent's
		// `retry:` config causes more than one). ctx is nil only in
		// agent_test.go's direct runAgentAttempt calls, which don't care
		// about trace output. Gated on agentTrace like every other trace
		// line — off unless this agent declares `trace: true`.
		if ctx != nil && agentTrace(agent) {
			fmt.Fprintf(ctx.out, "agent %s: calling...\n", agentName)
		}

		var result tools.Result
		var runErr error
		if modelEng != nil {
			var text string
			text, runErr = modelEng.attempt(goctx, ctx, promptText, schemaText, deadline.timeout, depth)
			result = tools.Result{Stdout: text}
		} else if engine == "" || strings.HasPrefix(engine, "cli/") {
			finalArgs, argErr := injectSchemaArg(injectPromptArg(cmdArgs, promptText, placement.placedElsewhere()), schemaText)
			if argErr != nil {
				return traffic.Result{}, fmt.Errorf("agent %q: %w", agentName, argErr)
			}
			// timeout/kill_grace bound this one attempt: a fresh deadline
			// per retry, enforced by tools.Cmd itself (SIGTERM to the
			// process group, the grace, then SIGKILL) rather than by a
			// context deadline, which traffic.Retrier would refuse to
			// retry and which would skip the grace.
			// The trace context goes in here, past the cache key: it changes
			// with every attempt and must never split a cache entry.
			cmd := tools.Cmd{Dir: cwd, Env: withTraceEnv(procEnv, goctx), Stdin: stdinText, Timeout: deadline.timeout, KillGrace: deadline.killGrace, Sandbox: sandbox}
			if sandbox != nil {
				telemetry.Annotate(goctx, "", telemetry.SandboxImage.String(sandbox.Image))
			}
			// Under `spawn`, a literal `log:` path is deliberately ignored:
			// several goroutines can be running the same agent at once, and
			// they would all interleave into that one file. The subprocess
			// output still reaches the step log through ctx.out (the
			// per-handle buffer, flushed in spawn order by
			// wait/drainAtStepEnd). A path computed per call (an
			// expression) is the caller's way of giving each call its own
			// file, so it is honored there too.
			if hasLog && (ctx == nil || !ctx.inSpawn || logCfg.dynamic) {
				logWriter, logErr := logCfg.writer()
				if logErr != nil {
					return traffic.Result{}, fmt.Errorf("agent %q: log: %w", agentName, logErr)
				}
				defer logWriter.Close()
				cmd.Stdout = logWriter
			}
			result, runErr = (adapters.CLI{Command: cmd}).Run(goctx, command, finalArgs...)
		} else {
			result, runErr = runOllamaAttempt(goctx, deadline.timeout, endpoint, model, promptText, temperature, schemaText)
		}
		if errors.Is(runErr, tools.ErrTimeout) {
			return traffic.Result{}, newAgentTimeoutError(agentName, deadline.timeout, result, runErr)
		}
		if runErr != nil {
			return traffic.Result{}, newAgentExitError(agentName, result.Stderr, result.Stdout, runErr)
		}
		response := strings.TrimSpace(result.Stdout)
		if response == "" {
			return traffic.Result{}, fmt.Errorf("agent %q returned an empty response", agentName)
		}
		return traffic.Result{Value: response}, nil
	}

	attempt := 0
	call := func() (traffic.Result, error) {
		attempt++
		goctx, span := telemetry.Start(goctxOf(ctx), "mhl.agent.attempt",
			telemetry.Leg.String(agentName), telemetry.Attempt.Int(attempt))
		res, err := once(goctx)
		telemetry.End(span, err)
		if err == nil && opts.checkOutput != nil {
			// A refused response fails this attempt (retry_on: "guardrail"
			// asks again); a check that cannot decide stops retrying.
			if err = opts.checkOutput(res.Value.(string)); isGuardFault(err) {
				err = traffic.Permanent(err)
			}
		}
		return res, err
	}

	result, err := retrier.Execute(goctxOf(ctx), call)
	if err != nil {
		return "", err
	}
	response := result.Value.(string)
	if hasCache {
		_ = cache.Set(cacheKey, response, ttl)
	}
	return response, nil
}

// runOllamaAttempt runs one ollama/* request, bounded by timeout when it is
// positive. Only the attempt's own deadline becomes tools.ErrTimeout; a
// cancel or deadline of the surrounding run/step (parent) is reported as-is,
// so the retrier still refuses to repeat it.
func runOllamaAttempt(parent context.Context, timeout time.Duration, endpoint, model, promptText string, temperature *float64, schemaText string) (tools.Result, error) {
	if timeout <= 0 {
		return (adapters.Ollama{}).Run(parent, endpoint, model, promptText, temperature, schemaText)
	}
	attemptCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	result, err := (adapters.Ollama{}).Run(attemptCtx, endpoint, model, promptText, temperature, schemaText)
	if err != nil && parent.Err() == nil && errors.Is(attemptCtx.Err(), context.DeadlineExceeded) {
		return result, fmt.Errorf("ollama %s: %w after %s", model, tools.ErrTimeout, tools.FormatDuration(timeout))
	}
	return result, err
}

// resolveAgentCommand evaluates an agent's `command`/`args`/`stdin`
// properties against ctx's real evalCtx — unlike ast.AgentCommand (the
// purely-syntactic reader internal/lang/lint uses), this lets any of the
// three be any expression, not just a string literal, e.g.
// `command: env("MODEL_CMD")` to pick a backend per environment without
// duplicating the whole agent declaration (MHL-Melhorias.md #1). Mirrors
// resolveExtensionDeclaration's pattern (extension_ops.go): every credential
// reference reachable in any of the three is resolved through
// internal/features/auth first, so a missing env var fails closed before
// anything runs and the secret is registered for auth.Redact regardless of
// which property it came from.
//
// The returned stdin string is the raw, pre-substitution template exactly
// as declared (its "${prompt}"/"${schema}" spans, if any, still literal) —
// resolveStdinText fills them in once promptText/schemaText are known, the
// same two-phase split resolveAgentCommand's args/injectPromptArg already
// use. An agent with no `stdin:` property returns "", meaning "route
// everything through argv as before, this property never existed for it".
func resolveAgentCommand(ctx *evalCtx, agent *ast.Agent, depth int) (string, []string, string, error) {
	var commandExpr, argsExpr, stdinExpr *ast.Expr
	for _, prop := range agent.Props {
		switch prop.Name {
		case "command":
			commandExpr = prop.Value
		case "args":
			argsExpr = prop.Value
		case "stdin":
			stdinExpr = prop.Value
		}
	}
	if commandExpr == nil {
		return "", nil, "", fmt.Errorf("agent %q has no command", agent.Name)
	}

	command, err := resolveCommandLikeExpr(ctx, agent.Name, "command", commandExpr, depth)
	if err != nil {
		return "", nil, "", err
	}
	if command == "" {
		return "", nil, "", fmt.Errorf("agent %q has no command", agent.Name)
	}

	var stdinTemplate string
	if stdinExpr != nil {
		stdinTemplate, err = resolveCommandLikeExpr(ctx, agent.Name, "stdin", stdinExpr, depth)
		if err != nil {
			return "", nil, "", err
		}
		if _, literal := ast.StringValue(stdinExpr); literal {
			stdinTemplate = substituteInputPlaceholders(ctx, agent, stdinTemplate)
		}
	}

	if argsExpr == nil {
		return command, nil, stdinTemplate, nil
	}
	arr := ast.BareArray(argsExpr)
	if arr == nil {
		args, err := resolveArgsExpr(ctx, agent.Name, argsExpr, depth)
		if err != nil {
			return "", nil, "", err
		}
		return command, args, stdinTemplate, nil
	}
	args := make([]string, 0, len(arr.Items))
	for _, item := range arr.Items {
		if item.Spread {
			spread, err := resolveArgsSpread(ctx, agent.Name, item, depth)
			if err != nil {
				return "", nil, "", err
			}
			args = append(args, spread...)
			continue
		}
		s, err := resolveCommandLikeExpr(ctx, agent.Name, "args", item, depth)
		if err != nil {
			return "", nil, "", err
		}
		if _, literal := ast.StringValue(item); literal {
			s = substituteInputPlaceholders(ctx, agent, s)
		}
		args = append(args, s)
	}
	return command, args, stdinTemplate, nil
}

// resolveCommandLikeExpr resolves one `command`/`args`-element-shaped
// expression to a string for resolveAgentCommand. A bare string literal —
// including the "${prompt}"/"${schema}" placeholder tokens
// injectPromptArg/injectSchemaArg substitute afterward — is returned
// completely as-is via ast.StringValue, exactly as it always was: this
// interpreter's string literals normally interpolate "${...}" spans against
// the environment, but a command/args literal never has (there is no
// `prompt` variable in scope to look up), and changing that now would
// silently break every existing agent declaration that happens to use
// "${prompt}"/"${schema}" or any other "${...}"-shaped literal text.
// Anything that isn't a bare string literal — env(...), string
// concatenation, a variable — is new (MHL-Melhorias.md #1: previously only a
// literal was accepted at all) and goes through the full expression
// evaluator, first failing closed on any credential reference it contains,
// mirroring resolveExtensionDeclaration's pattern (extension_ops.go).
func resolveCommandLikeExpr(ctx *evalCtx, agentName, propName string, expr *ast.Expr, depth int) (string, error) {
	if s, ok := ast.StringValue(expr); ok {
		return s, nil
	}
	if err := requireCredentials(expr); err != nil {
		return "", fmt.Errorf("agent %q: %s: %w", agentName, propName, err)
	}
	v, err := evalExprAt(ctx, expr, depth)
	if err != nil {
		return "", fmt.Errorf("agent %q: %s: %w", agentName, propName, err)
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("agent %q: %s must be a string, got %s", agentName, propName, typeName(v))
	}
	return s, nil
}

// injectPromptArg places promptText into args at the position marked by a
// literal "${prompt}" placeholder, e.g.:
//
//	args: ["-p", "${prompt}", "--agent", "flow", "--output-format", "stream-json"]
//
// This lets a CLI agent that requires its prompt in a specific position
// (not necessarily last, e.g. immediately after a flag like `-p`) declare
// that explicitly. When no placeholder is present and promptViaStdin is
// false, promptText is appended at the end, preserving the previous (and
// still most common) behavior. promptViaStdin is true when the agent's
// `stdin:` property already claims "${prompt}" (resolveStdinText handles
// substituting it there) — in that case args is left exactly as declared,
// since appending the full prompt to argv anyway would defeat the entire
// point of routing it through stdin instead (MHL-Melhorias.md: Windows
// CreateProcess's ~32,767-character argv limit).
func injectPromptArg(args []string, promptText string, promptViaStdin bool) []string {
	for i, a := range args {
		if a == "${prompt}" {
			out := append([]string{}, args...)
			out[i] = promptText
			return out
		}
	}
	if promptViaStdin {
		return args
	}
	return append(args, promptText)
}

// injectSchemaArg places schemaText into args at the position marked by a
// literal "${schema}" placeholder, e.g.:
//
//	args: ["-p", "${prompt}", "--json-schema", "${schema}"]
//
// so `.run(prompt: ..., schema: ...)` can reuse one agent declaration for
// several different response shapes. Unlike injectPromptArg, there's no
// append-at-end fallback: an agent that never declared "${schema}" leaves
// args untouched even if the call supplied `schema:` (it has nowhere to go).
// The reverse — args declares "${schema}" but the call left schemaText
// empty — is an error rather than leaking the literal placeholder text
// through to the real command line, since that's the one shape a caller
// could get wrong silently (unlike `prompt`, which every call already must
// supply or runAgent rejects it before getting here).
func injectSchemaArg(args []string, schemaText string) ([]string, error) {
	for i, a := range args {
		if a == "${schema}" {
			if schemaText == "" {
				return nil, fmt.Errorf(`args declares "${schema}" but no schema: argument was supplied`)
			}
			out := append([]string{}, args...)
			out[i] = schemaText
			return out, nil
		}
	}
	return args, nil
}

// resolveStdinText fills stdinTemplate's "${prompt}"/"${schema}" spans with
// the actual prompt/schema text, writing the result to the child process's
// standard input instead of argv (see the agent `stdin:` property, tools.Cmd
// docs). Unlike injectPromptArg/injectSchemaArg's args elements — each a
// discrete, separately-quoted argv slot where only a whole element exactly
// equal to the placeholder is recognized — stdin is one string an agent is
// free to compose around the placeholders (e.g. wrapping the prompt in a
// JSON envelope a backend's own stdin protocol expects), so every
// occurrence of either span is substituted wherever it appears, not only a
// stdin value that is nothing but the placeholder.
//
// An empty stdinTemplate (no `stdin:` property declared) returns ""; the
// caller leaves the subprocess's stdin attached to the null device, exactly
// as before this property existed. "${schema}" in stdinTemplate with no
// schema supplied is an error, mirroring injectSchemaArg, rather than
// leaking the literal placeholder text to the real subprocess.
func resolveStdinText(stdinTemplate, promptText, schemaText string) (string, error) {
	if stdinTemplate == "" {
		return "", nil
	}
	if schemaText == "" && strings.Contains(stdinTemplate, "${schema}") {
		return "", fmt.Errorf(`stdin declares "${schema}" but no schema: argument was supplied`)
	}
	text := strings.ReplaceAll(stdinTemplate, "${prompt}", promptText)
	text = strings.ReplaceAll(text, "${schema}", schemaText)
	return text, nil
}

// agentEngine reads the agent's engine property. ok is false when the
// property is absent or not a string.
func agentEngine(agent *ast.Agent) (string, bool) {
	return ast.AgentEngine(agent)
}

// agentLogPath is resolveAgentLog's path alone (agent_process.go), for
// callers that only need where the log goes.
func agentLogPath(ctx *evalCtx, agent *ast.Agent) (string, bool, error) {
	l, ok, err := resolveAgentLog(ctx, agent.Name, agent, 0)
	return l.path, ok, err
}

// agentTrace reads an agent's `trace` property — when true, runAgent and
// runAgentAttempt narrate that agent's "calling..." / "response:" lines to
// ctx.out for every `.run()` against it (language-design.md §5's other
// agent properties — cache/retry/rate_limit/fallback — are all opt-in the
// same declarative way). Off by default: an agent that never declares
// `trace` runs silently on stdout, same as before this property existed —
// only its return value reaches the calling .mh code either way. ok is
// deliberately not returned (unlike agentLogPath): "absent" and "false" mean
// exactly the same thing here, so callers don't need to tell them apart.
func agentTrace(agent *ast.Agent) bool {
	for _, prop := range agent.Props {
		if prop.Name == "trace" {
			v, _ := ast.BoolValue(prop.Value)
			return v
		}
	}
	return false
}

// agentOllamaConfig reads the endpoint/temperature configuration for an
// ollama/* engine agent. model is derived from engine (the part after
// "ollama/"). temperature is nil when the agent declares no temperature
// property.
func agentOllamaConfig(agent *ast.Agent, engine string) (endpoint, model string, temperature *float64, err error) {
	return ast.AgentOllamaConfig(agent, engine)
}

// agentRetry reads an agent's `retry: { max_attempts, delay, retry_on }`
// property into a traffic.Retrier. Absent `retry` yields a Retrier that
// runs the call exactly once, so callers can use it unconditionally. A
// `max_attempts`/`delay` written as an expression is evaluated against ctx
// on every call (agent_limits.go).
func agentRetry(ctx *evalCtx, agentName string, agent *ast.Agent, depth int) (traffic.Retrier, error) {
	cfg, err := ast.AgentRetryConfig(agent)
	if err != nil {
		return traffic.Retrier{}, err
	}
	if cfg.MaxAttemptsExpr != nil {
		if cfg.MaxAttempts, err = agentCountProp(ctx, agentName, "retry.max_attempts", cfg.MaxAttemptsExpr, depth); err != nil {
			return traffic.Retrier{}, err
		}
	}
	if cfg.DelayExpr != nil {
		if cfg.Delay, err = agentComputedDuration(ctx, agentName, "retry.delay", cfg.DelayExpr, depth, true); err != nil {
			return traffic.Retrier{}, err
		}
	}
	return traffic.Retrier{MaxAttempts: cfg.MaxAttempts, Delay: cfg.Delay, RetryOn: cfg.RetryOn}, nil
}

// agentCaches holds one long-lived *traffic.Cache per declared agent (keyed
// by the *ast.Agent node's identity, which is stable for the process's
// whole parse tree), so a `cache: {...}` agent actually accumulates hits
// across every `.run()` call for the lifetime of one `mhl run`/`mhl test`
// process — not just within a single describe block or pipeline step, both
// of which get their own fresh evalCtx (see eval.go's evalCtx doc comment).
// traffic.Cache already serializes its own reads/writes internally, so this
// map only needs to protect first-touch creation for a given agent.
var (
	agentCachesMu sync.Mutex
	agentCaches   = map[*ast.Agent]*traffic.Cache{}
)

// agentCache reads an agent's `cache: { ttl, storage }` property. hasCache
// is false when the agent declares no `cache` property at all, letting the
// caller skip the cache lookup entirely rather than treating "no cache" and
// "cache with zero TTL" the same way.
//
// Without `storage: "disk"`, entries live only in agentCaches for this
// process — real, but gone once `mhl` exits. With `storage: "disk"`, they
// also persist as JSON under .mhl-cache/, surviving across separate `mhl`
// invocations too.
//
// `strategy` other than exact-match (SHA-256 of engine+prompt+parameters)
// is rejected by ast.AgentCacheConfig before this ever runs. A `ttl`
// written as an expression is evaluated against ctx on every call, before
// the agent runs, so a bad value fails the call up front.
func agentCache(ctx *evalCtx, agentName string, agent *ast.Agent, depth int) (cache *traffic.Cache, ttl time.Duration, hasCache bool, err error) {
	cfg, hasCache, err := ast.AgentCacheConfig(agent)
	if err != nil || !hasCache {
		return nil, 0, false, err
	}
	ttl = cfg.TTL
	if cfg.TTLExpr != nil {
		if ttl, err = agentComputedDuration(ctx, agentName, "cache.ttl", cfg.TTLExpr, depth, false); err != nil {
			return nil, 0, false, err
		}
	}
	dir := ""
	if cfg.DiskStorage {
		dir = ".mhl-cache"
	}
	agentCachesMu.Lock()
	cache, ok := agentCaches[agent]
	if !ok {
		cache = traffic.NewCache(dir)
		agentCaches[agent] = cache
	}
	agentCachesMu.Unlock()
	return cache, ttl, true, nil
}

// agentLimiters holds one long-lived *traffic.Limiter per declared agent —
// same rationale and mechanics as agentCaches: a Limiter's state
// (RPM window, concurrency semaphore) only means anything if the same
// instance persists across every `.run()` call for that agent.
var (
	agentLimitersMu sync.Mutex
	agentLimiters   = map[*ast.Agent]*traffic.Limiter{}
)

// agentLimiter reads an agent's `rate_limit: { requests_per_minute,
// concurrency, on_exceeded }` property. Unlike agentCache, it always
// returns a real, non-nil *traffic.Limiter — a zero-value Limiter{} when
// the agent declares no `rate_limit` at all, or when a declared field is
// left unset. That's a genuine no-op by construction: Limiter.Acquire only
// enters the concurrency semaphore `if l.Concurrency > 0` and only enters
// the requests-per-minute wait loop `if l.RequestsPerMinute > 0`
// (rate_limit.go), so callers can call Acquire/Release unconditionally for
// every agent without a hasLimit guard.
//
// `on_exceeded` other than "queue" (Limiter.Acquire only implements block-
// and-wait) is rejected by ast.AgentLimiterConfig before this ever runs.
//
// A `requests_per_minute`/`concurrency` written as an expression is
// evaluated once, against the ctx of the call that builds the limiter — the
// agent's first call in this process — since every later call shares that
// limiter (and, under `mhl serve`, so does every later run). It is
// evaluated outside agentLimitersMu: the expression may call a tool or an
// agent, whose own limiter takes the lock. Two first calls racing may both
// evaluate it; the first limiter stored wins.
func agentLimiter(ctx *evalCtx, agentName string, agent *ast.Agent, depth int) (*traffic.Limiter, error) {
	cfg, hasLimit, err := ast.AgentLimiterConfig(agent)
	if err != nil {
		return nil, err
	}
	if !hasLimit {
		return &traffic.Limiter{}, nil
	}
	agentLimitersMu.Lock()
	shared, ok := agentLimiters[agent]
	agentLimitersMu.Unlock()
	if ok {
		return shared, nil
	}
	if cfg.RequestsPerMinuteExpr != nil {
		if cfg.RequestsPerMinute, err = agentCountProp(ctx, agentName, "rate_limit.requests_per_minute", cfg.RequestsPerMinuteExpr, depth); err != nil {
			return nil, err
		}
	}
	if cfg.ConcurrencyExpr != nil {
		if cfg.Concurrency, err = agentCountProp(ctx, agentName, "rate_limit.concurrency", cfg.ConcurrencyExpr, depth); err != nil {
			return nil, err
		}
	}
	limiter := &traffic.Limiter{RequestsPerMinute: cfg.RequestsPerMinute, Concurrency: cfg.Concurrency, OnExceeded: cfg.OnExceeded}
	agentLimitersMu.Lock()
	defer agentLimitersMu.Unlock()
	if shared, ok := agentLimiters[agent]; ok {
		return shared, nil
	}
	agentLimiters[agent] = limiter
	return limiter, nil
}

// agentFallback reads an agent's `fallback: [...]` property. Each item is
// either an inline `agent { ... }` literal (Primary.Agent — the same node
// ast.Agent already reuses for a top-level `export agent Name {}`
// declaration, just with Name left blank), or a bare identifier naming
// another agent already declared in the program (e.g. `fallback:
// [ClaudeCLI]`), resolved the same way a top-level `ClaudeCLI.run(...)`
// statement resolves its receiver.
//
// A name may also be a declared router: that leg is whichever of the
// router's agents it picks for the call (routerLeafAgent).
func agentFallback(prog *ast.Program, agent *ast.Agent) ([]fallbackLeg, error) {
	refs, err := ast.AgentFallbackRefs(agent)
	if err != nil || refs == nil {
		return nil, err
	}
	fallbacks := make([]fallbackLeg, 0, len(refs))
	for _, ref := range refs {
		if ref.Inline != nil {
			fallbacks = append(fallbacks, fallbackLeg{agent: ref.Inline, name: ref.Inline.Name})
			continue
		}
		if fb, found := findAgent(prog, ref.Name); found {
			fallbacks = append(fallbacks, fallbackLeg{agent: fb, name: fb.Name})
			continue
		}
		if router, found := findRouter(prog, ref.Name); found {
			fallbacks = append(fallbacks, fallbackLeg{router: router, name: ref.Name})
			continue
		}
		return nil, fmt.Errorf("agent %q fallback: agent %q is not declared", agent.Name, ref.Name)
	}
	return fallbacks, nil
}

// fallbackLeg is one entry of an agent's `fallback:`: an agent, or a router
// that picks one per call. name is the declared name ("" for an inline
// agent).
type fallbackLeg struct {
	agent  *ast.Agent
	router *ast.Router
	name   string
}

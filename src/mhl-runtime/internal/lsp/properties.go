package lsp

import "github.com/mh-language/mhl-core-runtime/internal/lang/ast"

// propertyItem builds a plain `name: ` completion (matching methodItems'
// `m + "("` convention for its own InsertText) for a property that isn't a
// grammar keyword — checkpoint/repeat/retry/... are all just an ordinary
// `Ident ':' expr` Property node (internal/lang/ast), same as any agent
// config field, not a reserved word the parser itself knows about.
func propertyItem(name, detail string) completionItem {
	return completionItem{Label: name, Kind: kindProperty, Detail: detail, InsertText: name + ": "}
}

// completionTagDeprecated is LSP's CompletionItemTag.Deprecated.
const completionTagDeprecated = 1

// deprecatedItem marks it struck through and sorts it after the others.
func deprecatedItem(it completionItem) completionItem {
	it.Tags = []int{completionTagDeprecated}
	it.SortText = "~" + it.Label
	return it
}

// pipelinePropertyItems/loopPipelineExtraPropertyItems are what's valid
// directly inside a `pipeline { ... }` body beyond the Step/PipelineInput/
// VarDecl keywords already in the `keywords` list (input/var/step). Both are
// derived from ast.PipelineBodyProperties — the single source of truth also
// used by runtime.PipelineFromAST and lint — so a new body property is one
// edit in `ast`, never here. `repeat` (LoopOnly) is offered only under a
// `loop` pipeline, where it actually takes effect.
var pipelinePropertyItems, loopPipelineExtraPropertyItems = func() (base, loopOnly []completionItem) {
	for _, p := range ast.PipelineBodyProperties {
		if p.ParamType != "" {
			base = append(base, onHookItem(p))
		}
		it := propertyItem(p.Name, p.Doc)
		if p.Deprecated {
			it = deprecatedItem(it)
		}
		if p.LoopOnly {
			loopOnly = append(loopOnly, it)
		} else {
			base = append(base, it)
		}
	}
	return base, loopOnly
}()

// onHookItem is the `on <event>(param) { ... }` snippet for one lifecycle
// hook (ast.PipelineHook) — the current spelling; its `<event>: (param) ->`
// property item is offered struck through beside it.
func onHookItem(p ast.PipelineBodyProperty) completionItem {
	param := map[string]string{"SessionContext": "session", "StepContext": "step", "FailureContext": "failure"}[p.ParamType]
	return completionItem{
		Label:            "on " + p.Name,
		Kind:             kindSnippet,
		Detail:           p.Doc,
		InsertText:       "on " + p.Name + "(${1:" + param + "}) {\n\t$0\n}",
		InsertTextFormat: insertTextFormatSnippet,
	}
}

// spawnFieldItems mirrors runtime.spawnConfigFromExpr's field switch.
var spawnFieldItems = []completionItem{
	deprecatedItem(propertyItem("max_concurrency", "deprecated — prefer `spawn xs concurrency N = ...`; integer > 0, run-wide ceiling (default 4)")),
}

// checkpointFieldItems are the fields the deprecated `checkpoint: { ... }`
// block used to read. The runtime ignores them all now (every run is
// checkpointed per step, resumable for 30 days); they are still offered,
// struck through, so an existing block completes and explains itself.
var checkpointFieldItems = []completionItem{
	deprecatedItem(propertyItem("enabled", "ignored — checkpointing can no longer be turned off")),
	deprecatedItem(propertyItem("strategy", `ignored — always "per_step"`)),
	deprecatedItem(propertyItem("storage", "ignored")),
	deprecatedItem(propertyItem("ttl", "ignored — a stopped run stays resumable for 30 days")),
}

// repeatFieldItems mirrors runtime.repeatConfigFromExpr's field switch.
var repeatFieldItems = []completionItem{
	deprecatedItem(propertyItem("stop_when", "deprecated — end the loop with `break` in a step")),
	deprecatedItem(propertyItem("max_iterations", "deprecated — write `loop workflow X max N`")),
}

// contextFieldItems mirrors runtime.contextConfigFromExpr's field switch.
var contextFieldItems = []completionItem{
	deprecatedItem(propertyItem("source", `deprecated — "latest" (default) or "session:<id>": which prior run context.vars is read from`)),
	deprecatedItem(propertyItem("require", "deprecated — boolean: fail the run when source resolves to no stored state")),
}

// agentPropertyItems lists only what internal/engine/interpreter/agent.go
// actually reads (agentEngine/agentCommand/agentOllamaConfig/resolveAgentLog/resolveAgentCwd/
// agentTrace/agentRetry/agentCache/agentLimiter/agentFallback/agentHookExpr/
// agent_guard.go's resolveAgentGuard)
// — not every field docs/site/reference.html may still show aspirationally
// (api_key, system_instructions aren't implemented yet), so this
// list doesn't suggest config an agent declaration can write but the runtime
// will silently ignore.
var agentPropertyItems = []completionItem{
	propertyItem("engine", `e.g. "cli/claude-code", "ollama/qwen2.5-coder", or the name of a declared extension model (engine: Claude) — the API engine, which runs the tool loop itself`),
	propertyItem("command", "cli/* engine: the executable to run"),
	propertyItem("args", "cli/* engine: argv — an array (supports ${prompt}/${schema} placeholders as whole elements, ${name} of a declared input anywhere in an element, and ...expr to splice in a string array, [] inserting nothing), or any expression yielding a string array"),
	propertyItem("stdin", "cli/* engine: text written to the subprocess's standard input (supports ${prompt}/${schema} and ${name} of a declared input, substituted wherever they appear). Keeps large content out of argv — needed on Windows, where CreateProcess caps the whole command line at ~32,767 characters"),
	propertyItem("cwd", "cli/* engine: directory the process starts in — any string expression, evaluated per call; relative to mhl's working directory; must exist (the call fails before starting otherwise); \"\" = mhl's own"),
	propertyItem("env", `cli/* engine: object of strings set in the process's environment, e.g. {"DOTNET_CLI_HOME": "/tmp"} — applied after env_clear and env_remove; any expression, evaluated per call; env("NAME") inside it is a credential (fail-closed, masked)`),
	propertyItem("env_remove", `cli/* engine: array of variable names dropped from the inherited environment, e.g. ["GITHUB_TOKEN"] (case-insensitive on Windows)`),
	propertyItem("env_clear", "cli/* engine: bool — true starts the process from an empty environment (only what env sets; Windows adds SYSTEMROOT)"),
	propertyItem("sandbox", `cli/* engine: {image, network?, read_only?, credentials?} — runs every call in a fresh container (Docker or Podman, MHL_SANDBOX_RUNTIME) with cwd mounted at /work; no network unless network: true, only what env sets, your uid:gid, removed afterwards; credentials: ["~/.codex"] mounts a CLI's login read-write under the container's HOME; e.g. { image: "node:22" }`),
	propertyItem("tools", "model engine (engine: Name): the tools its model may call — tool methods or whole tools (every method that is not internal), e.g. [Repo.read_file, Search]; each method's /// doc is its description, its parameters the input schema"),
	propertyItem("endpoint", "ollama/* engine: server URL"),
	propertyItem("temperature", "ollama/* engine only"),
	propertyItem("log", "cli/* engine: file path every call's raw stdout streams into, line by line — a string (interpolated for ${...} spans, e.g. ${context.session_id}) or any expression evaluated per call; \"\" turns it off for that call"),
	propertyItem("log_mode", `"append" (default: every attempt adds to the file) or "truncate" (each attempt starts the file empty)`),
	propertyItem("trace", "boolean: echo calling/response lines to the console (default off)"),
	propertyItem("retry", "{ max_attempts, delay, retry_on, backoff }"),
	propertyItem("cache", "{ ttl, storage, strategy }"),
	propertyItem("rate_limit", "{ requests_per_minute, concurrency, on_exceeded }"),
	propertyItem("fallback", "array of inline agent {...} literals or declared agent names"),
	propertyItem("timeout", "duration (e.g. 30m), duration string or seconds: per-attempt deadline — on expiry the process tree gets SIGTERM, then SIGKILL after kill_grace, and the call fails with a `timeout` error retry_on can match"),
	propertyItem("kill_grace", "duration (default 10s): wait between SIGTERM and SIGKILL once timeout elapses; 0s kills at once (Windows always kills at once)"),
	propertyItem("skills", "array of declared skill names this agent may receive via run(skills: [...]) — requires system_prompt"),
	deprecatedItem(propertyItem("system_prompt", "deprecated spelling of on system_prompt(skills, prompt) { ... }")),
	deprecatedItem(propertyItem("before", "deprecated spelling of on before { ... }")),
	deprecatedItem(propertyItem("after", "deprecated spelling of on after(result) { ... }")),
	propertyItem("guard", "{ input: [...], output: [...] }: checks, (text) -> ... or Tool.method, each returning true, false or {ok, reason}; input runs once on the prompt, output on every response (a refusal fails the attempt: retry_on \"guardrail\")"),
	deprecatedItem(propertyItem("description", "deprecated: write the summary as /// lines right above the agent; a router's decider folds it into the decision prompt alongside the agent's name")),
}

// agentHookItems are the `on <event>` handlers an agent body may carry
// (ast.AgentHooks), offered beside the struck-through properties they
// replace.
var agentHookItems = func() []completionItem {
	docs := map[string]string{
		"before":        "runs once before the prompt is built; the fields of the object it returns become ${...} bindings of the prompt",
		"system_prompt": "composes the outgoing prompt when a call selects skills, and returns it; skills is a list of {name, frontmatter, content}",
		"after":         "runs once on the final response; a returned string replaces it, anything else passes it through",
	}
	items := make([]completionItem, 0, len(ast.AgentHooks))
	for _, h := range ast.AgentHooks {
		head := "on " + h.Name
		if h.Params != "" {
			head += "(" + h.Params + ")"
		}
		items = append(items, completionItem{
			Label:            "on " + h.Name,
			Kind:             kindSnippet,
			Detail:           head + " { ... } — " + docs[h.Name],
			InsertText:       head + " {\n\t$0\n}",
			InsertTextFormat: insertTextFormatSnippet,
		})
	}
	return items
}()

// agentInputItem is the `input name: type [= default]` declaration an agent
// body may carry alongside its properties (ast.Agent.Inputs) — a per-call
// parameter `.run(prompt: ..., name: value)` fills.
var agentInputItem = completionItem{
	Label:            "input",
	Kind:             kindKeyword,
	Detail:           "per-call parameter: `input name: type [= default]`, filled by `.run(prompt: ..., name: value)` and readable by args, cwd, stdin, log, timeout and the hooks",
	InsertText:       "input ${1:name}: ${2:string}",
	InsertTextFormat: insertTextFormatSnippet,
}

// routerPropertyItems is what's valid directly inside a `router { ... }`
// body, derived from ast.RouterBodyProperties — the single source of truth
// also used by lint (checkRouterProperties) — the same pattern
// pipelinePropertyItems uses, not hand-written like agentPropertyItems.
var routerPropertyItems = func() []completionItem {
	items := make([]completionItem, 0, len(ast.RouterBodyProperties)+1)
	for _, p := range ast.RouterBodyProperties {
		it := propertyItem(p.Name, p.Doc)
		if p.Hook {
			// `on select(prompt) { ... }` is the current spelling; the
			// property is offered struck through beside it.
			items = append(items, completionItem{
				Label:            "on " + p.Name,
				Kind:             kindSnippet,
				Detail:           p.Doc,
				InsertText:       "on " + p.Name + "(${1:prompt}) {\n\t$0\n}",
				InsertTextFormat: insertTextFormatSnippet,
			})
			it = deprecatedItem(it)
		}
		if p.Deprecated {
			it = deprecatedItem(it)
		}
		items = append(items, it)
	}
	return items
}()

// evalPropertyItems lists an `eval` body's properties, derived from
// ast.EvalBodyProperties like routerPropertyItems.
var evalPropertyItems = func() []completionItem {
	items := make([]completionItem, 0, len(ast.EvalBodyProperties))
	for _, p := range ast.EvalBodyProperties {
		items = append(items, propertyItem(p.Name, p.Doc))
	}
	return items
}()

// retryFieldItems mirrors agentRetry's field switch. backoff is listed even
// though ast.AgentRetryConfig rejects any value other than "exponential" —
// it's valid syntax, just constrained to the one implemented value.
var retryFieldItems = []completionItem{
	propertyItem("max_attempts", "integer, or an expression evaluated per call yielding a positive integer (a number or a numeric string, e.g. env(\"RETRIES\", \"3\"))"),
	propertyItem("delay", "duration between attempts, or an expression evaluated per call yielding a duration, a duration string or seconds"),
	propertyItem("retry_on", "array of status codes/strings to retry on — \"timeout\" and \"guardrail\" match those failures"),
	propertyItem("backoff", `only "exponential" is implemented; any other value is rejected`),
}

// cacheFieldItems mirrors agentCache's field switch. strategy is listed for
// the same implemented-value-only reason as retry's backoff above.
var cacheFieldItems = []completionItem{
	propertyItem("ttl", "duration, default 24h — or an expression evaluated per call yielding a positive duration, a duration string or seconds"),
	propertyItem("storage", `"disk" persists across separate mhl runs; default is in-memory only`),
	propertyItem("strategy", `only "exact" is implemented; any other value is rejected`),
}

// rateLimitFieldItems mirrors agentLimiter's field switch.
var rateLimitFieldItems = []completionItem{
	propertyItem("requests_per_minute", "integer, or an expression yielding a positive integer — evaluated once, by the agent's first call (the limiter is shared)"),
	propertyItem("concurrency", "integer: max simultaneous calls — or an expression yielding a positive integer, evaluated once by the agent's first call"),
	propertyItem("on_exceeded", `only "queue" (block-and-wait) is implemented; any other value is rejected`),
}

// guardFieldItems mirrors ast.AgentGuardConfig's two lists.
var guardFieldItems = []completionItem{
	propertyItem("input", "[(text) -> ..., Tool.method]: checks run once on the final prompt, before any attempt; a refusal fails the call with no retry or fallback"),
	propertyItem("output", "[(text) -> ..., Tool.method]: checks run on every response, cached or live; a refusal fails that attempt (retry_on \"guardrail\"), then a fallback may answer"),
}

// propertyItemsFor returns the property-name completions valid directly
// inside the block stack's innermost (last) entry — nil when that block
// isn't one property-position completion has an opinion about (a step body,
// an if/while/try block, a plain object literal, ...), in which case
// completionAt's general keyword+symbol list is left untouched.
// limitsPropertyItems are a `limits` declaration's properties
// (ast.ReadLimits), limitsTimeoutsFieldItems its `timeouts` object's one
// reserved key.
var limitsPropertyItems = []completionItem{
	propertyItem("iterations", `positive whole number, or env("NAME", default): the iteration ceiling of a loop workflow that applies this policy (a literal `+"`max N`"+` wins)`),
	propertyItem("timeouts", `object of named durations, each a literal or env("NAME", default): `+"`default`"+` caps every step without a timeout of its own; any other entry is named by `+"`timeout Name.timeouts.<entry>`"),
}

var limitsTimeoutsFieldItems = []completionItem{
	propertyItem("default", `duration, or env("NAME", default): the timeout of every step without a `+"`timeout`"+` clause of its own, in a workflow that applies this policy`),
}

func propertyItemsFor(path string, stack []blockRef) []completionItem {
	if len(stack) == 0 {
		return nil
	}
	top := stack[len(stack)-1]
	if top.Kind == blockExtension {
		return extensionPropertyItems(path, top.ExtKind, top.ExtProvider)
	}
	switch top.Kind {
	case blockPipeline:
		return pipelinePropertyItems
	case blockLoopPipeline:
		items := make([]completionItem, 0, len(pipelinePropertyItems)+len(loopPipelineExtraPropertyItems))
		items = append(items, pipelinePropertyItems...)
		items = append(items, loopPipelineExtraPropertyItems...)
		return items
	case blockAgent:
		items := make([]completionItem, 0, len(agentPropertyItems)+len(agentHookItems)+1)
		items = append(items, agentInputItem)
		items = append(items, agentHookItems...)
		return append(items, agentPropertyItems...)
	case blockRouter:
		return routerPropertyItems
	case blockEval:
		return evalPropertyItems
	case blockCheckpoint:
		return checkpointFieldItems
	case blockSpawn:
		return spawnFieldItems
	case blockRepeat:
		return repeatFieldItems
	case blockContext:
		return contextFieldItems
	case blockRetry:
		return retryFieldItems
	case blockCache:
		return cacheFieldItems
	case blockRateLimit:
		return rateLimitFieldItems
	case blockGuard:
		return guardFieldItems
	case blockLimits:
		return limitsPropertyItems
	case blockLimitsTimeouts:
		return limitsTimeoutsFieldItems
	default:
		return nil
	}
}

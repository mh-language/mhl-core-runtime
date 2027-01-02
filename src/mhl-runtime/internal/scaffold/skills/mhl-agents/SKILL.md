---
name: mhl-agents
description: Declare and call LLM backends in mhl. Use for agent, router, prompt, skill and schema declarations, before and after hooks, guardrails on prompts and responses, structured output, and retry, cache, rate_limit or fallback configuration.
---

# mhl agents

Assumes the `mhl-language` skill. An `agent` takes a prompt and returns a string. A CLI
subprocess (`cli/*`) or an Ollama request (`ollama/*`) is a **one-shot call**: it cannot
call a tool mid-generation on mhl's behalf, so the program does the deterministic work
around the model: it fetches the data, builds the prompt, and validates the answer. A
**model engine** (`engine: Claude`, an `extension model`) is the exception: its model may
call the `tool` methods the agent lists in `tools:` (see below).

## Declaring an agent

For a real harness, start from its template: `mhl new list agent` names one per CLI
(`cli-claude`, `cli-gemini`, `cli-codex`), `ollama`, and one per API (`api-claude`,
`api-openai`, `api-gemini`), each with that harness's flags and a tested parser around it.

The runtime reads exactly: `engine`, `command`, `args`, `stdin`, `cwd`, `env`,
`env_remove`, `env_clear`, `endpoint`, `temperature`, `log`, `log_mode`, `trace`, `retry`,
`cache`, `rate_limit`, `fallback`, `timeout`, `kill_grace`, `sandbox`, `tools`, `skills`,
`guard`, plus the hooks `on before`, `on system_prompt` and `on after`. The `///` lines
above the declaration are its description.
Anything else fails both `mhl lint` and the call itself, including `api_key` (let the CLI
read its own environment; a model engine's key is its extension declaration's). `Name.run(...)` takes only `prompt`, `schema`, `skills`,
`timeout` and the agent's own declared `input`s. Any other argument is an error, not an
ignored extra.

```mh
agent Claude {
    engine: "cli/claude-code"
    command: env("MODEL_CMD", "claude")     // swappable per environment
    args: ["-p", "${prompt}", "--output-format", "text"]

    retry: {
        max_attempts: 3
        delay: 2s
        retry_on: [500, 503, "timeout", "rate_limit"]
    }

    timeout: 10m                            // per attempt
    cache: { ttl: 10m, storage: "disk" }
    rate_limit: { requests_per_minute: 20, concurrency: 2 }
}

agent Local {
    engine: "ollama/qwen2.5-coder"
    endpoint: "http://localhost:11434"
    temperature: 0.1
    fallback: [Claude]
}
```

**Placeholders.** `"${prompt}"` and `"${schema}"` are recognized only as a **whole**
`args:` element. `"pre ${prompt}"` is a lint error. Without either placeholder, the prompt
is appended as the last argument. An `args:` element may also be an expression
(`env("FLAG", "x")`). A `"${name}"` naming a declared `input` is substituted anywhere in a
literal `args:` element or in `stdin:`.

**Large prompts** go through `stdin:` instead of `args:`, where placeholders are
substituted anywhere in the string. Whole documents in argv hit the ~32 KB command-line
limit on Windows. Some CLIs treat piped text that reads like an instruction as prompt
injection, so keep stdin content phrased as data and the instruction in `args:`.

```mh
agent Summarizer {
    command: "sh"
    args: ["-c", "cat"]              // stands in for: claude -p "Summarize stdin"
    stdin: "${prompt}"
}

test summarizer {
    describe prompt_arrives_on_stdin {
        are_equal(Summarizer.run(prompt: "a long document"), "a long document")
    }
}
```

**Sandbox an agent that runs commands it chooses.** `sandbox: { image: "node:22" }` runs
every call in a fresh container (Docker, or Podman, or `MHL_SANDBOX_RUNTIME`). `cwd` is
mounted at `/work`, the container gets only what `env:` sets, and it has no network
unless `network: true`. `read_only: true` mounts `cwd` read-only, for a reviewer. The CLI
must be in the image, and a model CLI needs `network: true` to reach its API. Without a
container runtime the call fails; it never falls back to the host.

The container does not see your logins. Give the CLI an API key through `env:`
(`ANTHROPIC_API_KEY: env("ANTHROPIC_API_KEY")`), or mount a login kept in a file with
`credentials: ["~/.codex"]`: read-write, under the container's `HOME`, so a refreshed
token reaches yours. Claude Code keeps a subscription login in the macOS Keychain, which
cannot be mounted: on a Mac use `claude setup-token` and pass the token as
`CLAUDE_CODE_OAUTH_TOKEN` in `env:`; on Linux, `credentials: ["~/.claude",
"~/.claude.json"]` works. Mount only the CLI's own login, never `~/.ssh`.

**Give every network-bound agent a `timeout:`.** Without one, a CLI that hangs on a dead
connection hangs the step forever. The deadline applies per attempt. When it elapses, the
agent's whole process group gets SIGTERM, then SIGKILL after `kill_grace:` (default
`10s`). The call then fails with `agent "Name" timeout after 10m: <stderr tail>`. A
timeout is retried only when `retry_on` lists `"timeout"` (or `retry_on` is absent), so
leave `"timeout"` out for agents that edit files. `Name.run(..., timeout: 45m)` overrides
the deadline for one call. The value may also be an expression that yields a duration
string, such as `"30m"`.

```mh
agent Hung {
    command: "sh"
    args: ["-c", "sleep 5"]                 // stands in for a CLI stuck on the network
    timeout: 200ms
}

test hung_agent {
    describe times_out_and_finally_runs {
        var message = ""
        var cleaned = false

        try {
            Hung.run(prompt: "x")
        } catch (e) {
            message = e
        } finally {
            cleaned = true
        }

        is_true(message.contains("timeout after 200ms"))
        is_true(cleaned)
    }
}
```

**Run the CLI directly, not through a wrapper script.** Declare what changes per call as
inputs: `input repo: path`, `input model: string = "auto"`. A call fills them by name,
`Coder.run(prompt: task, repo: "/abs")`. An input without a default is required, and a
name the agent doesn't declare is an error. `args`, `cwd`, `stdin`, `log`, `timeout` and
the hooks read inputs by name. The `prompt:` argument doesn't see them. A fallback gets the
same inputs, so it must declare them all.

- `cwd:` sets the directory the process starts in. It must exist, or the call fails before
  anything starts. A relative `command:` such as `"./bin/x"` still resolves against mhl's
  directory.
- `...expr` inside `args:` splices in a string array. `[]` inserts nothing, so
  `...(if (e.is_empty()) [] else ["--effort", e])` drops a flag pair, and
  `...dirs.flat_map((d) -> ["--add-dir", d])` repeats one. A `null` spread is an error.
- `log:` streams stdout live into a file. `""` turns it off for that call. Add
  `log_mode: "truncate"` so each retry starts the file empty.
- When the process exits non-zero, the error ends with `partial stdout:` and the tail of
  its stdout. `retry_on` never matches that part.

```mh
agent Coder {
    input repo: path
    input effort: string = ""
    input dirs: path[] = []
    input live: string = ""

    command: "sh"

    // stands in for a coding CLI: prints its directory and argv
    args: [
        "-c", "echo \"$(pwd -P) $*\"", "sh",
        ...(if (effort.is_empty()) [] else ["--effort", effort]),
        ...dirs.flat_map((d) -> ["--add-dir", d])
    ]
    stdin: "${prompt}"
    cwd: repo                               // per call: no `cd` wrapper
    log: live
    log_mode: "truncate"
}

test coder_in_repo {
    describe inputs_shape_each_call {
        are_equal(Coder.run(prompt: "fix", repo: "/"), "/")
        are_equal(

            Coder.run(prompt: "fix", repo: "/", effort: "high", dirs: ["/a"], live: "/tmp/mhl-skill-live/coder.log"),
            "/ --effort high --add-dir /a"
        )

        is_true(fs.read("/tmp/mhl-skill-live/coder.log").contains("--add-dir /a"))
    }
}
```

A failed call retries, then tries each `fallback` in order, then raises a catchable error.
`retry.backoff`, `cache.strategy` and `rate_limit.on_exceeded` accept one value each
(`"exponential"`, `"exact"`, `"queue"`), so leave them out.

Give any agent call that a resume may repeat a `cache`.

## Feeding context: before and after

Fetch data in a `before` hook rather than asking the model to go get it. The hook runs
real calls through mhl, and its returned fields become `${...}` bindings in the prompt.

```mh
tool Repo {
    diff(): string -> "- old\n+ new"
}

agent Reviewer {
    command: "echo"
    args: ["${prompt}"]

    on before {
        return { diff: Repo.diff() }
    }

    // Runs once on the final response, its parameter.
    // Return a string to replace it, or nothing to pass it through.
    on after(result) {
        return result.trim()
    }
}

test reviewer {
    describe before_fields_reach_the_prompt {
        is_true(Reviewer.run(prompt: "Review: ${diff}").contains("+ new"))
    }
}
```

`on before` takes no parameter and `on after` takes the response. Do not write the older
`before: () -> { ... }` / `after: () -> { ... }` properties: they are deprecated (a lint
warning). Assignments inside them never reach the caller, so the
return value (or a tool, extension or `mem` effect) is the only way out. `after` must
return a string or nothing.

A hook **changes** what goes in or comes out; a guard (below) **decides** whether it may.
Do not refuse a response with `fail(...)` in `on after`: it runs after the retries, the
fallbacks and the cache, so the refused response is already cached and nothing is tried
again (a lint warning). Refuse it in `guard: { output: [...] }`. One call runs in this
order: `on before`, the prompt is built (`on system_prompt` when the call selects skills),
`guard.input`, each attempt and its `guard.output`, then `on after` once on the final
response. A response `on after` rewrites is not checked again.

## Model engine: tools the model calls

When the model must decide which data it needs, give it tools. An agent whose `engine:` is
the name of an `extension model` declaration is answered by that extension (an API, not a
CLI), and `tools:` lists the `tool` methods its model may call: `Tool.method`, or a whole
`Tool` for every method that is not `internal`.

```mh
extension model Claude from "mhl.model.anthropic" {
    api_key: env("ANTHROPIC_API_KEY")
    model: "claude-opus-5-5"
}

tool Repo {
    /// Reads a file of the repository.
    read_file(path: path): string -> fs.read(path)

    /// Lists the files under a directory, sorted.
    list(path: path = "."): path[] -> dir.list(path)

    internal token(): string -> env("REPO_TOKEN")
}

agent Reviewer {
    engine: Claude
    tools: [Repo]               // read_file and list; never the internal one
    timeout: 5m                 // the whole call, tools included
    retry: { max_attempts: 2 }
}

workflow Review {
    step Ask {
        log(Reviewer.run(prompt: "Review the error handling of src/main.go"))
    }
}
```

- Install the engine first: `mhl extension install mhl.model.anthropic`. For OpenAI or
  Gemini models, `mhl.model.openai` (`api_key: env("OPENAI_API_KEY")`) and
  `mhl.model.google` (`api_key: env("GEMINI_API_KEY")`) are the same engine with the same
  properties; they have no default `model`, so name one.
- The model sees `Repo-read_file`, described by the method's `///` doc, with its
  parameters as the input schema. Write that doc for the model: say what the tool returns.
- A failing tool, a wrong argument type, an unknown tool: each goes back to the model as an
  error it can react to. The call fails only on the API's own errors, a timeout, or too many
  turns.
- Tool results are redacted before the model sees them. A tool may not `pause`, `break` or
  `goto`.
- `command`, `args`, `stdin`, `cwd`, `env`, `sandbox`, `log`, `kill_grace`, `endpoint` and
  `temperature` do not apply to a model engine: the model and its settings are the
  declaration's. `tools:` on a `cli/*` agent is an error: the CLI runs its own tools.
- Prefer a `before` hook when the data is known up front: it costs no model turn.

## Guardrails

Check what goes to the model and what comes back with `guard`, not with an instruction
in the prompt. `input` checks read the prompt once, before anything starts. `output`
checks read every response, cached ones included. A check takes the text and returns
`true`, `false` or `{ok, reason}`.

Write each check as a method of a `tool` and list it by name: `Policy.no_secrets`. A
refusal, the `guard` event and the trace then name the check, the method can say why with
`{ok: false, reason}`, a test can call it on its own, and every agent that needs the rule
lists the same one. Do not write the check inline as `(text) -> ...`: it works, but it is
reported only by its position (`#1`) and cannot be tested or reused.

```mh
tool Policy {
    no_password(text: string): bool -> !text.contains("password")

    no_secrets(text: string) -> {
        if (text.contains("sk-")) {
            return { ok: false, reason: "quotes an API key" }
        }
        return true
    }
}

agent Writer {
    command: "echo"
    guard: {
        input: [Policy.no_password]
        output: [Policy.no_secrets]
    }
    retry: { max_attempts: 2, delay: 10ms, retry_on: ["guardrail"] }
}

test writer_guard {
    describe a_check_is_tested_on_its_own {
        is_false(Policy.no_password("my password is hunter2"))
        is_true(Policy.no_password("hello"))
    }


    describe a_refused_response_fails_the_call {
        var message = ""
        try {
            Writer.run(prompt: "use sk-123")
        } catch (e) {
            message = e
        }
        is_true(message.contains("output guard Policy.no_secrets refused: quotes an API key"))
    }
}
```

- An input refusal fails the call at once: no attempt, no retry, no fallback.
- An output refusal fails that attempt. `retry_on: ["guardrail"]` asks again, then each
  `fallback` is tried, and its answer passes through the same guard. A refused response
  is never cached.
- A check that raises or returns anything else fails the call, with no retry and no
  fallback. Keep checks deterministic and cheap.
- An uncaught refusal fails the step with reason `guardrail` (`stop_failure`,
  `--format json` `kind`).

## Prompts

Declare a `prompt` for any text you reuse or test. It is a typed template, so a missing
or unknown argument fails instead of rendering a broken prompt.

```mh
prompt Role() {
    "You are a security reviewer."
}

prompt Review(role: prompt, file: path, lang: string = "en") {
    """
    ${role}
    Review ${file}. Answer in ${lang}.
    """
}

test prompts {
    describe composition {
        var text = Review(role: Role(), file: "auth.go")

        is_true(text.starts_with("You are a security reviewer."))
        is_true(text.contains("Answer in en."))
    }
}
```

- Call with named arguments. Parameter defaults must be strings; an omitted parameter takes
  its default.
- Move long prompts to Markdown: `prompt Review(file: path) from "review.prompt.md"`,
  resolved relative to the declaring file. Write `\${NAME}` for a literal placeholder.
- Keep caller-supplied text clearly delimited as data inside the prompt, separate from the
  instruction.

### Variants per harness or model

When a harness or model wants a different prompting style, give the prompt one `default` arm
and `for "<pattern>"` arms. The agent picks the arm in its own declaration, so call sites stay
the same:

```mh
prompt Review(file: path) {
    default            { "Review ${file} and list the problems." }
    for "claude/*"     { "<task>Review ${file}</task>" }
    for "codex/gpt-5*" { "codex: review ${file}" }
}

agent Claude {
    input model: string = "sonnet"
    command: "sh"
    args: ["-c", "cat"]
    stdin: prompt.target("claude/" + model)
}

agent Codex {
    input model: string = "codex/gpt-5.6"
    command: "sh"
    args: ["-c", "cat"]
    stdin: "${prompt.target(model)}"
}

test variants {
    describe each_agent_picks_its_arm {
        var p = Review(file: "auth.go")
        are_equal(Claude.run(prompt: p), "<task>Review auth.go</task>")
        are_equal(Codex.run(prompt: p), "codex: review auth.go")
        are_equal(Codex.run(prompt: p, model: "ollama/qwen"), "Review auth.go and list the problems.")
    }
}
```

- In an agent's `command`/`args`/`stdin`/`cwd`/`log`/`timeout` expressions, `prompt` is the
  call's prompt. The literal form `"${prompt.target(X)}"` takes an input name or a string
  literal; `"${prompt}"` is always the default.
- Selection: an exact pattern, then the longest prefix ending in `*`, then `default`.
- A rendered prompt is a string carrying its variants through vars and tool parameters.
  Concatenating or otherwise transforming it gives a plain string (the default text). If a
  harness needs a wrapper, build it inside the agent:
  `stdin: Wrap.line(prompt.target(...))`.
- Keep every parameter in the default arm. Two renderings that share a default text but differ
  in an arm make `.target` fail.

## Structured output

`Agent.run` always returns a string. Pair a schema with `json.parse`, then check the
result before trusting it.

```mh
agent Extractor {
    engine: "cli/claude-code"
    command: "claude"
    args: ["-p", "${prompt}", "--output-format", "json", "--json-schema", "${schema}"]
}

tool Parse {
    // Each CLI wraps its answer differently; test this against a captured sample.
    finding(raw: string): any {
        var envelope = {}

        try {
            envelope = json.parse(raw)
        } catch (e) {
            fail("model returned invalid JSON: ${e}")
        }

        var finding = envelope?.structured_output

        if (finding == null) {
            fail("no structured_output in: ${raw}")
        }

        return finding
    }
}

pipeline Extract {
    input text: string

    var finding = null

    step Ask timeout 2m {
        var shape = json.stringify({type: "object", properties: {severity: {type: "string"}}})

        var raw = Extractor.run(prompt: "Extract the finding: ${text}", schema: shape)

        self.finding = Parse.finding(raw)
    }
}

test parse {
    describe unwraps_the_envelope {
        var raw = "{\"structured_output\":{\"severity\":\"high\"}}"

        are_equal(Parse.finding(raw).severity, "high")
    }

    describe rejects_prose {
        var message = ""

        try {
            Parse.finding("Sure! Here is the JSON")
        } catch (e) {
            message = "${e}"
        }

        is_true(message.contains("invalid JSON"))
    }
}
```

For a schema that lives in a file, `schema Finding from "finding.schema.json"` gives
`{content, path}`: pass `Finding.content` to CLIs that take inline JSON
(`claude --json-schema`) and `Finding.path` to those that take a file
(`codex --output-schema`). Lint validates the file, and editing it invalidates checkpoints.

## Routers

A router picks one of several agents. Make the deterministic path do as much as it can,
and add an LLM `decider` only for what is left.

```mh
/// Invoices, charges and refunds
agent Billing {
    command: "echo"
    args: ["billing:", "${prompt}"]
}

/// Account access and technical issues
agent Support {
    command: "echo"
    args: ["support:", "${prompt}"]
}

agent Judge {
    command: "sh"
    args: ["-c", "printf Support"]       // a real LLM in production
}

router Frontdesk {
    agents: [Billing, Support]
    on select(prompt) {
        if (prompt.contains("invoice")) {
            return nameof(Billing)
        }

        return null          // null cascades to the decider
    }

    decider: Judge
}

test frontdesk {
    describe keyword_skips_the_llm {
        are_equal(Frontdesk.select(prompt: "my invoice"), "Billing")
        are_equal(Frontdesk.run(prompt: "my invoice"), "billing: my invoice")
    }

    describe unknown_prompt_reaches_the_decider {
        are_equal(Frontdesk.run(prompt: "cannot log in"), "support: cannot log in")
    }
}
```

Return `nameof(Billing)`, not `"Billing"`, so lint catches a typo. `.select()` runs only
the hook and never the agent. The `///` lines above an agent are its description and feed the decider,
so write them for that reader. Do not write the older `description: "..."` property: it
is deprecated (a lint warning). A router without `decider` needs an exhaustive `select`.

- Call a router like an agent: `Frontdesk.run(...)` takes `prompt`, `schema`, `skills`,
  `timeout` and the inputs all its agents declare, and can be spawned
  (`spawn replies = Frontdesk.run(prompt: m) for m in messages`). Do not write
  `.delegate(...)`, its older name: it is deprecated (a lint warning).
- To route on data, not on wording, take the call too: `on select(prompt, call) { ... }`.
  `call.inputs.<name>` is the value the call passed for that input (`null` when it passed
  none), `call.schema` the schema text or `null`, `call.skills` the selected skill names.
- `agents:` may list another router: it decides in turn on the same prompt. Give that
  router a `///` description for the outer decider. Routers must not lead back to each other.
- A router may be an agent's `fallback` entry: the leg is the agent it picks for the
  failed call.
- The decider is called like `Judge.run(...)`: its `before`/`after`, `guard`, `retry`,
  `cache` and `fallback` apply to the decision call.
- To know who answers without running it, call `Frontdesk.decide(prompt: ...)`: it returns
  `{agent, by}`, `by` being `"select"` or `"decider"`. `.select()` only knows the hook's
  answer and is `null` when the decider would choose. A decider is a model call, repeated by
  the `.run()` that follows unless the decider declares `cache:`.
- Each decision is a `router` event in `--format jsonl` (`step`, `router`, `agent`, `by`)
  and an `mhl.router` span.
- Write the hook as `on select(prompt) { ... }`. `select: (prompt) -> { ... }` is the
  deprecated spelling: lint warns.

## Skills

A `skill` is a Markdown instruction package with `name` and `description` frontmatter
(flat keys only). It is never executed.

```mh-fragment
skill CodeReview from "./skills/code-review/SKILL.md"

agent Reviewer {
    command: "claude"
    args: ["-p", "${prompt}"]
    skills: [CodeReview]                 // allow-list
    on system_prompt(skills, prompt) {
        var text = ""

        for (var s in skills) {
            text += "## ${s.frontmatter.name}\n${s.content}\n\n"
        }

        return text + prompt
    }
}

// In a step:
Reviewer.run(skills: [CodeReview], prompt: "Review this diff.")
```

`on system_prompt(skills, prompt)` is the only path from a selected skill to the request, and it runs only
when the call passes `skills:`. There is no `${skills}` placeholder.

## Security

Keep secrets out of `args`, `stdin` and prompts; let the agent CLI read its own
environment. `env("KEY")` inside `command`/`args` fails closed when unset or blank and is redacted;
`env("KEY", "default")` opts out of both, so reserve it for non-secrets.

# Changelog

All notable changes to **mhl** (the Meta-Harness Language and its `mhl` CLI) are
recorded here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/);
versioning is [semantic](https://semver.org/), with prerelease suffixes while a
release is being stabilized.

Per-tag release notes are also generated automatically on the
[GitHub Releases](https://github.com/mh-language/mhl-core-runtime/releases) page.

## Unreleased

## 3.19.0 — 2027-01-02

### Added

- An agent's hooks are written as event handlers, like a workflow's and a router's:
  `on before { ... }`, `on system_prompt(skills, prompt) { ... }` and
  `on after(result) { ... }`. `on after` takes the response as its parameter, under the name
  you give it; written without one, the response is still bound as `result`. They work in an
  inline agent too. `mhl lint` refuses an event an agent does not have, an event handled
  twice and a parameter list the event does not take.

- The `///` lines above an `agent` or a `router` are its description, as they are a
  workflow's: what a router's decider reads about it.

- `mhl lint --fix` rewrites deprecated spellings into the current ones, in place: a hook
  written as a property into its `on <event>` handler (a workflow's, a router's `select`, an
  agent's), `description: "..."` into `///` lines, `Router.delegate(...)` into
  `Router.run(...)`, a wait's `timeout:` and `on_error: "collect"` into the clauses, and the
  ignored `checkpoint:` block away. Only the rewritten text changes: comments and layout
  stay. `--fix --dry-run` lists the rewrites and writes nothing. A file whose result would
  not parse, or would have an error it did not have, is left as it was, and a spelling that
  cannot be rewritten word for word is reported and left. `repeat:`, `context:` and
  `spawn: { max_concurrency }` are never rewritten. A workflow whose definition the rewrite
  changes (a moved description, a removed `checkpoint:`, a call rewritten inside a step) is named: a run
  of it stopped before the rewrite resumes only with `--resume --force`.
- `mhl lint` reports four mistakes that showed only when the program ran, or never:
  `continue`, which mhl does not have (an error); a `break` inside a `for` or `while`, which
  ends the whole run and not the loop (a warning); a tool method called with a named
  argument that is not the parameter at its position, since tool methods bind by position
  (an error); and an agent's `after` hook that refuses the response with `fail(...)`, after
  the retries, the fallbacks and the cache, where `guard: { output: [...] }` refuses it
  before it is accepted (a warning).

### Deprecated

- The `description: "..."` property of an agent and of a router: write the `///` lines above
  the declaration. It still works, `mhl lint` warns, and it is the one read while a
  declaration has both.
- The assertion `not_equal(a, b)` and the native operation `fs.list(dir)`: each is another
  name of one that stays, `are_not_equal(a, b)` and `dir.list(dir)`. Both still work,
  `mhl lint` warns, and `mhl lint --fix` rewrites them.
- The property spelling of an agent's hooks, `before: () -> { ... }`,
  `after: () -> { ... }` and `system_prompt: (skills, prompt) -> ...`. It still works, and
  `mhl lint` warns with the handler to write instead.
- `Router.delegate(...)`, the older name of `Router.run(...)`. It still works, and
  `mhl lint` now warns.

### Fixed

- The warning for a router's `select: (prompt) -> ...` property named the new spelling,
  `on select(prompt) { ... }`, as the deprecated one.

## 3.18.0 — 2026-12-31

### Changed

- `mhl extension install` installs the official packages of `packages-v1.8.0`:
  `mhl.browser.playwright` 0.2.0. It is a new package of a new kind, `browser`: a workflow, or a
  model through its tools, drives a Chrome or Edge that stays open between steps, on the hosts
  the declaration's `allowed_hosts` allows, with a saved login if the application asks for one.
  `mhl extension install mhl.browser.playwright` installs it, and an `extension browser`
  declaration with no package installed is told to. It needs Node 20 or newer and the browser
  on the machine. The other packages keep their versions.

## 3.17.1 — 2026-12-30

### Fixed

- `mhl extension install` and `mhl extension bundle` keep a package's license and notice files
  (`LICENSE*`, `COPYING*`, `NOTICE*`, `THIRD_PARTY_NOTICES*`) beside its binary. They were left
  out for a package with one binary per platform, which every official one is.
- `mhl extension install` installs the official packages of `packages-v1.7.1`, which carry their
  licenses and those of their dependencies. `mhl.otel` and `mhl.model.google` move to
  OpenTelemetry 1.48.0, which fixes medium-severity vulnerabilities. Every package has a new
  version: `mhl.a2a` 1.2.1, `mhl.data.postgres` 1.0.3, `mhl.data.redis` 1.0.2,
  `mhl.data.sqlite` 1.0.2, `mhl.mail.smtp` 0.1.1, `mhl.mcp` 1.1.2, `mhl.model.anthropic` 0.1.1,
  `mhl.model.google` 0.2.1, `mhl.model.openai` 0.2.1, `mhl.otel` 0.1.2,
  `mhl.rag.sqlite-vec` 0.1.1, `mhl.state.postgres` 1.0.3, `mhl.state.redis` 1.0.2 and
  `mhl.state.sqlite` 1.0.2.

## 3.17.0 — 2026-12-30

### Added

- **`mhl serve a2a` runs under an orchestrator.** `GET /healthz`, `/readyz` and `/metrics`
  answer without the token, as under `mhl serve mcp --http`. `--drain-timeout`
  (`MHL_SERVE_DRAIN_TIMEOUT`) lets running tasks finish on SIGTERM while new ones are refused.
- **`mhl serve a2a --public-url`** (`MHL_SERVE_PUBLIC_URL`) sets the URL the Agent Card
  advertises. Without it a server on `0.0.0.0` advertised `http://[::]:8710/`, which no client
  can reach; it now warns at startup.

- **A container image, `ghcr.io/mh-language/mhl`,** for linux/amd64 and linux/arm64, published
  with each release: `X.Y.Z` holds the runtime, `X.Y.Z-full` adds every official extension
  package. It serves `/workflows` over MCP on 8711, or over A2A on 8710.

### Changed

- `mhl serve` skips hidden subdirectories of the served directory, as `mhl pack` does. A `.mh`
  file inside one is no longer published on its own; importing it still works.

### Fixed

- `mhl serve` starts on a directory mounted from a Kubernetes ConfigMap. It found each file
  twice, through the link and in the hidden directory it points into, and stopped with
  `"X" declared in more than one file`.
- `mhl serve a2a` stops its running tasks on SIGTERM and waits for them to unwind. It exited at
  once and left their subprocesses running.
- With `--principal-header`, `tasks/get` and `tasks/cancel` answer only the principal that sent
  the task. Any caller holding the shared token and the task's id could read or cancel it.

## 3.16.0 — 2026-12-28

### Changed

- `mhl extension install` installs the official packages of `packages-v1.7.0`: `mhl.mail.smtp`
  0.1.0. It is a new package of a new kind, `mail`: `send(to, subject, text, ...)` sends e-mail
  through an SMTP server, to the recipients the declaration's `allowed_recipients` allows.
  `mhl extension install mhl.mail.smtp` installs it, and an `extension mail` declaration with
  no package installed is told to.

## 3.15.0 — 2026-12-27

### Added

- **A number rounds: `n.floor()`, `n.ceil()`, `n.trunc()`, `n.round()`.** The whole number at
  or below, at or above, toward zero (the fraction dropped: `(-2.7).trunc()` is `-2`) and
  nearest (a half goes away from zero: `2.5.round()` is `3`, `(-2.5).round()` is `-3`). `n.round(2)` keeps that many decimal places instead, from 0 to 15. A number had no
  methods of its own, so a division could not be made whole.

- **Four types for strings that say what they hold: `path`, `url`, `datetime` and `date`.**
  `input dir: path`, `fetch(site: url): string`, `type Booking = { day: date, starts_at:
  datetime }`. All are strings: a `string` is accepted where one is declared and the reverse,
  and every string method works. Three are checked where a wrong type would fail (`--input`, a
  tool call, a typed result):
  - `path` is a file or directory path and is never checked, since an output path does not
    exist yet.
  - `url` must be absolute, with a scheme and a host: a bare host or a relative reference fails.
  - `datetime` must be RFC 3339 with its offset (`2026-01-31T09:30:00Z`), which is what
    `time.now()`, `time.parse()` and `time.add()` return.
  - `date` must be a calendar day, `2026-01-31`.

  The editor's signatures of `time.*` now say `datetime` where they said `string`.
- **`time.*` reads a calendar day.** `time.add("2026-01-31", 1d)`, `time.format`, `time.diff`,
  `time.compare` and a `time.parse` with no layout take a `date` as that day's midnight, in UTC
  (`time.parse(day, zone: "America/Sao_Paulo")`: that zone's midnight). They raised before. The
  result is still a `datetime`.

  What they add is for callers: an input schema says `"format"`: `"path"`, `"uri"`,
  `"date-time"` or `"date"`, and `--dry-run` and `mhl graph` name the type, so a form can offer
  a file picker or a calendar, or check the value. The skills now ask for them in place of
  `string`, and the `mhl new` templates use `path`. A program that declared its own `type` alias
  under one of the four names must rename it: they are now builtin.

- **A skill to read first, `mhl-guidelines`.** It says which `mhl-*` skill covers each part of a
  task and gathers their good-practice checklists in one short file: language traps, style,
  workflows, agents, tools, testing and serving, plus what to confirm before a change is done.
  `mhl init` writes it with the others, and the `AGENTS.md` it creates points at it first.

- **`mhl extension list --format json`.** The list as JSON, for an editor or a script: each
  installed or bundled extension with the kinds it serves, their properties and methods, and
  every package of the official list with its kinds, a one-sentence summary and whether the
  project has it. The text form is unchanged.
- **A `tools/call` over stdio reports its steps.** A request that carries the standard
  `_meta.progressToken` gets one `notifications/progress` as each step starts and one as it
  ends, before the response: `message` says it for a person, `_meta["mhl.run"]` for a program
  (`step_start`; `step_end` with `status`, `target`, `ms`; `stage` when the step is in one).
  Without a token nothing changes. An HTTP `tools/call` answers with one JSON body and reports
  no steps: `run/start` and `run/status` follow a run there.

### Changed

- **`int` is a whole number.** `int` and `integer` were other spellings of `number`, so `input
  count: int` took `2.5`. An `int` is now a number checked to have no fraction: `2.5` fails where
  a wrong type would (`--input`, a tool call, a typed result), and callers see `"type":
  "integer"` in the input schema, so a form steps it by one. It is still a number everywhere
  else: a `number` is accepted where an `int` is declared and the reverse, and arithmetic is
  unchanged (`7 / 2` is `3.5`; `(7 / 2).floor()` is the `int` `3`). Messages, `--dry-run` and
  `mhl graph` now say `int` where they said `number` for such a declaration. `float` still
  spells `number`. **A program that declared `int` for a value with a fraction must declare
  `number`.**

- **The style skill makes the multi-file layout the default.** `mhl-style` used to let "a program
  that fits in a screen or two" stay in one file, and agents put every workflow in one file. One
  file is now the exception (under about 80 lines with at most one tool, or when asked): the
  files are decided before the first line is written, and `mhl-guidelines` shows the layout.
- **The skills say where an `extension` or a `memory` goes.** `mhl-style` and `mhl-guidelines`
  gave every declaration a file but these: one that a single tool uses is declared in that
  tool's file under `tools/`, one that several files use in `extensions.mh`, exported.

### Fixed

- **The `mhl-style` skill's frontmatter was not valid YAML** (a `: ` inside its description), so
  a strict loader rejected the skill. `skills/check.sh` now fails on such a value.

## 3.14.0 — 2026-12-25

### Added

- **A router is called like an agent.** `Frontdesk.run(prompt: ...)` picks one of the router's
  agents and runs it with the call's arguments: `prompt`, `schema`, `skills`, `timeout` and the
  inputs all its agents declare. `.delegate(...)` stays as the older name of the same call.
- **`spawn` accepts a router.** `spawn replies = Frontdesk.run(prompt: m) for m in messages` routes
  each call of the fan-out on its own. It used to be refused.
- **A router's select hook is written `on select(prompt) { ... }`,** like a workflow's hooks. It
  may take a second parameter, `on select(prompt, call) { ... }`, holding the rest of the call:
  `call.inputs` (each input the router's agents declare: the value passed, or `null`),
  `call.schema` and `call.skills`. A router can now decide on an input, not only on the prompt's
  text. `Router.select(...)` takes the same arguments as `run`.

- **`Router.decide(prompt: ...)`** makes a router's whole decision without running the agent and
  returns `{agent, by}`: the agent chosen and who chose it, `"select"` or `"decider"`.
  `Router.select(...)` could not say what the decider would pick.
- **A router's decisions are visible.** `mhl run --format jsonl` writes a `router` event per
  decision (`step`, `router`, `agent`, `by`, `ms`), `mhl cron logs` shows it, and a trace has an
  `mhl.router` span (`mhl.router.agent`, `mhl.router.by`) that is the parent of the chosen agent's
  call. Neither holds the prompt.

- **A router can list routers.** An entry of `agents:` may be another router: it is chosen like
  an agent, then decides among its own agents on the same prompt and call. A router takes an
  optional `description`, which the outer decider reads. Routers that lead back to each other are
  a `mhl lint` error, and fail the call at run time.
- **A router can be a fallback.** `fallback: [Backup]` with `Backup` a router runs, as that leg,
  the agent the router picks for the failed call's prompt and inputs.

### Deprecated

- A router's `select: (prompt) -> { ... }` property. It still runs; `mhl lint` warns and names the
  `on select(prompt) { ... }` spelling.

### Fixed

- A `tool` method named `select` or `delegate` could not be called: `Tool.select(...)` was taken
  for a router call, so `mhl lint` reported "router not found" and the run "undefined variable".
  Those names (and `decide`) are a router's only on a declared router.

### Changed

- **A router's decider is called like any agent.** The decision call now goes through the
  decider's `before`/`after` hooks, its `guard` and its `fallback`, and has its own `mhl.agent`
  span; before, only its engine, `retry` and `cache` applied and the rest was skipped silently. A
  decider that declares one of them behaves differently: an `after` hook that returns a string
  replaces the decision text, an output guard can refuse it, a failing decider tries its
  fallbacks. A decider that declares a required `input` now fails the call (nothing fills it).
- The error for a `spawn` whose right-hand side is neither call now reads "must be an
  `<Agent>.run(...)` or `<Router>.run(...)` call".

## 3.13.0 — 2026-12-25

### Added

- **An extension's properties can be set where their values are.** `Server with { url: target.url }`
  on a declared extension builds a client: the declaration with those properties set, evaluated
  once, on which you call the extension's methods (`client.list_tools()`). One declaration can
  serve several servers in the same step. A client is local: it is never checkpointed, and storing
  it in pipeline state, returning it from a tool method or serializing it is an error. The editor
  completes its properties and methods.
- `mhl lint` warns when a property of an `extension` reads a variable of whoever calls it. Such a
  property is evaluated in the scope of each call, so a caller without that variable failed only at
  run time. Programs that rely on it still run.
- **`mhl new <type> [template]` writes a `.mh` file from a template built into the binary.**
  `mhl new agent cli-gemini` writes `agent.mh` in the current directory: a complete, usual
  implementation that passes `mhl lint` as written, with tests that call no model. There are
  templates for `agent` (the Claude Code, Gemini and Codex CLIs, Ollama, and the Claude, OpenAI and
  Gemini APIs), `prompt`, `tool`, `pipeline`, `workflow`, `router`, `memory`, `extension`, `test`
  and `eval`. `mhl new list [type]` shows them all and `mhl new help` the options. Without a
  template the type's default is written, so `mhl new prompt prompts/review.mh` works. `-o <path>`
  names the file or a directory (`-o -` prints the template), and an existing file is kept unless
  `--force` is given. Templates belong to the mhl version that wrote them and change between
  versions; the file's first line names both.

## 3.12.1 — 2026-12-24

### Fixed

- `mhl extension install` installs the official packages of `packages-v1.6.1`: `mhl.mcp` 1.1.1.
  `list_tools()` now returns the whole catalogue of a server that splits it into pages, not just
  the first page, and an HTTP `call` sends the `x-mcp-header` arguments of a tool on any page.

## 3.12.0 — 2026-12-24

### Changed

- `mhl extension install` installs the official packages of `packages-v1.6.0`: `mhl.mcp` 1.1.0.
  It adds `timeout` and `env`, raises the default limit of a call from 30 s to 60 s, and fixes
  calls broken by a notification sent before the response or cut at 5 s.

## 3.11.0 — 2026-12-22

### Changed

- **A run starts faster.** Most of a run's start was spent on the language's own parser.
  Starting the process and loading the benchmark's workflows now take 47–54% less time on Linux
  (for example 5.0 → 2.3 ms for a one-step workflow) and 24–27% less on macOS.
  - The lexer is hand-written instead of nine regular expressions. Those cost time in proportion
    to the square of the file, about a fifth of a parse. A test checks the new lexer against
    the old expressions on every `.mh` file in the repository, and a fuzz target does the same
    on random input.
  - The checks that run after parsing now skip the fields that can hold no node. They were a
    third of a parse.
  - Each grammar is built only when a run first needs it: never for a file read from the parse
    cache (below), and the expression grammar never for a program without `${...}`. A grammar
    used to be built before anything else, whether the run needed it or not.
  - The parser library, participle v2.1.4, is now a patched copy in
    `src/mhl-runtime/third_party/participle`. Building a grammar lexed every field's tag over
    and over, and every alternative the parser tried allocated a context. Each tag is now lexed
    once, and contexts are reused. Building the grammars now takes a third of the time, and a
    parse allocates half as much. Its README lists the changes, and its tests run with the
    runtime's.
  - A run now keeps each installed or bundled extension manifest it parsed. It keeps them in
    the same directory as the verified packages (`mhl/extension-checks`, now also under
    `manifests/`). The next run reuses a manifest while its file and declarations file are
    unchanged. Extension discovery fell from about 0.86 ms to about 0.10 ms per run on Linux,
    for one extension. `MHL_EXTENSION_VERIFY_CACHE=off` turns both records off. `mhl extension
    doctor` and `list` still read every manifest.
- **A run reads a program it already parsed instead of parsing it again.**
  `mhl run`, `test`, `eval`, `serve` and `cron` keep each `.mh` file they parse as a record in
  the user cache directory, under `mhl/parse`. The next run of the same file reads that record.
  - On Linux, loading the benchmark's workflows from their records takes 55–70% less time than
    parsing them. A whole `mhl run` of a workflow with no agents takes 25–34% less than one that
    parses it (for example 2.9 → 2.2 ms).
  - A record is named by hashes of the `mhl` binary, the file's path and its exact content. An
    edit, or another build of `mhl`, uses another record, so a stale one is never read.
  - Each file keeps only its latest record, and a record is removed after 30 days.
  - The first run after an edit writes the record. That costs up to 0.4 ms more for a small file.
  - A record is read only if it belongs to the user and no one else can write to it.
  - `MHL_PARSE_CACHE` names another directory, or `off` turns the cache off. It is always off on
    Windows, where `mhl` cannot check who owns a record.
  - A workflows pack (`serve mcp --workflows-pack`) is never recorded: its programs stay only in
    memory.
- **The definition digest takes a quarter of the time.** Each run computes this digest,
  checks it on `--resume`, and stamps it into every checkpoint. For example, it now takes
  0.28 ms instead of 1.1 ms for a 32-step agent chain. The digest itself is unchanged, so a
  checkpoint written by an earlier version still resumes. A test checks that the new code gives
  the old digest for every workflow in the repository.

### Fixed

- **A character the language does not allow is reported where it is.** The error named line 1,
  column 1, whatever the actual position. It now names the line and column of that character.
- **`html.to_html` gives the same string for the same node.** An element with more than one
  attribute had them written in a different order from one run to the next. They are now
  written in name order, for example `<div class="x y" id="a">`.

## 3.10.0 — 2026-12-21

### Changed

- **A run no longer hashes an unchanged extension package.** Each run used to read the whole
  package of every extension the program declares to check it against the lock: about 6 ms per
  run for `mhl.model.google`, whose package is 14 MB. A run now records what it verified, with
  each file's size, inode and change time, in the user cache directory
  (`mhl/extension-checks`), and the next run skips the hash while every file is the one
  recorded. A write, a `chmod` or a replaced file moves its change time, so a changed package is
  still refused. Restoring the modification time does not hide a change. A package changed less
  than 2 seconds before it was verified is not recorded. `MHL_EXTENSION_VERIFY_CACHE` names
  another directory, or `off` to hash on every run. Windows hashes on every run, and `mhl
  extension doctor` and `list` always hash.

## 3.9.0 — 2026-12-19

### Changed

- **Installed and bundled extensions cost a run less.** A run now hashes only the packages the
  program declares (imports included), still before its first step, instead of every locked or
  bundled one; hashes each once, since the package hash already covers an executable inside the
  package; and streams the files rather than holding them in memory. A changed package is refused
  as before, and no extension process starts unchecked. A changed package that no program declares
  is no longer reported by every run: `mhl extension doctor` and `mhl extension list` check them
  all. `MHL_TELEMETRY` naming a package that does not match its lock now says so, instead of
  reporting it as not installed.

## 3.8.0 — 2026-12-18

### Changed

- `mhl extension install` installs the official packages of `packages-v1.5.0`: `mhl.data.postgres`
  1.0.2, `mhl.model.google` 0.2.0, `mhl.model.openai` 0.2.0, `mhl.otel` 0.1.1,
  `mhl.rag.sqlite-vec` 0.1.0, `mhl.state.postgres` 1.0.2.

### Fixed

- **Concurrent runs of one workflow no longer fail on Windows** with `runtime: committing
  latest pointer: rename ...`. 3.7.0 gave each writer of `<workflow>.latest` its own temp
  file, which was enough on macOS and Linux, but on Windows a rename onto a pointer that
  another writer is replacing at that moment is refused ("Access is denied"). Writers in one
  process now take turns on the pointer, and on Windows a rename refused for a moment
  (`ERROR_ACCESS_DENIED`, or `ERROR_SHARING_VIOLATION` when another process such as a
  scanner holds the file) is tried again for up to about a second.
- **`mhl serve mcp` and `mhl serve a2a` no longer hash the whole program on every run.** The
  definition digest each run stamps into its checkpoints is now computed once per loaded
  workflow. For a large program this was most of a short run's time (a read-only run went
  from about 400 ms to about 40 ms). The digest itself is unchanged, so existing checkpoints
  still resume.

## 3.7.2 — 2026-12-12

### Fixed

- **`run/start` with durable intake always replies `pending`.** With an `extension state`
  that has the `cas` capability, `run/start` records the run and leaves it to the claim loop.
  It woke the loop before building its reply, so a short run could already be `working` or
  `completed` in it. The reply is now the run as accepted, and `run/status` shows its
  progress. This also ends an intermittent `Test (race)` failure on CI
  (`TestDurableIntakeClaimLoopRunsPendingRun`).

## 3.7.1 — 2026-12-11

### Security

- Built with **Go 1.26.12** and `golang.org/x/net` **v0.64.0**, which fix GO-2026-7049,
  GO-2026-7051 and GO-2026-7052 in `net/http` (the last two in `golang.org/x/net` too).
  `govulncheck` found all three reachable from the 3.7.0 runtime; it finds none now.

## 3.7.0 — 2026-12-10

### Added

- **`mhl cron`: schedule workflows on this machine.** `mhl cron add "0 5 * * *" daily.mh
  --workflow Daily --input days=7` validates the job the way `mhl run --dry-run` does, prints
  the expression in words with its next three runs (`"* * * 5 *"` is every minute of May, and
  says so), records it under `~/.mhl/cron/<id>/` and installs one system entry, `mhl cron tick`,
  every minute: a `# mhl-cron` line in the user's crontab on Linux, the launchd agent
  `io.github.mh-language.mhl.cron` on macOS (not Windows yet). The tick starts each due job,
  detached. A run enters the directory the job was added from and restores the `PATH` of the
  add, so that directory's `.env` (or `--env-file`), extension lock and relative paths resolve
  as in the terminal; its state goes to the job's own `state/` (`--state-dir` to change it).
  `add` refuses a workflow that can `pause` for a human and a broken project extension, and
  warns on an every-minute expression or an input named like a secret (inputs are stored in
  plain text). A run still going makes the next firing `skipped`; occurrences missed while the
  machine was off run once when it is back (`--catch-up skip` drops them); a workflow edited
  since the add runs flagged `changed` (`--pin` refuses it). Each firing is a `--format jsonl`
  file (`mhl cron logs <id>`, with the `--resume` command for a failed run); `mhl cron list`
  shows the next and last run of each job and warns when the scheduler stopped ticking; `mhl
  cron run <id>` runs a job now and `mhl cron remove <id>` deletes it (the last one removes the
  system entry). Design: `docs/MHL-CRON.md`.
- **`limits` declarations: operational limits that can come from the environment.** A
  `limits Polling { iterations: env("MAX_CHECKS", 5)  timeouts: { default: env("CHECK_TIMEOUT",
  30s), deploy: 5m } }` declaration holds a workflow's iteration ceiling and named timeouts, each
  a literal or `env("NAME", default)`. A pipeline/workflow applies it with a `limits Polling`
  header clause (after `max`): `iterations` caps a `loop` declaration, `timeouts.default` every
  step without a timeout of its own (a `parallel` group's branches included, not its barrier).
  A step or `parallel` group names one entry with `timeout Polling.timeouts.deploy`. The
  environment is read once per run (and per `--resume`), only for the values a workflow uses;
  a variable that is set but not a positive number/duration fails the run before any step
  runs. `mhl run --dry-run` lists each value and where it came from. It is an alternative:
  `max N` and `timeout <dur>` are unchanged and win over the policy wherever both are written
  (`mhl lint` warns when `max N` and a policy both set the ceiling). Programs that do not use
  it keep their definition digest, so their checkpoints still resume. Policies are exported
  and imported like any declaration; `mhl graph` projects the clause (`limits`) and a
  reference's text and span (`timeout`, `timeoutSpan`); the LSP completes and hovers them.

## 3.6.0 — 2026-12-10

### Added

- **The `mhl-style` skill, a style guide for `.mh` code.** It sets the naming (PascalCase
  declarations, snake_case methods, variables and inputs, CONSTANT_CASE constants, kebab-case
  files), isolates workflows from the tools they call (one concern per file: workflows,
  `tools/`, agents and prompts, shared types), keeps methods, steps and lambdas small, and
  covers spacing, declaration order, literals and comments, with a checklist. `mhl init`
  writes it into `.mhl/skills` with the others, and its `AGENTS.md` tells an agent to read it
  with `mhl-language`. The code layout conventions moved there from `mhl-language`.

## 3.5.1 — 2026-12-08

### Fixed

- **A resume no longer re-runs the finished branches of a `parallel` group.** When one branch
  failed, timed out, was cancelled or paused after its siblings had finished, `mhl run --resume`
  (and `run/resume`) ran the whole group again, repeating each finished branch's agent calls
  and other effects. The checkpoint now keeps each finished branch's writes under `parallel`,
  with secrets redacted as in the run's variables. The resume runs only the branches that had
  not finished, restores the others and merges them all as before. The restored branches are
  listed in `skipped`, not `executed`, and the group's own vars are not evaluated again. After
  a failed `merge`, only the merge runs again. A process that died mid-group still re-runs the
  whole group, and `--resume --from` a stage still redoes all of it. A checkpoint written by an
  older mhl resumes as before.

## 3.5.0 — 2026-12-08

### Changed

- `mhl extension install` installs the official packages of `packages-v1.4.0`: `mhl.model.anthropic`
  0.1.0, `mhl.model.google` 0.1.0, `mhl.model.openai` 0.1.0, `mhl.otel` 0.1.0.

## 3.4.0 — 2026-12-08

### Added

- **Model engines: an agent whose model calls your tools.** `engine: Claude`, a bare name
  instead of a `"cli/..."` string, makes an extension of the new `model` kind answer the
  agent (`extension model Claude from "mhl.model.anthropic" { api_key: env("ANTHROPIC_API_KEY") }`).
  The new agent property `tools: [Repo.read_file, Search]` lists the `tool` methods its
  model may call, or whole tools for every method that is not `internal`. The extension runs
  the model's tool loop. mhl runs each tool the model asks for, through the new extension →
  host request `tool.call`: in the agent's scope, its arguments checked against the
  method's parameter types, one at a time, under an `mhl.tool` span. The model sees each
  tool as `Tool-method`, described by the method's `///` doc, now read for tool methods.
  A failing tool, a wrong argument or an unknown tool goes back to the model as an error it
  reads, and the call goes on. Tool results and errors are redacted first. `timeout`,
  `retry`, `fallback`, `cache` (whose key adds the extension's settings and the tool
  names), `rate_limit`, `guard` and the hooks apply as to any agent. A model agent refuses
  the properties of a process or an Ollama request (`command`, `args`, `cwd`, `env`,
  `sandbox`, `temperature`, …), and `tools:` on any other agent is an error, in `mhl lint`
  and at run time. The usage the extension reports is on the attempt's span
  (`mhl.agent.input_tokens`, `mhl.agent.output_tokens`, `mhl.agent.turns`). The engines are
  the official packages `mhl.model.anthropic` (Claude), `mhl.model.openai` (the OpenAI
  Responses API) and `mhl.model.google` (the Gemini API), released with the packages.

- **Per-call sandbox: `sandbox: { image, network, read_only, credentials }`.** A `cli/*` agent property
  and a `cmd.exec`/`cmd.exec_all` argument that runs the process in a fresh container
  (Docker, Podman, or `MHL_SANDBOX_RUNTIME`) instead of on the host. Its working directory
  is the only host path the container sees, mounted at `/work`. The container gets only
  what `env:` sets, has no network unless `network: true`, and runs as your uid:gid with
  every capability dropped. `read_only: true` mounts the directory read-only. `timeout`,
  `kill_grace` and a cancel reach the process inside, and the container is removed
  afterwards. Without a container runtime the call fails before anything runs, and never
  falls back to the host. `credentials: ["~/.codex"]` mounts paths under your home,
  read-write, at the same place under the container's `HOME`: a CLI's login, which it can
  refresh in place. A missing path, `~` itself or a `..` is refused. `mhl lint` checks a
  literal `sandbox:`.

- **Evals: `eval` and `mhl eval`.** An `eval` declaration scores a workflow over a set of
  cases: `workflow`, `cases` (a JSON Lines file beside it, or an array), `repeat`,
  `concurrency`, `score` (named scorers, each a `(case, run)` lambda or a `Tool.method`,
  returning a number from 0 to 1 or `true`/`false`) and `threshold`. Each case runs as a
  test's `Name.run(inputs:, decisions:)` would, and its run gains `ms`. A scorer that raises
  or returns anything else scores 0, and the error is reported. `mhl eval <file|dir>`
  reports each scorer's mean, min, max and variation across repeats. It fails when a mean
  is below its threshold, or more than `--tolerance` below the `--baseline` report. `-o`
  writes that report as JSON. Agents skip their `cache:` unless `--cache` is given.
  `--repeat`, `--concurrency` and `--eval` override the declaration. `mhl run`, `mhl test`
  and the servers ignore evals, and an eval does not change a pipeline's checkpoint
  digest. With tracing on, each eval is an `mhl.eval` span with one `mhl.eval.run` per run.

- **Guardrails on agent calls.** An agent's `guard: { input: [...], output: [...] }` lists
  checks its calls must pass. A check is a one-parameter lambda or a `Tool.method` that
  takes the text. It returns `true`, `false` or `{ok, reason}`. `input` checks read the
  final prompt once, before anything starts, and a refusal fails the call with no attempt,
  retry or fallback. `output` checks read every response, cached ones included. A refusal
  fails that attempt: `retry_on: ["guardrail"]` asks again, then the fallbacks answer,
  through the same guard. A refused response is never cached. A check that raises or
  returns anything else fails the call, with no retry and no fallback. A step a guard stops
  fails with the new reason `guardrail`. `stop_failure` sees it as its `reason`, and
  `--format json` and MCP `tools/call` report it as `kind: "guardrail"` with
  `guard: {agent, phase, check}`. Each check emits a `guard` event in `--format jsonl` and an
  `mhl.guard` span, which records neither the text nor the reason. `mhl lint` checks the
  shape and each `Tool.method` reference, and the LSP completes `guard`.

- **Tracing, with any backend.** `mhl run`, `mhl serve mcp` and `mhl serve a2a` record a span
  per run, step, agent call and attempt, `cmd`/`git`/`http` operation and extension call, with
  the workflow, step status, `goto` target, fallback and cache hit as attributes. Spans record
  no prompts, responses or argument values, and error messages are redacted. The runtime knows
  no tracing backend: it hands the spans in batches to the extension `MHL_TELEMETRY` names, of
  the new `telemetry` kind. The official `mhl.otel` package sends them over OpenTelemetry OTLP
  (`MHL_TELEMETRY=mhl.otel` plus the standard `OTEL_*` variables). A run joins its caller's
  trace from a W3C `traceparent` header (`tools/call`, `run/start`, `run/resume`, A2A
  `message/send`) or the `TRACEPARENT` variable (`mhl run`). `cli/*` agents and
  `cmd.exec`/`cmd.exec_all` processes receive `TRACEPARENT` for their span, and the caller's
  unchanged when nothing is recorded. A missing or failing extension never fails a run, and
  mhl waits at most 5 seconds on exit for queued spans. The runtime gains no dependency.
- **A container recipe for `mhl serve`.** `deploy/container` runs `mhl serve mcp --http` with
  Docker Compose as an unprivileged user, with no capabilities and a read-only image and
  workflow directory. It writes only to a `/work` volume (the working directory) and a
  `/state` volume (`--state-dir`). Its network has no route out: requests leave through a
  proxy that allows only the hosts in `egress-allow.txt`, which starts empty. `MHL_EXTENSIONS`
  bundles official packages into the image and `MHL_APT_PACKAGES` adds Debian packages.
  `deploy/container/check.sh` checks each limit against a running stack, locally: CI runs no
  Docker. The runtime is unchanged.

### Fixed

- **A step's `timeout` and a run's cancel now reach work inside a `tool` method or a lambda.**
  A `cmd`, `git` or `http` call, an agent call or an extension call made from a tool method,
  an agent's `before`/`after` hook or a lambda (`xs.filter((x) -> ...)`) ran under no
  deadline, so the step waited for it to finish instead of failing at its `timeout` or on
  cancel. Its spans also started a new trace instead of joining the step's.

## 3.3.1 — 2026-12-07

### Fixed

- **`mhl serve a2a` no longer discards a task's output.** Whatever a served skill wrote with
  `log()` or `log.*` appeared nowhere, so a container's logs showed only the server's startup
  line. Those lines, with the run's `session:`/`step:` lines, now go to the server's stdout,
  redacted as under `mhl run`. Each starts with the skill and the A2A task id, so the lines of
  concurrent tasks can be told apart: `[Echo task=858a24eac63bb2098679aaa8881fa406] via-log one`.
  `mhl serve mcp` is unchanged: it already wrote them to stderr.

## 3.3.0 — 2026-12-07

### Added

- **`env("KEY", sensitive: false)` keeps a required value readable.** In an extension property
  or an agent's `command`/`args`/`env`/`cwd`/`log`, an `env()` without a default is required:
  it fails closed when unset or blank. Its value used to be masked whatever it held, so
  `url: env("RAVEN_URL")` made every error read `Post "[REDACTED]"`, and any later output
  containing the url was masked too.
  - With `sensitive: false` (the literal) the value is still required but masked only by the
    automatic rule, as any `env()` read: `url: env("RAVEN_URL", sensitive: false)` stays
    readable, while `env("API_TOKEN", sensitive: false)` is still masked.
  - A property its package declares sensitive, such as the credential `headers` of `mhl.a2a`
    and `mhl.mcp`, is masked whatever the call says.
  - Without the argument nothing changes: the value is masked.

### Changed

- `mhl extension install` installs the official packages of `packages-v1.3.0`: `mhl.a2a` 1.2.0,
  `mhl.state.postgres` 1.0.1, `mhl.state.redis` 1.0.1, `mhl.state.sqlite` 1.0.1.
- **A property an extension does not declare is an error.** It used to be dropped without a
  word: `poll_timout: 5s` (a typo) or `timeout:` on a package version without it did nothing.
  `mhl lint` now reports it at the property, and the run fails before the extension binds:
  `a2a "Raven": unknown property "poll_timout" — the a2a extension declares only url, headers,
  timeout, poll_interval, poll_timeout`. A third-party package whose manifest leaves out a
  property it reads must declare it.

## 3.2.0 — 2026-12-07

### Added

- **`uuid.is_valid(value, version?)`.** Returns `true` when `value` is a string in the canonical
  36-character 8-4-4-4-12 hex form, so input can be checked before it is used as an id.
  - Hex digits match in either case. Braces, a `urn:uuid:` prefix and the 32-digit form without
    hyphens are rejected.
  - With `version:` (1 to 8), the version digit must match and the variant must be RFC 9562's:
    `uuid.is_valid(id, version: 7)`. Without it only the form is checked, so the Nil and Max
    UUIDs pass.
  - A value that is not a string, `null` included, gives `false`. A missing value or a `version`
    outside 1 to 8 raises.
- **`mhl serve a2a` returns a completed task's output as data too.** The `result` artifact keeps
  its JSON text part first and adds a data part, `{kind: "data", data: {...}}`, with the same
  output, redacted the same way. A caller reads the object without parsing text; `mhl.a2a`
  1.1.0 exposes it as the result's `data`.
- **Every official package installs by id.** `mhl extension install mhl.data.sqlite` downloads
  the package from `packages-v1.1.1` and checks its sha256, as `mhl.mcp` and `mhl.a2a` already
  did. The same works for `mhl.data.postgres`, `mhl.data.redis`, `mhl.state.sqlite`,
  `mhl.state.postgres` and `mhl.state.redis`.
  - `mhl.mcp` and `mhl.a2a` now come from that release too, at the same version, 1.0.0.
  - A declaration whose `from` names an official package that is not installed is told how
    to install it. `mhl lint` and the editor warn on the declaration, and a call fails with
    `no extension registered with id "mhl.data.sqlite"; install the official package with
    mhl extension install mhl.data.sqlite`.
- **`mhl extension bundle --only <id>`.** Bundles just the named packages of the pin file.
  Repeat it to name several.

### Changed

- **The `mhl.*` ids are reserved for the official packages.** `mhl extension install` and
  `mhl extension bundle` take such a package from an archive or git URL only when it is the
  archive the official list pins: same `#sha256=`, from any URL. Anything else is refused, so
  a package cannot pass for an official one.
  - `--allow-unofficial`, after the source, lets it through with a warning.
  - A local directory is allowed with a warning, for a development build.
  - The project or bundle lock marks either exception as `"unofficial": true`.
  - Other ids are unaffected.
  - `mhl extension install` now refuses an unknown flag or a second source instead of ignoring
    it.

### Fixed

- **A blank secret no longer masks every space.** `env(name, sensitive: true)` and a credential
  reference used to register a whitespace-only value, so every space in later output became
  `[REDACTED]`, including the error that explained the mistake. The string variables saved in a
  checkpoint were masked the same way, and `--resume` read them back corrupted.
  - A blank value (empty or whitespace only) is never registered. `env(name, sensitive: true)`
    still returns it to the program.
  - `env("NAME")` in an agent's `command`/`args`/`env` or an extension property now fails closed
    on a blank value, as it already did on an unset or empty one:
    `environment variable "NAME" is blank (whitespace only)`.
  - A short value marked sensitive still masks every occurrence of that text. The reference and
    the `mhl-tools` skill now say that this includes the variables a checkpoint saves.

## 3.1.0 — 2026-12-06

### Added

- **Time zones in `time.*`.** `time.format(value, layout, zone: "America/Sao_Paulo")` renders an
  instant as that IANA zone's wall clock, daylight saving included, and
  `time.parse(text, layout, zone: ...)` reads a text without an offset as that zone's wall clock.
  - `time.format("2026-12-03T13:00:00Z", "HH:mm", zone: "America/Sao_Paulo")` is `"10:00"`.
    Without a layout the result is RFC3339 with the zone's offset.
  - The zone database is embedded in `mhl`, so the result is the same on Linux, macOS and
    Windows. Neither the host's tzdata nor `TZ` changes it.
  - An unknown zone raises an error that names it. `""` and `"Local"` are refused.
  - Without `zone:`, both functions work in UTC as before.
- **`on_timeout: "result"` on `cmd.exec` and `cmd.exec_all`.** A command that outlives its
  `timeout:` is still killed with its process tree, but comes back as a result instead of
  raising: `{stdout, stderr, exit_code: -1, timed_out: true}`, with the output it wrote
  before the kill.
  - In `cmd.exec_all` the other commands' results are kept, in input order. Each of them
    carries `timed_out: false`.
  - A run cancel or the step's `timeout` still raises.
  - Without the option, or with `on_timeout: "error"`, a timeout raises as before. Any other
    value raises.
- **A child process's environment can be shaped.** `cmd.exec`, `cmd.exec_all` and a `cli/*`
  agent take `env:`, `env_remove:` and `env_clear:`, so a build or a CLI started by a workflow
  no longer sees every credential mhl holds.
  - `env: {"DOTNET_CLI_HOME": "/tmp"}` sets variables, `env_remove: ["GITHUB_TOKEN"]` drops
    inherited ones (including what `--env-file` loaded), and `env_clear: true` starts from an
    empty environment. They apply in that order: clear, remove, set.
  - The same on Linux, macOS and Windows, with no `env` or shell. Names compare
    case-insensitively on Windows, where `env_clear` still passes `SYSTEMROOT`.
  - On an agent they are properties, evaluated on every call like `cwd:`. An `env("NAME")`
    inside `env:` is a credential reference there, as in `args:`. They join the agent's
    `cache:` key, and an ollama/* agent refuses them.
  - Without them a child inherits mhl's whole environment, as before.
- **`env(name, sensitive: true)` marks a value as a secret.** It is masked as `[REDACTED]`
  in every later output, whatever the variable's name and however short the value, and a
  checkpoint stores `env("NAME")` instead of it, re-read on `--resume`. Use it for a
  credential the automatic rule misses: a name like `DB_SENHA` or `GITHUB_PAT`, or a value
  under 6 characters.
  - The automatic rule is now documented, in the reference's security section and in the
    `mhl-tools` skill: the words a variable's name must contain, the qualifiers `KEY` needs,
    the 6-character minimum and the values ignored. A variable read with
    `env(name, default)` is masked like one read with `env(name)` when it is set; only the
    default is not.
  - `env("KEY", sensitive: true)` in agent `command`/`args`/`env` or an extension property
    fails closed like `env("KEY")`; a default, by position or by name, still opts out.
  - Without `sensitive:` nothing changes. `name` and `default` may be passed by name, as the
    reference shows them: `env("PORT", default: "8080")`. Any other named argument now
    raises: it used to be read by its position, so a misspelt `sensitve: true` became the
    default. Pass those values by position, or as `name:` and `default:`.

### Fixed

- `mhl serve a2a --principal-header` passes the caller's identity to the workflow. A task now
  sees the header's value in `context.principal`, as under `mhl serve mcp --http`; it was
  always `""`. Without the flag, or without the header on the call, it stays `""`, and a call
  without the token is still refused with 401.
- A `time.format` layout keeps Go's zone abbreviation token `MST`. Its `M` was read as the month,
  so `"15:04 MST"` printed `13:00 12ST`.

## 3.0.0 — 2026-12-05

### Removed

- **Breaking: the runtime no longer has built-in MCP and A2A clients.** Only the official
  packages `mhl.mcp` and `mhl.a2a` serve `extension mcp` and `extension a2a` now.
  - To migrate, run this once in each project that declares one, from the project's root. It
    needs the internet:

    ```sh
    mhl extension install mhl.mcp
    mhl extension install mhl.a2a
    ```

  - The packages keep the removed clients' ids, declarations, methods, results and error
    messages. The runtime's MCP and A2A tests pass against them.
  - Without the package, `mhl lint` and the editor warn on the declaration, and a call fails.
    Both messages give the install command.
  - A container that runs `mhl serve` with such a workflow needs the install in its image.
  - The editor completes `mcp` and `a2a` members from the installed package.
  - `mhl serve mcp` and `mhl serve a2a`, which serve your workflows, are unchanged.

### Added

- **Install an official package by its id.** `mhl extension install mhl.mcp` (or
  `mhl.a2a`) installs the version this runtime lists, without pasting its URL.
  - The runtime carries a list of official packages. Each one is pinned to an archive of a
    `packages-v*` release by sha256. `install` downloads that archive and checks it.
  - This release lists `mhl.a2a` and `mhl.mcp` 1.0.0, from `packages-v1.1.0`.
  - A local directory with the id's name is still installed as a directory.
- `mhl extension bundle` downloads nothing when `--out` already holds that pin's bundle for that
  platform, unchanged. It says so instead.

### Fixed

- On Windows, external extensions load. The runtime rejected every one as "executable is not
  executable", because Windows reports no execute permission bits.
- A bundle's `extensions.lock` no longer depends on file permissions. Its package hash covers
  paths and bytes only, so a bundle built on another machine is accepted after Windows, a VSIX
  or a stricter umask changes the bits. A project's lock is unchanged.
- The directory `mhl extension bundle` writes is readable by every user. It was 0700, so
  other users of a bundle extracted as root got none.

### Repository

- `internal/features/mcp`, `internal/features/a2a` and `internal/extbuiltin` are gone. The
  client code lives in `src/mhl-packages/mhl.mcp` and `src/mhl-packages/mhl.a2a`.
- The official list is `src/mhl-runtime/internal/extension/official/extensions.json`,
  embedded in the binary. It replaces `src/mhl-runtime/bundled-extensions.json`. Its `kinds`
  map says which package to suggest for `mcp` and `a2a`. No distribution ships the packages:
  the release archives, the installers, the studio and the VS Code extension carry the runtime
  alone.
- `make test` and `make functional-test` download the listed packages once into
  `dist/official-extensions` and run with them. A bare `go test` skips the MCP and A2A tests
  and says how to get the packages. The gate caches that directory by the list's hash.
  `skills/check.sh` uses it too.
- `make bundle` puts the listed packages beside `dist/mhl`, so a local `dist/mhl` serves
  `mcp` and `a2a` without a project install.

## 2.4.0 — 2026-12-05

### Added

- **Extensions bundled with the runtime.** A distribution can ship extensions in an
  `extensions/` directory next to the `mhl` binary (or `lib/mhl/extensions` beside its
  `bin/`), with an `extensions.lock` pinning each one's executable and package by sha256.
  They load without `mhl extension install`, and the hashes are checked on every run, like a
  project's lock. `MHL_BUNDLED_EXTENSIONS` points elsewhere, and set empty turns bundled
  extensions off. `mhl extension bundle <pin.json> --out <dir> [--target <goos>/<goarch>]`
  builds that directory for one platform from a pin of id → archive URL `#sha256=`. The
  runtime's own pin, `src/mhl-runtime/bundled-extensions.json`, is empty for now:
  this release ships no bundled extensions. A bundled extension gets no notice for the
  `network`/`filesystem`/`subprocess` permissions its manifest declares. The host does not
  enforce those, but a bundled extension ships pinned inside the runtime's own release, like
  the built-ins.
- **Extension providers are ranked by origin.** For a kind, an extension the project locked
  shadows a bundled one, and either shadows a built-in. An extension with the same id as a
  less explicit one replaces it, so a project can pin its own version of a bundled package.
  `from "<id>"` still reaches a shadowed provider. `mhl extension list` and `doctor` show
  each entry's origin. `mhl lint` and the LSP resolve specs with the same precedence.
- **Extension manifests declare property rules the host enforces.** A property may list the
  only strings it accepts (`protocol: string in ["auto", "2026-07-28"]`, or `"values"` in
  JSON). `mhl lint` rejects another literal, and the runtime rejects any other evaluated
  value before the extension is bound. `sensitive` marks a property's value as a credential,
  and `sensitive ["Authorization", "Cookie"]` marks only the values under those keys of an
  object. Those values are registered for redaction before the extension is bound, however
  they were written.
- **`permissions.environment` in an extension manifest** names the host environment
  variables the extension process inherits (`"*"` for all of them). An extension that starts
  other programs needs at least `PATH`. Without it, the process still gets no ambient
  variable.
- **Cancelling a call reaches the extension.** When a run is cancelled or a step times out
  during a call, an extension whose `initialize` result lists the `cancel` capability is sent
  a `$/cancel` notification with that request's id. An extension without the capability is
  sent nothing, as before.
- **Parameter docs in an `extension.mh` manifest.** With one parameter per line, a `///`
  comment on a parameter's line documents that parameter in signature help. The method's own
  comment stays on its first line (`call( /// Invoke a tool.`). Signature help also marks a
  parameter with a default as optional (`context?: string`).

### Changed

- The `mcp` extension's accepted `protocol:` values are now the `mcp` extension's own
  property rule, not a check in the language core. The message is unchanged. A
  `protocol:` written as an expression (`env("MCP_PROTOCOL")`) is no longer a lint error; it
  is checked when the declaration is bound.
- A literal credential in an `mcp` declaration's `headers:` (`Authorization`,
  `Proxy-Authorization`, `Cookie`) is now redacted from output, as it already was for `a2a`.
  Before, `mcp` masked only a value read with `env(...)`.

### Repository

- The VS Code extension moved from `src/vscode-mhl` to `src/mhl-vscode`, matching
  `src/mhl-runtime` and `src/mhl-studio`.
- The official extension packages are back in this repository, under `src/mhl-packages`,
  after a time in `mh-language/mhl-packages`. They are released here on their own
  `packages-vX.Y.Z` tags, outside the language's release gate. Their CI runs no Docker: the
  service-backed integration is a local `make integration`. `mh-language/mhl-packages` is
  gone, and with it the `v1.0.0-beta.1` to `v1.0.0-beta.3` bundles. A project whose lock file
  pins one of them must reinstall the package from a `packages-v*` release.

## 2.3.0 — 2026-12-03

### Added

- **Agent limits and a wait's timeout can come from configuration.** Besides a literal,
  these fields take any expression:
  - `retry.max_attempts` and `retry.delay`;
  - `cache.ttl`;
  - `rate_limit.requests_per_minute` and `rate_limit.concurrency`;
  - a `wait … timeout`.

  For example, `retry: { max_attempts: env("RETRIES", "3") }` or `wait reviews timeout
  env("REVIEW_TIMEOUT", "90s")`. A count takes a number or a string holding one (what
  `env(...)` returns) and must be a positive integer. A duration takes what an agent's
  `timeout:` takes: a duration, a duration string or a number of seconds. A computed value
  that is not valid fails the call and names the field, instead of turning the limit off.
  `retry` and `cache` are evaluated on every call, in the agent's own scope. The rate
  limiter is shared by every call of the agent (across runs under `mhl serve`), so
  `rate_limit` is evaluated once, by the call that builds it. A literal keeps its old
  meaning. A literal of the wrong kind (`max_attempts: "three"`, `wait xs timeout "soon"`)
  is still a `mhl lint` error.

### Fixed

- **A duration too large to hold is an error, not a CPU-dependent value.** A duration
  string or number of seconds past about 292 years (`"99999999999d"`, `"Infs"`,
  `json.parse("1e300")`) was converted anyway. The result depended on the CPU: on arm64 it
  became the maximum duration, so the limit was effectively off, and on amd64 it became a
  negative value. A computed value now fails the call like any other invalid duration.
  This covers an agent's `timeout:`, `retry.delay`, `cache.ttl`, `wait … timeout` and
  the duration arguments of `cmd.*`, `http.*` and `time.*`. A duration literal past the
  range (`timeout 99999999999d`) is now a parse error at its position. Before, the result
  depended on where it was used: a step's `timeout` was dropped, and a `retry.delay`
  passed lint and failed only when the run reached it. Duration strings also accept only the literal's notation with an
  optional sign and decimal fraction (`"-1h"`, `"1.5m"`). Forms such as `"1e3s"`,
  `"0x10s"` or `"1_000s"` are no longer read as durations.
- **A computed `timeout:` on `cmd.exec`, `cmd.exec_all` or `http.*` is applied, no longer
  dropped.** Any `timeout:` value but a duration literal was silently ignored, and nothing
  reported it. `cmd.exec(argv, timeout: env("T", "200ms"))` ran with no limit, and an
  `http.*` call fell back to its 30s default. The argument now takes what an agent's
  `timeout:` takes: a duration literal, a duration string (`"30s"`) or a number of seconds,
  so it can come from `env(...)`. Any other value (`null`, `"soon"`, a negative number) fails
  the call. `time.add` and `time.sleep` read their duration argument the same way.
- **A deprecated `repeat:` / `spawn:` limit that cannot be read is an error, not a missing
  limit.** These blocks are read before the run starts, so a computed value such as
  `repeat: { max_iterations: json.parse(env("N", "3")) }` was dropped silently: the loop ran
  with no ceiling, and `mhl lint` also stopped warning that it had no way to stop. A
  `max_iterations` / `max_concurrency` that is not a positive integer literal, or a block
  that is not an object literal, is now a `mhl lint` error. `mhl run`, `mhl test` and
  `mhl serve` refuse to run the workflow. A literal value works as before.
- **A malformed `spawn` line is a parse error on that line.** A `spawn` whose header did not
  match the grammar parsed silently as several other statements, so the error came later,
  with an unrelated message. Examples are `spawn xs concurrency env("N") = …` (the clause
  takes an integer literal) and a misspelled `concurency`. The errors were `assignment
  target must be a variable…` from lint and `undefined variable "spawn"` from run. Such a
  line now fails to parse with `malformed spawn statement: expected spawn <name>
  [concurrency <N>] = <Agent>.run(...) …`.

## 2.2.0 — 2026-11-29

### Added

- **`mhl init` scaffolds a whole project.** Besides `main.mh`, which now also carries a
  `test` block so `mhl test main.mh` passes right away, it writes `mhlproj.json` with the mhl
  version that created the project (`{"mhl": "X.Y.Z", "skills": "X.Y.Z"}`; a record for now,
  nothing reads it), the mhl agent skills under `.mhl/skills/` (the same `mhl-*` skills this
  repository ships, at the binary's version), an `AGENTS.md` telling an AI agent to read
  them before writing `.mh`, and a `.gitignore` for `.mhl/state/` and `.env`. It still never
  overwrites a file: an existing `main.mh` or `mhlproj.json` stops it before anything is
  written, and any other file that already exists (a `.gitignore`, an `AGENTS.md`) is left
  as it is and reported as skipped, so `mhl init` also works inside an existing repository.

## 2.1.0 — 2026-11-28

### Added

- **Assigning a field: `x.field = value`.** An assignment target can now be a field or an
  element of a variable, at any depth and mixed with indexes: `spec.attempts += 1`,
  `self.spec.attempts += 1`, `base.result.status = "done"`, `cfg.models[0].name = "b"`.
  Before, only `x`, `x[i]` and `self.x` were accepted, so a group of related values had to
  be written back whole (`self.spec = self.spec with { attempts: ... }`) or kept as separate
  variables. Every part of the path but the last must exist, as on a read. A last field the
  object doesn't have is added, like `x["key"] = value`. The write changes only that
  variable, because values never alias. A call, a slice or `?.` in the target is still
  refused, now with the message "assignment target must be a variable or a field or index
  of one". A constant, an input or the typed parameter stays read-only through its fields.
  The `append` statement follows: `self.gen.valid.append(x)` on its own line now means
  `self.gen.valid = self.gen.valid.append(x)`. Before, it did nothing and no error was
  reported. No syntax changed, so existing checkpoints still resume.

### Changed

- **A pipeline name can be declared only once.** An `input`, `const`, `var` or `mem` name
  declared a second time in the same workflow, including in another `partial` fragment, is
  now a `mhl lint` error, and `mhl run` refuses to start the workflow. Before, both
  declarations were accepted and one silently replaced the other: two `var status` in two
  fragments ended with whichever fragment came last in import order, and a `var n` next to
  an `input n` overwrote the input's default. The finding points at the second declaration
  and names the first: `var "status" is declared twice (first at main.mh:7)`. Rename one of
  the two, or delete the extra declaration.
- `mhl lint` no longer reports an undefined name twice, once on line 0, in an assignment
  like `ghost.x = 1`.

## 2.0.0 — 2026-11-27

### Added

- **Lifecycle hooks as event handlers: `on <event>(param) { ... }`.** A pipeline/workflow
  hook is now written `on step_end(step) { ... }`. The parameter is optional:
  `on session_end { log("done") }`. The five events are unchanged (`session_start`,
  `session_end`, `step_start`, `step_end`, `stop_failure`), and so is what each one
  receives and does. `mhl lint` reports `on` with something that isn't an event (a typo,
  `on description`), more than one parameter, and an event handled twice. Before, two
  handlers of one event were accepted and only the last one ran. In the editor, the
  workflow body offers an `on <event>` snippet for each hook, and `session.`, `step.` and
  `failure.` complete inside it as before.
- **A workflow's description is the `///` lines right above it.** The same doc comment
  that already documents an `input` now describes a `pipeline`, `workflow` or workflow
  alias: `mhl serve` publishes it as the MCP tool / A2A skill description, and `mhl graph`
  (`description`, plus `docSpan` for the lines), the `mhl://workflow` manifest and the
  editor's hover show it. An empty `///` line starts a new paragraph, kept as a blank line
  in the published text. The block must touch the declaration (above `export`/`internal`/
  `partial`/`loop` too): a blank line or a plain `//` line detaches it. It is not part of
  the definition, so editing it never makes `--resume` refuse a checkpoint. `mhl lint`
  reports a declaration described both ways and a `partial` workflow described above more
  than one fragment. An alias without its own `///` keeps publishing its target's
  description. The editor's hover no longer shows a stray `/` for a `///` comment above
  any declaration.
- **`mhl run --state-dir <path>`.** It keeps the run's state (checkpoints, sessions)
  under `<path>/.mhl/state` instead of `./.mhl/state`, like `mhl serve --state-dir`.
  Checkpointing stays on; resume that run with the same `--state-dir`. It is the way to
  run something without leaving a resume point in the working directory, now that
  `checkpoint: { enabled: false }` no longer turns checkpointing off.
- **`mhl lint` warns on a loop that never stops.** A `loop pipeline`/`loop workflow` with
  no `max N` in its header and no `break` in its steps runs until it is cancelled. It is
  now a warning. `complete()` doesn't count as a way out: inside a loop it only ends the
  current iteration.

### Changed

- **Checkpointing is always on and expires after 30 days.** Every run is checkpointed after
  each step. A run that stops (failure, timeout, cancel, `pause()`) can be continued with
  `--resume` for 30 days; after that its checkpoint expires and is cleaned up. Resuming is
  still explicit: running the program again without `--resume` starts fresh.
  - A program that declared `checkpoint: { enabled: false }` is now checkpointed. If it
    keeps a closure or a spawn handle in a pipeline-scoped `var`, the run now fails at the
    end of that step ("pipeline variable is not checkpointable"). Move that value into a
    step-local `var`.
  - A `ttl:` in the block no longer applies. Checkpoints saved without a TTL, including
    ones from earlier versions, now expire 30 days after they were saved.
  - Durations in the MCP workflow manifest (`mhl://workflow/<name>`) and in
    `mhl run --dry-run` are written as `.mh` literals: `"ttl": "30d"` (was `720h0m0s`), a
    step's `timeout 90s` as `"90s"` (was `1m30s`), `timeout 3m` as `"3m"` (was `3m0s`).
- **`mem` is part of the run's state.** A `mem` value is now saved in the run's checkpoint
  with its `var`s, instead of in a file of its own. It survives loop iterations and
  `--resume`, and it is stored wherever the checkpoint is: the session's directory, or the
  `extension state` that `mhl serve` replicas share. A run resumed on another replica now
  continues with the same `mem`. Before, `mem` stayed on the disk of the replica that ran
  it; a plain (non-loop) pipeline's `mem` also kept its value from one `mhl run` to the
  next, and every synchronous MCP `tools/call` and every client of `mhl serve` shared it.
  - A program that counted across runs with `mem` now starts over every run, including
    when it names a finished run's `--session`. Only a `--resume` of a run that stopped
    continues its `mem`.
  - A step that fails after writing a `mem` no longer keeps the write. The resume runs the
    step again from the last completed step's value, so an increment happens once instead
    of twice.
  - Two branches of a `parallel` group that set one `mem` to different values are now a
    conflict, the same as for a `var`. Assign it in the group's `merge` block, where
    `branches.<Step>.<name>` has each branch's value. Before, the last branch to write won.
  - A `mem` written in `session_start`, `session_end` or `stop_failure` is not kept. In
    `step_start`/`step_end` it is.
  - `mhl serve` with an `extension state` now also stores a loop workflow's iteration
    checkpoint there, under `run/<id>/loop/<name>`. Before, it stayed on the local disk.
  - Values in a `mem` file from an earlier version are not read.
- **`memory` stores are local to one process.** This is unchanged, and the reference now
  says so. A `kv` store with `store: "memory"` lives in the process, and a `json`, `jsonl`
  or `append_log` store lives in the file at its `path:`, so replicas of `mhl serve` don't
  see each other's. For data that replicas or runs share on purpose, call an extension
  that talks to your database.

### Deprecated

- **The `checkpoint: { ... }` block in a pipeline/workflow body.** It is ignored (`enabled`,
  `strategy`, `storage` and `ttl` alike). `mhl lint` and the editor report it as a
  warning; delete the block.

- **`description: "..."` in a pipeline/workflow body, and in an alias's `{ ... }`.** Write
  the text as `///` lines right above the declaration; the `mhl lint` warning shows the
  line to write. The property still works and the editor shows it struck through. Moving
  the text from the property to a `///` comment changes the definition digest once (the
  property was part of it), so finish or discard a stopped run before rewriting it. An
  agent's `description:` is unchanged: it feeds a router's decision prompt.

- **A lifecycle hook written as a body property, `step_end: (step) -> { ... }`.** Write
  `on step_end(step) { ... }` instead. The old spelling still works, with a `mhl lint`
  warning, and the editor shows it struck through. Both spellings have the same
  definition digest, so rewriting a hook from one to the other keeps a stopped run
  resumable.
- **`repeat: { stop_when, max_iterations }` in a loop.** Write the ceiling in the header
  (`loop workflow Refine max 5 { ... }`) and end the loop from a step with `break`
  (`step Check { if (done) break "converged" }`). Unlike `stop_when`, a step sees every
  variable, not only `mem`, and `break` records why the loop stopped (`terminal_reason:
  "break"`, `break_reason`). The block still works, with a `mhl lint` warning; the editor
  shows it struck through.
- **`context: { source, require }` and `context.vars`.** A run doesn't read another run's
  state any more: keep what a run needs in `mem` (see "Changed"). `mhl lint` warns on the
  block and on every `context.vars` read; both still work. The run metadata
  (`context.session_id`, `.started_at`, `.resumed`, `.principal`) is unchanged and never
  needed the block.

## 1.16.0 — 2026-11-25

### Added

- **Prompt variants per harness/model.** A `prompt` body may list one `default` arm and any
  number of `for "<pattern>"` arms, each inline (`{ "..." }`) or `from "file.md"`. The agent
  that receives the prompt picks the arm in its own declaration, so call sites never change:
  `stdin: prompt.target("claude/" + model)`, or the literal `"${prompt.target(model)}"`
  (an input or a string literal). Inside the expressions of an agent's `command`/`args`/
  `stdin`/`cwd`/`log`/`timeout`, `prompt` is the call's prompt. An exact pattern beats a
  prefix ending in `*`, and a longer prefix beats a shorter one; with no match the agent gets
  `default`. `"${prompt}"` is still the default text, so existing agents are unchanged.
  - A rendered prompt is still a plain string (its default text). It keeps its variants
    across vars, tool parameters typed `string`, returns and the steps of a run. A string
    operation gives an ordinary string.
  - A nested prompt follows the same target. Each `fallback` leg picks its own variant. A
    router's `select` sees the default.
  - With `trace: true`, the agent prints the pick
    (`prompt Review → for "claude/*" (target "claude/sonnet")`), and the cache key tells the
    variants apart.
  - The pick is not checkpointed: after a resume, a prompt rendered before the pause gets
    its default.
  - New string method `.target(t)`. `mhl lint` checks every arm's placeholders and arm files,
    and the `${prompt.target(X)}` argument. `mhl graph` lists a prompt's `targets`. The LSP
    hover lists the variants and offers a variant snippet.
  - Programs without variants keep their `DefinitionDigest`, so their checkpoints still
    resume.
  - Design: `docs/MHL-PROMPT-VARIANTS.md`.
- **A concurrency limit on the `spawn` statement.** `spawn checks concurrency 2 =
  Echo.run(prompt: "check ${file}") for file in files` keeps at most two of that fan-out's
  calls running at once and starts the next one when a call finishes. `N` is a positive
  integer literal. Each run of the statement gets its own limit.
  - A spawn without the clause still shares the run-wide limit of 4. A statement's own
    `concurrency` is not capped by that default, so `concurrency 8` runs 8 at once.
  - `mhl lint` reports a non-positive or fractional `N` as an error. The clause on a single
    spawn (no `for`) is a warning, because it has no effect there.
  - `concurrency` is a keyword only in this position, so a handle may still be named
    `concurrency`. Programs that don't use the clause keep their `DefinitionDigest`.
- **`wait` options are clauses, without a colon.** `wait checks timeout 2s collect` is the
  new spelling of `wait checks timeout: 2s on_error: "collect"`, the same shape as a step's
  `timeout 3m`. `collect` keeps the step green and leaves each outcome on its handle.
  - `collect` is an option only when the next token can't continue a statement, so
    `collect = 1` on the line after a `wait` is still its own statement.
  - `mhl lint` now checks the options as the runtime does: `timeout` takes a duration
    literal, and `collect` only works on a plain `wait` (not `wait any` / `wait N of`).

### Deprecated

- **`spawn: { max_concurrency: N }` in a pipeline/workflow body.** Put the limit on the
  statement instead: `spawn xs concurrency N = ...`. `mhl lint` and the editor report the
  block as a warning. It still works as before: it sets the run-wide limit, and when it is
  declared it also caps statements that have their own `concurrency`.
- **`timeout: <duration>` and `on_error: "collect"` on `wait`.** Write `timeout 30s` and
  `collect`. Both old spellings still work and keep the `DefinitionDigest`, and `mhl lint`
  reports them as warnings.

### Fixed

- **`mhl lint` no longer reports a defaulted prompt parameter as missing.** It used to report
  `Echo.run(prompt: G(name: "a"))`, where `G` declares `lang: string = "en"`, as
  `missing value for parameter "lang"`, although the runtime fills in the default.

## 1.15.0 — 2026-11-22

### Added

- **An input of the wrong type fails as `invalid_inputs`, naming it.** Examples are
  `--input cmd=ls` for a `string[]` (which takes JSON, `cmd='["ls"]'`) or `n=three` for a
  `number`. The failure is `kind: "invalid_inputs"` with `invalid: ["cmd"]` and a hint on
  the form the value takes. Before, it was `kind: "other"`. On a resume, nothing ran, so the
  failure adds `resumable: true`, plus `stage` for a run paused on entering one. The MCP
  `tools/call` error's `structuredContent` carries the same. The message is unchanged
  (`runtime.InputValueError` wraps it).

- **An enum input may be given qualified.** `--input mode=SpecificationMode.Draft` is
  accepted like `mode=Draft`, which is how a default or a program writes the variant.
  This holds at any depth and through MCP/A2A arguments. Another enum's qualifier is
  still rejected, listing the variants.

- **`mhl run --no-cache` calls every agent again.** The run does not return a reply from an
  agent's `cache:`. Each fresh reply replaces the cached one, so a later run reuses that.
  Before, starting over after an agent's bad answer got the same answer back until the
  cache expired. Also `execsvc.Request.NoCache`.

- **A `///` doc above a typed gate documents its decision.** Put it over the statement that
  binds the gate, e.g. `/// approved: true publishes it` above `var approved = pause(...,
  decision: bool)`. The bound name becomes `awaiting.name` and the doc becomes
  `awaiting.description` and the decision schema's `description`. These appear in
  `--format json`/jsonl, MCP `run/status` and paused `tools/call`, and `Name.run()` in
  tests. They are kept in the checkpoint. Text output adds a `decision:` line. Like an
  input's doc, it never changes the definition digest.

- **A stage can ask for its own inputs.** An `input` line in a `partial workflow X stage S`
  fragment belongs to stage S. A run is admitted with the workflow's own inputs only. On
  entering S with a required stage input still unbound (at its first step, or a step a
  `goto` lands on), the run pauses before that step and reports `awaiting_inputs`
  (`{stage, step, inputs, schema}`). This appears in `--format json`/`jsonl`, `run/status`,
  a paused `tools/call` and `X.run(...)` in tests.
  - Resume with only that stage's inputs: `--resume --input k=v`, or MCP
    `run/resume {runId, arguments}`.
  - A resume still missing one is refused before anything runs (`invalid_inputs`, with
    `stage`), and the run stays paused. So is one that carries a `--decision`.
  - Inputs given up front never pause. Neither does a stage input with a default.
  - In `inputSchema` a stage input is optional and marked `"x-mhl-stage"`. A staged
    workflow's schema also carries the order a run asks for its inputs, so a client can guide
    a caller through it:
    - `"x-mhl-order"`: every input, in declaration order;
    - `"x-mhl-stages"`: each stage in run order, with the inputs it asks for.
  - `--dry-run`, `mhl graph` (`inputs[].stage`) and the `mhl://workflow` manifest name a stage
    input's stage.
  - A2A, which cannot resume a task, requires stage inputs up front.
  - Persisted as `Checkpoint.input_gate`, separate from a typed gate's `gate`.
  - Sample: `sample/syntax/stages/stage_inputs_pause_at_entry.mh`.
- **`base.name` reads and writes the base fragment's state in a `partial` workflow.** The
  base fragment is the one holding the `entry step`/`entry route`.
  - **Meaning.** `base.x` runs exactly like `self.x` and says where `x` is declared. In a
    stage file, `Specs.same(base.project_folder, base.project)` shows both come from the
    base.
  - **Shorthand.** It works in the object shorthand, keyed by the member:
    `{base.story_id, base.project}` is `{story_id: base.story_id, project: base.project}`.
    `{self.x}` works too.
  - **Destructuring.** `base.{plan, cost: price} = offer` assigns `base.plan` and
    `base.price` from one object, like `self.{...} = ...`.
  - **Lint.** `mhl lint` checks it:
    - `base.x` where the base declares no `x`, or `base.x` outside a `partial` workflow, is
      an error;
    - another fragment using a base name bare, or as `self.x`, gets a warning suggesting
      `base.x`. A name the fragment or step declares itself is never flagged.
  - **Not reserved.** `base` stays usable as a name: with a variable `base` in scope,
    `base.x` is its field.
  - **Editor.** `base.` completes the base's names, and hover and go-to-definition on
    `base.x` lead to its declaration. The VS Code grammar highlights it.
  - **Samples.** The stage samples now use it.
- **Fixed: the LSP did not recognize a staged fragment's header.** For
  `partial workflow W stage S {`, `self.` completion and the other in-step features found
  no enclosing workflow.
- **`///` documents an input.** The `///` lines right above an `input` (a workflow's or an
  agent's) are its documentation; a leading `name:` repeating the input's name is dropped.
  - **Where it shows:** the argument's `"description"` in the MCP/A2A `inputSchema`, which
    an MCP client shows next to the field. It is also in `--dry-run` (`inputs[].doc`),
    `mhl graph` (`inputs[].doc`), the `mhl://workflow` manifest, and the editor's hover
    (with the stage it is asked for in) and completion.
  - **What counts:** a plain `//` stays a private note.
  - **No effect on runs:** the doc is outside `DefinitionDigest`, so editing it never
    invalidates a checkpoint.
  - **In Go:** `ast.PipelineInput.Doc` / `runtime.PipelineInputSpec.Doc`, read by
    `parser.attachInputDocs`.
- **`tools/list` says where a workflow may pause.** Over HTTP, each per-workflow entry of a
  workflow that can suspend for a human carries `_meta["mhl.run"].pauses`:
  `{"steps": [...], "stages": [...]}`. These are the steps whose body calls `pause(...)`
  (static, so a conditional pause counts) and the stages whose inputs have no default. A
  client can then start such a workflow with `run/start` rather than a `tools/call`, which
  can't resume. The key is absent for one that never pauses. In Go:
  `runtime.Pipeline.PauseSteps` / `CanPause()`, from `ast.CallsPause`.
- An enum input's `= Enum.Variant` default now appears in `inputSchema` as `"default"` (the
  bare variant name). Before, only a literal default did.
- `mhl lint` reports an input declared twice across a workflow's fragments, a stage input in
  a `loop` workflow, and a stage input in a stage with no step to enter.

### Changed

- **An `input` in a staged fragment is no longer required when the run starts.** The run asks
  for it on entering the stage instead. A workflow that declared one there and always passed
  it up front behaves as before. A run that left it out used to be refused at admission; it
  now pauses at the stage. Move the input to the entry fragment to keep the old contract.
- **Running a fragment of a partial workflow on its own explains itself.** `mhl run` on a
  fragment file still fails with "expected exactly one `entry step` … found 0". The error now
  adds that you should run the file whose fragment declares the `entry`, since it imports the
  others.

## 1.14.0 — 2026-11-21

### Added

- **`.mhl` is an alias of the `.mh` source extension.** A directory scan picks up both —
  `mhl lint <dir>`, `mhl test <dir>`, `mhl serve mcp|a2a <dir>`, `mhl pack` — as do the
  LSP's cross-file lookups (definition, references, symbols, `goto` and `self.`
  completion); `extension.mhl` / `declarations.mhl` are accepted beside the `.mh` names
  (`extension.mh` still wins when both exist). `.mh` stays canonical: `mhl init` and every
  scaffold write it. An explicit path (`mhl run x.mhl`, `import "x.mhl"`) already worked.

## 1.13.0 — 2026-11-20

### Added

- **`mhl graph --merged` shows a `partial` workflow whole.** Every fragment in the file's
  import closure (or in `--root <entry.mh>`'s) is joined in run order: one start edge to the
  `entry` step, and a fragment's last step falling through into the next fragment's first.
  A node, input, var, prop or route from another fragment carries that file's absolute path
  in `"file"`, its spans indexing that file.

- **`stage` — named phases.** A `partial` fragment names its phase on its header —
  `partial workflow Story stage Implementation { ... }` — putting every step and parallel
  group of the file in it, with no block and no extra indentation: a workflow that wants
  stages is split by phase, one fragment per stage. The steps run exactly as without it —
  same step names, same checkpoints — and `goto Name` enters the stage at its first member,
  from any fragment. The stage reaches observers: `StepContext.stage` (optional field; `null`
  outside a stage) in `step_start`/`step_end`, `stage` on `--format jsonl` step events (and the
  stage list on `run_start`), `run/status`, the `mhl://workflow/<name>` manifest, the
  `--dry-run` plan (`named_stages` in its JSON) and `mhl graph` (`stages`, `Node.stage`).
  `mhl lint` rejects a stage on a declaration that is not `partial`, a stage named like a
  step, group or route, and fragments sharing a stage that are not imported consecutively.
  Programs without a stage keep their `DefinitionDigest`.
- **`mhl run --resume --from <stage>` redoes a phase.** A stopped run (paused, failed or
  cancelled) re-enters the named stage at its first step instead of the step it stopped at,
  with the variables as of the stop — nothing rolled back — and any gate it waited at dropped.
  Also `run/resume {runId, from}` and the `mhl_run_resume` tool's `from`. Refused before
  anything runs (`invalid_from` / `-32602`) for a name that is not a stage, with a decision,
  or without a stopped run.
- **Lint warnings.** A finding may now be a `warning:` — advice that `mhl lint` and
  `mhl run --dry-run` list without failing (the language server shows it as a warning,
  `mhl graph` as `"severity": "warning"`). The first one: a `goto` from outside a stage to
  one of its steps other than the first — prefer `goto <stage>`, so other fragments depend
  on the phase's name and the stage decides where it begins.
- **Typed gates: `pause(reason, decision: T)`.** A pause that returns the decision a resume
  passes. The run reports `awaiting` — the step and `T` (a declared `type`/`enum`, or
  `string`/`number`/`bool`) as JSON Schema — in `mhl run --format json|jsonl`, `run/status`
  and a paused `tools/call`. `mhl run --resume --decision '<json>'` and
  `run/resume {runId, decision}` answer it: checked against `T` before anything runs (a
  wrong one is refused with the run still paused: `invalid_decision` / `-32602`), then
  returned by that gate — once, so the next gate reached pauses again and an old approval
  never answers a later round. In a test, `Name.run(decisions: [...])` answers each gate in
  turn. `mhl lint` checks `T`, and rejects a gate in a `loop` workflow (not supported yet).
  A plain `pause(reason)` is unchanged. `mhl graph` lists a step's gate types in
  `decisions`. A step may hold several gates: re-entered on resume, the gates it already
  passed return their answers again (`Checkpoint.Gate.answered`) instead of pausing.

### Fixed

- **`make functional-test` lints `sample/` too**, which caught a sample whose fragment fell
  through into another file.
- **`mhl graph` no longer draws a start edge into a `partial` fragment without the `entry`
  step.** A run never starts there; the edge pointed at whichever step came first.

## 1.12.0 — 2026-11-20

### Added

- **`cmd.exec(..., cwd: dir)` — run a command in another directory.** `cmd.exec` and
  `cmd.exec_all` take an optional named `cwd:`, the directory the process starts in, as
  `cd dir && command` would: a relative command path (`./gradlew`) resolves there, and a
  relative `cwd` against mhl's working directory. A missing or non-directory `cwd` (or a
  non-string one) raises before any process starts; `""` or `null` inherits mhl's working
  directory. Previously `cwd:` was silently ignored, so a harness running a project's tests
  in another checkout needed a wrapper (`sh -c "cd ..."` or a Python `subprocess` adapter).

### Repository

- **`release.sh --bump vX.Y.Z`** turns `## Unreleased` into `## X.Y.Z — <date>` under a new,
  empty `## Unreleased`, and `release.sh vX.Y.Z` refuses to tag a version without its
  section. 1.11.0 and 1.11.1 had shipped with their notes still under `Unreleased`; they now
  have their own sections.

## 1.11.1 — 2026-11-17

No changes to the language or the `mhl` CLI: the runtime is built from the same source as
1.11.0. Only the VS Code extension shipped with the release changed (0.7.2, see
[its changelog](src/mhl-vscode/CHANGELOG.md)).

## 1.11.0 — 2026-11-15

### Added

- **`entry route` — a workflow can start with a dispatch.**
  `entry route Choose(model: AgentModel) { ... }` is evaluated before any step, its
  parameter bound to the workflow input of the same name, and the run continues at the
  step its arm selects. It runs as a step named after the route (so it appears in
  `executed`, step events and checkpoints) and stays callable with `goto Choose(x)`.
  `mhl lint` allows one per workflow and checks the input's name and type. In a
  `partial` workflow it counts as the single entry.
- **`merge` — an explicit join for a `parallel` group.** A `merge (branches) { ... }`
  block, last in the group, runs once after every branch (as the step `<Group>.merge`)
  with `branches.<Step>.<var>` holding what each branch left. Branches may then write the
  same var; the merge decides the result. `merge { ... }` takes no parameter.
- **Group vars.** A `parallel` group may declare its own `var`s before its branches:
  fresh each time the group starts, shared by its branches and its merge as `self.x`,
  gone after it.
- **`xs.append(x)` as a statement** means `xs = xs.append(x)`; as a value, `.append`
  still leaves its receiver alone. `mhl lint` reports other discarded results, such as a
  bare `name.trim()`.
- **`mhl graph <file> [--stdin]`** prints a workflow's control-flow graph as JSON —
  steps, groups, routes, edges, the calls each step makes, and source spans — for
  editors and visual tools.
- **`mhl run --format jsonl`** streams a run as events (`run_start`, `step_start` /
  `step_end`, `log`, `result`), and **`--workflow <name>`** picks which declared
  pipeline/workflow to run.

### Security

- Built with **Go 1.26.11**, which fixes GO-2026-6859 in the standard library: an
  HTTP/1 server crash (a `MaxBytesReader` header race in `net/http`) that
  `mhl serve mcp --http` and `mhl serve a2a` were exposed to.

### Fixed

- **A cancelled agent or `cmd.exec` no longer lingers.** When the cancel (from
  `wait any`, a quorum, a timeout or SIGINT) landed while the command's shell was
  starting a child, that child could escape the kill and hold the run until it finished
  on its own (`wait any` waited out the full `sleep 30` of the slower agent). The
  process group is now killed again until the command has really exited.

### Changed

- **SIGINT / SIGTERM cancel a run cleanly.** `mhl run` stops at the next step boundary
  (aborting a blocking call in flight), saves the resume checkpoint, and reports
  `"kind": "cancelled"`; a second signal kills it.

### Repository

- **mhl studio** (`src/mhl-studio`), an optional desktop IDE that draws a workflow as a
  diagram kept in sync with its code, is released separately on `studio-vX.Y.Z` tags
  (see its own `CHANGELOG.md`).
- The VS Code extension moved to `src/vscode-mhl`, and the language's `release.sh` to
  `src/mhl-runtime`.

## 1.10.1 — 2026-11-10

### Fixed

- **Findings in imported modules name the module.** `mhl lint` reports each finding
  with the file and line it is in, not the importing file's. The language server shows a
  finding from another file on line 1, prefixed with `file:line:`.
- **A spread of a literal that is not an array** (`[...1]`) is a lint error.

## 1.10.0 — 2026-11-10

### Changed

- **Every `Agent.run(...)` / `Router.delegate(...)` call is checked,** wherever it is —
  tool bodies, tests, hooks, nested calls — for unknown arguments and wrongly typed
  input values.
- **An agent with `input`s reads only its own scope.** `mhl lint` reports an undefined
  name in such an agent's expressions; an agent without inputs still reads the caller's
  scope.

## 1.9.0 — 2026-11-10

### Added

- **Agent inputs.** `input repo: string [= default]` declares a per-call input that
  `.run(prompt: ..., repo: ...)` fills and the agent's own `cwd:`, `args:`, `stdin:`,
  `log:` and hooks read; a fallback receives the same inputs. `"${repo}"` in a literal
  `args` element or `stdin` is substituted.
- **Array spread** `[a, ...xs]` in array literals, including `args:`. A spread of
  `null` is an error, never an empty array.

## 1.8.0 — 2026-11-10

### Added

- **Agent `cwd:`** — the process's working directory, evaluated per call; a missing
  directory fails before the process starts.
- **`log:` as an expression and `log_mode: "append" | "truncate"`** — a per-call log
  file, emptied at each attempt with `truncate`.
- A non-zero exit now reports the tail of the process's output (`partial stdout:`).

### Changed

- **An unknown agent property or `run` argument is an error** (lint and run), no
  longer silently ignored.

## 1.7.1 — 2026-11-10

No language changes (CI: macOS 15 runners).

## 1.7.0 — 2026-11-10

### Added

- **Agent `timeout:` and `kill_grace:`.** `timeout:` bounds each attempt of a `cli/*`
  or `ollama/*` agent: on expiry its whole process group gets SIGTERM, `kill_grace:`
  (default 10s) to exit, then SIGKILL, and the call fails with a `timeout` error that
  `catch`, `finally`, `retry_on: ["timeout"]` and `fallback` all see. `.run(timeout:)`
  overrides it for one call.
- Agent skills (`skills/`) that teach models to write `.mh`.

### Fixed

- On Windows, a timed-out agent or `cmd.exec` ends its whole process tree (a Job
  Object), no longer orphaning grandchildren.

## 1.6.0 — 2026-11-03

### Breaking

- **`mhl serve mcp` no longer serves a workflow's `.mh` source** as a resource
  (`mhl://workflow/<name>/source`): a client only needs the interface. Reading it now
  returns `-32602`.

### Added

- **Encrypted workflow packs.** `mhl pack <dir> -o <file> [--new-key]` seals a workflow
  directory into a DMPK v2 pack; `mhl serve mcp --http --workflows-pack <file>` serves it
  decrypted in memory only, with the key in `MHL_SERVE_WORKFLOWS_KEY` (removed from the
  environment before anything runs).

## 1.5.0-alpha.5 — 2026-10-11

### Added

- **`extension <kind> <Name> from "<id>"`** names which installed extension serves a
  declaration, so several of one kind can be used side by side.

### Changed

- `extension store` is now **`extension state`**; the old kind name still works.

## 1.5.0-alpha.4 — 2026-10-09

### Changed

- **Faster `mhl serve` startup** on large directories: imported modules are resolved once
  and shared, and files are parsed concurrently.
- `make redhat` (linux amd64 + arm64) and `make mac-apple-silicon` build targets;
  `make release` now also builds linux/arm64. Go 1.26.9, `golang.org/x/net` v0.60.0.

## 1.5.0-alpha.3 — 2026-10-08

### Added

- **Text encodings at the boundary.** `fs.read`, `fs.write`, `fs.append`, `cmd.exec`
  and `cmd.exec_all` take `encoding:` (e.g. `"windows-1252"`, `"utf-16"`,
  `"utf-8-bom"`, `"auto"`); strings stay UTF-8 inside mhl.

## 1.5.0-alpha.2 — 2026-10-02

### Upgrade notes

- **`extensible` method signatures declare their return type with `:`.**
  Write `get(key: string): any`, exactly like a tool method, instead of
  `get(key: string) -> any`. `->` now always introduces a body, never a type.
  The old form still loads, so installed extensions keep working, but
  `mhl lint` rejects it.

### Changed

- **`->` is optional before a tool method's block body.**
  `count(items): number { ... }` is the same as `count(items): number -> { ... }`;
  the `{` already marks where the body starts. `->` is still required before an
  expression body, and `-> { key: value }` is still an object literal.

### Added

- `THIRD_PARTY_NOTICES.md` with the licenses of the Go modules linked into `mhl`.

## 1.5.0-alpha.1

This release is about writing less `.mh` for the same program: the language
gains the constructs real workflows kept spelling out by hand (enums that work
as inputs, JSON Schema files, one flow published under several names, private
helpers, shorthand fields and arguments, destructuring), and `mhl lint` now
catches several mistakes that previously only failed — or silently did
nothing — at run time.

### Upgrade notes

Read these before upgrading; each can change the behavior of a program that ran
under 1.4.

- **Inputs are read-only.** Assigning to a pipeline/workflow `input` (`x = …`,
  `x += …`, `self.x = …`, a destructuring target) or redeclaring it with `var`
  is now an error in `mhl lint` and at run time. Such a write never worked: the
  runtime re-binds inputs before every step, so the new value was silently
  undone at the next one (a gate that "cleared" an input to leave a `goto`
  loop re-entered it forever). Move the changing value into a `var`.
- **Enum-typed inputs are converted and checked.** An `input x: SomeEnum`
  receiving text (`--input x=a`, an MCP/A2A JSON string, `Name.run(inputs:)`)
  now gets the enum value; a name that is not a variant is rejected as an
  invalid input before the run starts. Under `Name.run(...)` in tests that is a
  raised error, not `{ok: false}` — wrap such assertions in `try`/`catch`.
  Code comparing an enum input with a string (`x == "a"`) was always false
  and is now a lint error; compare with `SomeEnum.a`.
- **`mhl serve` publishes only what each file declares.** A pipeline/workflow
  that a file merely imports is no longer published again from that file. This
  removes a spurious "declared in more than one file" error for a shared
  workflow imported by several files; a workflow imported from *outside* the
  served directory is no longer published at all. Declarations marked
  `internal` are never published.
- **`mhl run file.mh` skips `internal` declarations** when choosing which
  pipeline to run, and errors when a file declares only internal ones.
- **Checkpoint format version 3.** Enum values are now checkpointed as enums.
  Checkpoints written by 1.4 still resume under 1.5; a checkpoint written by
  1.5 cannot be resumed by 1.4.
- **New lint errors.** Code that linted clean under 1.4 may now report: an
  undefined receiver (`Missing.pick()`), an unknown name or unparseable
  expression inside `${...}` (e.g. `catch { log("${e}") }` without `(e)`), a
  lifecycle hook parameter annotated with the wrong context type, an enum
  compared with a string literal, and a call to another tool's `internal`
  method. Each was already a runtime failure or a silent bug.
- **`+` between a string and a scalar now concatenates.** `"n=" + 3` is
  `"n=3"` (number, bool or enum value, either order) instead of raising. A
  string with `null`, an object or an array still raises, with a new message.
- **`schema` and `internal` are new keywords**, recognized only where they
  start a declaration or prefix a method; existing identifiers with these
  names keep working. A lambda whose block body is a single bare identifier,
  `(x) -> { y }`, now parses as the object `{y: y}` (it used to be a block
  that returned nothing).

### Added

- **Workflow aliases.** `workflow Delivery = ArtifactFlow with { level:
  Level.delivery } { description: "…" }` publishes an existing workflow under
  another name with some inputs fixed. It runs the target's steps unchanged
  but is its own entry point everywhere — MCP tool / A2A skill, `mhl run`,
  `Delivery.run(...)` in tests, sessions, checkpoints, `mem` state — and its
  input contract is the target's minus the bound inputs, which a caller can no
  longer pass. Bound values are literals or enum values, checked statically.
- **`internal` modifier.** `internal workflow X` (also `pipeline` and aliases)
  is not an entry point — not published by `mhl serve`, not picked by
  `mhl run` — but still runs as an alias target and from tests; the typical
  shape is a shared flow published only through its aliases. On a tool method,
  `internal name(...)` makes it private: callable as `self.name(...)` and from
  the tests of the file that declares the tool, a lint and runtime error
  anywhere else, and hidden from `Tool.` completion.
- **`schema` declarations.** `schema Brief from "schemas/brief.schema.json"`
  evaluates to `{content, path}` — the JSON text (for an engine taking the
  schema inline, e.g. `claude --json-schema`) and the file's absolute path
  (for one taking a file, e.g. `codex --output-schema`, which resolves
  relative paths against its own working directory). A missing file, invalid
  JSON or a non-object document is a lint and load-time error. The checkpoint
  digest covers the schema's content, not its path.
- **Enums end to end.** Besides input conversion (above): `Kind.parse(text)`
  returns the variant named by `text` (raising with the variant list) and
  `Kind.values()` lists every variant; both work even when an enum declares a
  variant named `parse` or `values`.
- **Shorthand fields and arguments.** `{artifact, path}` is `{artifact:
  artifact, path: path}`, and `f(project_id:)` is `f(project_id: project_id)`.
  Expanded by the parser, so evaluation, lint and the checkpoint digest are
  identical to the long form.
- **Destructuring.** `var {data, revisao: note} = r` declares locals,
  `{a, b} = r` assigns existing names, `self.{tokens_in, tokens_out} = r`
  assigns the pipeline's vars. The right-hand side is evaluated once; a missing
  field raises like `r.field`.
- **`dir.clear(path)`** leaves `path` as an existing, empty directory (created
  when absent, contents removed at any depth when present) — for regenerating
  a whole collection. It refuses an empty path, a filesystem root, the working
  directory or one of its ancestors, and a symlinked path. `dir.delete` stays
  non-recursive.
- **Typed workflow signatures.** `workflow Review(req: ReviewInput):
  ReviewOutput` binds the inputs as one read-only object, supports optional
  fields (`base?: string`), requires an explicit `output:` checked against the
  result type, and advertises the result as the MCP `outputSchema`.
- **Reference objects.** `ref { ... }` creates an object with identity that is
  shared — not copied — between names, including across `parallel` branches
  and checkpoint/resume; plain objects and arrays remain values.
- **`with` expressions.** `obj with { field: value }` returns a copy of `obj`
  with the listed fields replaced.
- **`array.enumerate()`** returns `{index, value}` pairs for indexed iteration.
- **`Router.select(prompt: ...)`** is a public method: it runs the router's
  deterministic `select` hook and returns the chosen agent's name (or `null`)
  without running it.
- **LSP:** completion of `Kind.parse`/`Kind.values` and enum variants, schema
  fields (`Brief.content` / `.path`), workflow aliases as symbols, the
  `internal` and `schema` keywords; file and import caching for faster symbol
  resolution.

### Changed

- Lint and the language server share the new checks above, so the editor
  reports them as you type.
- `mhl serve`'s workflow manifest resource (`mhl://workflow/<name>`) lists the
  program's declared `schemas` alongside its agents, tools, prompts and
  extensions.
- Move package-specific extension fixtures and end-to-end tests to the
  `mh-language/mhl-packages` repository. The core keeps its generic extension
  creation, installation, protocol and interpretation coverage.
- The release script can overwrite already-uploaded artifacts when a release
  upload is retried.

### Fixed

- Two pipelines in one program that declared steps with the same name (common
  once a file imports a shared workflow) could run each other's step bodies;
  steps are now resolved within the declaration being run.
- An enum value held in a pipeline `var` lost its type across a checkpoint and
  came back as a plain string.
- `self.<name>` inside a pipeline lifecycle hook now resolves the pipeline's own
  input/var/mem.
- Language server: hook-parameter completion nested inside `try`/`if`/object
  literals; tool-method completion while editing, which ignored every method
  declaring a return type.
- Redact registered secrets recursively—including dynamic object keys—from
  structured `pause` reasons and from `break` reasons in text, JSON and MCP
  status output; checkpointed secret keys remain rehydratable.
- Include `break_reason` in `mhl run --format json`, matching the workflow-run
  result contract.
- Recognize `remove(key)` as a valid JSON-memory operation in `mhl lint`, with
  the same argument validation enforced by the runtime.
- VS Code extension: update `brace-expansion` to 2.1.7 (security advisories
  GHSA-q2hr-2g5m-vwhr, GHSA-qhr7-859c-m2p7, GHSA-6j4f-fj2g-mc7p).

## 1.4.0-beta — v1.4.0-beta.2 .. v1.4.0-beta.24 (2026-09-06 → 2026-09-22)

Everything below shipped across the `v1.4.0-beta.2` .. `v1.4.0-beta.24` tags —
grouped by theme rather than per-beta, since the betas themselves are cut
frequently and each carries `docs/site`/CI fixes alongside features. See the
[GitHub Releases](https://github.com/mh-language/mhl-core-runtime/releases)
page for the exact per-tag notes.

### Added

- **Pipeline/workflow lifecycle hooks.** `session_start`, `session_end`,
  `step_start`, `step_end`, `stop_failure` — five single-parameter lambda body
  properties, each bound to a builtin global type (`SessionContext` /
  `StepContext` / `FailureContext`). Observation-only: a non-nil return is a
  runtime error, and a `stop_failure` failure is only ever logged, never
  allowed to replace the failure it was reporting.
- **Partial pipelines/workflows.** `partial` + `entry step` + a bare `import`
  let a single pipeline/workflow definition be split across files, with
  `complete()` closing a partial fragment explicitly (removing the old
  fallthrough footgun) and `self.name` reading/writing the pipeline's own
  input/var/mem scope regardless of which fragment is executing.
- **`router` declarations.** `router <Name> { agents: […], select: (prompt) ->
  {…}, decider: … }` — a hybrid decision between a deterministic `select` hook
  and an LLM decision call through a separately declared `agent`, with
  `.delegate(prompt: …)` and `nameof(...)`-based typo-safe, IDE-navigable
  agent references.
- **`goto match` for static step dispatch**, and stricter lint diagnostics
  around `goto` cycles and ambiguous `return`/`break` (a bare `return`/`break`
  followed by more code — even a guard clause — is now a parse error instead
  of silently swallowing the next statement).
- **Skills support and scoped declarations.**
- **`stdin` property for agents**, for handling large content without
  round-tripping it through a rendered prompt string.
- **`os` native namespace**: user, home directory, hostname, platform,
  architecture, current working directory, process ID, and an `executable`
  method — plus a `dev-install` script.
- **Nested string literals inside `${...}` interpolation** — an unescaped
  string literal nested in an interpolation expression now parses correctly.
- **LSP: "Find References" and "Go to Definition"**, with caching for
  imported-symbol resolution across partial fragments.
- **Completion snippets** for full agent/pipeline/workflow declarations, and
  general declaration/snippet-syntax completion items.
- The four official extensions (`mhl-store-s3`, `mhl-store-postgres`,
  `mhl-sql-postgres`, `mhl-cache-redis`) moved out of this repository
  (`src/mhl-extensions/`) into a separate `mhl-packages` repository — an
  organizational change, not a behavior change for a project already
  depending on one of them via `mhl extension install`.

### Changed

- Session handling hardened for concurrent requests (explicit getters instead
  of shared mutable access), and test reliability improved around it.
- Pipeline input handling and several security-relevant paths hardened
  (credential/secret handling, request guards).
- CI trigger fixes and improved runtime-release resolution for the
  installers.

## 1.2.0-alpha — 2026-08-30 → 2026-09-19

### Breaking

- **The module-import keyword is now `import`, not `use`.** The grammar is
  `import { Name [as Alias], ... } from "file.mh"` — semantics, transitive
  resolution, and `export` gating are unchanged. Existing `.mh` files must
  rename `use { ... } from "..."` to `import { ... } from "..."`; `use` is no
  longer recognised.

### Added

- **Safe uninstall scripts for macOS/Linux and Windows.** `uninstall.sh` and
  `uninstall.ps1` remove the runtime, installer-managed `PATH` entry, and VS
  Code extension. User-wide extensions and project state are preserved unless
  the explicit `--purge` / `-Purge` option is supplied.
- **`mhl serve mcp --http [--addr host:port] [--token t] [dir]`.** The MCP
  server over the Streamable HTTP transport, for clients that connect over
  the network rather than spawning the process: one JSON-RPC message per
  `POST /mcp`, `application/json` responses only (no SSE). Both protocol
  modes are accepted — the standard lifecycle (`initialize` issues an
  `Mcp-Session-Id` header the client echoes on every later request;
  `DELETE /mcp` ends the session; an unknown session is `404`) and the
  stateless `2026-07-28` form (`params._meta` on every request, no session).
  Defaults to `127.0.0.1:8711`; `--token` / `MHL_SERVE_TOKEN` enables
  `Authorization: Bearer` enforcement and the `Origin` header, when sent,
  must be loopback. `GET /mcp` is `405` (no server-to-client stream). The
  stdio transport (`mhl serve mcp`) is unchanged. The request context is the
  client connection, so a disconnect cancels an in-flight run.
- **Async workflow execution over HTTP: `run/start`, `run/status`,
  `run/resume`, `run/cancel`, `run/list`.** An extension to the HTTP MCP
  server for workflows too long to hold a `tools/call` connection open for.
  `run/start` takes the same `{name, arguments}` as `tools/call` and returns
  a `runId` immediately; `run/status` reports `state`
  (`working`/`completed`/`failed`/`canceled`), the current `step` with
  `stepIndex`/`stepTotal`, the ordered `reached` steps, `resumable`, and —
  once complete — `vars`; `run/cancel` stops one. Runs are gated by the same
  protocol context as `tools/*`, descend from the server lifetime (so
  shutdown cancels them), and terminal runs are kept for an hour for a late
  poll. Each run is **owned by the session that started it**: `run/status`,
  `run/resume`, `run/cancel` and `run/list` only act for that caller (any
  other sees "unknown runId"); stateless callers, having no session, share
  one anonymous owner. stdio and the synchronous `tools/call` path are
  unchanged.
- **`run/resume` and `mhl serve mcp --http --state-dir <path>`.** A run
  whose workflow declares `checkpoint { strategy: "per_step" }` and stops at
  a failing step keeps its checkpoint; `run/resume {runId, arguments?}`
  continues it from that step, merging `arguments` over the originals (where
  an approval decision goes — the human-in-the-loop pattern is a gate step
  that calls `fail("awaiting approval")`). With `--state-dir` /
  `MHL_SERVE_STATE_DIR` the run state is persistent, so `run/status` and
  `run/resume` work for a `runId` a **later process** never started;
  without it, run state is per-process and lost on restart.
- **`spawn` fan-out: `spawn xs = Agent.run(...) for item in <array>`.** A
  trailing `for <var> in <expr>` clause on a `spawn` starts one background
  agent call per element of the array `<expr>`, with `<var>` bound to that
  element while each call's arguments are built — so every call can carry a
  distinct prompt. The bound name holds an array of task handles in element
  order: it indexes (`xs[0].result`), iterates (`for (var h in xs) …`), and
  reports `xs.size()` like any array, and `wait xs` / `wait any xs` /
  `wait N of xs` expands it to its elements. A non-array iterable is a
  runtime error; an empty array yields an empty handle array that a plain
  `wait` no-ops on. The run-wide `spawn: { max_concurrency: N }` ceiling
  still bounds how many calls are in flight.
- **`uuid` native namespace: `uuid.v4()` and `uuid.v7()`.** Both return an
  RFC 9562 UUID as its canonical 36-character lowercase string. `v4` is fully
  random; `v7` prefixes a 48-bit Unix-epoch millisecond timestamp, so values
  minted in sequence sort in creation order. All non-fixed bits come from
  `crypto/rand`; an entropy failure raises like any other native-op error. No
  new dependency — the runtime still builds on participle alone.

## 1.1.0-alpha — 2026-08-30

Serving workflows to other agents, and the run-core work that enables it. The
language surface is unchanged from `1.0.0-alpha`.

### Added

- **`mhl serve mcp <dir>` / `mhl serve a2a <dir>`.** Expose every
  pipeline/workflow declared under a directory to another agent — as Model
  Context Protocol tools over stdio JSON-RPC, or as Agent2Agent (A2A 0.2)
  skills over HTTP (Agent Card at `/.well-known/agent-card.json` and
  `/.well-known/agent.json`, `message/send` / `tasks/get` / `tasks/cancel`,
  `A2A-Version` header, `configuration.blocking`, `-32002` on a non-cancelable
  task). The tool/skill input contract is a JSON Schema derived from each
  workflow's `input name: Type` declarations; a call runs it in a throwaway
  state directory and returns the final variable state.
  The MCP server is dual-era: an `initialize` request selects the legacy
  handshake (revisions 2025-11-25 / 2025-06-18 / 2025-03-26, negotiated);
  otherwise the connection follows the stateless 2026-07-28 revision —
  `params._meta` protocol context required on every `tools/*` request
  (missing → -32602, unsupported `protocolVersion` → -32022), `server/discover`
  in place of `initialize`, every result with `resultType: "complete"` and
  `_meta.io.modelcontextprotocol/serverInfo`, `structuredContent` on
  `tools/call`, and `ttlMs` / `cacheScope` on `tools/list` and
  `server/discover`. `ping` is served only to legacy clients; a running
  tool's `log()` output goes to stderr, never the protocol stream.
- **`description: "..."` on a `pipeline` / `workflow`.** An optional body
  property, surfaced as the MCP tool / A2A skill description by `mhl serve`
  (a generic string when absent). `mhl lint` now also rejects an unknown
  property in a pipeline/workflow body (`checkpont:`, a docs-only field),
  matching the agent-body check.
- **Cancellable runs.** Pipeline execution now threads a `context.Context`:
  cancel / deadline takes effect at step and loop-iteration boundaries and
  inside a blocking `cmd`/`git`/`http` native op or agent call — what
  `tasks/cancel` and a server request timeout use.

## 1.0.1-alpha — 2026-08-30

### Added

- **`${...}` interpolation in a `memory` block's `path:`.** The same mechanism
  an agent's `log:` path already used — `path: ".mhl/s.${context.session_id}.json"`
  gives each run its own store.

## 1.0.0-alpha — 2026-08-29

First tag of the **language-surface freeze**: the grammar, standard library, and
execution semantics are the contract from here on. External integrations
(extensions, engine adapters, MCP/A2A protocol revisions) keep evolving.

### Breaking

- **Extensions replace `mcp_server` / `a2a_agent`.** MCP and A2A are now the two
  built-in kinds of a generic capability provider: `extension mcp <Name> { … }`
  and `extension a2a <Name> { … }`. The old top-level `mcp_server` / `a2a_agent`
  keywords and their AST nodes are removed.
- **`pipeline` vs `workflow`.** `pipeline` runs its steps in declared order, each
  once — `goto` in a `pipeline` is now a lint error. `workflow` is identical in
  every other way but permits `goto <step>` (forward or backward). Both accept the
  `loop` prefix. A pre-1.0 `pipeline` that used `goto` becomes a `workflow`.
- **`import "file.mh" as alias` removed.** `use { Names [as Alias] } from
  "file.mh"` is the only cross-file mechanism; it merges the target file's
  declarations into the program's flat namespace.
- **Agent scope properties removed.** `agent { tools: […], mcp_servers: […] }` no
  longer exists. An agent reaches a tool or an extension by calling it from a
  `before:` / `after:` hook, which run real calls through mhl itself.

### Added

- **External extensions.** A language-agnostic adapter runs as a persistent
  subprocess speaking newline-delimited JSON-RPC (`initialize` / `call` /
  `shutdown`, plus inbound `log` / `secret.resolve`). Ships with an
  `extension.json` manifest format, a `.mhl/extensions.lock` allow-list, and
  `mhl extension list | doctor | init | test | package | install`. See
  `docs/site/Docs-Extensions.dc.html`; official packages and their integration
  suites live in `mh-language/mhl-packages`.
- **`goto` target validation.** `mhl lint` now reports a `goto` whose target is
  not a step of the same `workflow`, instead of it only failing at run time.
- **Unknown agent-property lint.** `mhl lint` rejects any `agent { … }` property
  the runtime does not read (e.g. `api_key`, `timeout`, `system_instructions`, or
  a typo), rather than silently ignoring it.

### Changed

- `internal/features/{mcp,a2a}` are now in-process adapters implementing the
  dependency-free `internal/extension` contract; the interpreter no longer imports
  either feature package directly.
- Documentation: the language reference gains an `extension` section framing the
  `extension <kind> <Name>` form; the `pipeline` section documents `workflow`.

## 0.1.0-alpha – 0.5.3-alpha — 2026-08-26 → 2026-08-29

The alpha bring-up series. Capabilities that landed across these tags:

- **Core language** — declarations (`agent`, `prompt`, `memory`, `tool`,
  `pipeline`, `test`), the expression and statement grammar, string interpolation,
  `type` aliases, C-style `enum` + `match` with lint exhaustiveness, a real
  `const` keyword.
- **Operators** — null-coalescing `??`, optional chaining `?.` / `?.[key]`,
  compound assignment `+=`, array collection ops (`map`/`reduce`/`filter`/…),
  object `get`, `equals`, `type_of` / `is_*`.
- **Execution** — pipeline checkpointing and `--resume`, per-execution
  `.mhl/state/<session>/` directories with `--session`, the read-only pipeline
  `context:` accessor, `mem` persistent pipeline variables.
- **Concurrency** — `spawn` / `wait any|N of` for background agent calls, and
  `parallel <Name> { step … }` step groups with an atomic checkpoint.
- **Native operations** — `cmd`, `git`, `fs`, `http` (all verbs + download),
  `json`, `log`, `time`.
- **Agents** — `cli/*` and `ollama/*` engines, `retry` / `cache` / `rate_limit` /
  `fallback` policies, `before:` / `after:` hooks.
- **MCP / A2A** — a Model Context Protocol client (stdio + HTTP, protocol
  negotiation) and an Agent2Agent client (JSON-RPC 0.2.x).
- **Tooling** — `mhl lsp` (completion, diagnostics, signature help), the
  `vscode-mhl` extension, `mhl init` / `run` / `test` / `lint`.

Compare links for the alpha-era entries above are omitted: none of those
`-alpha` tags were ever pushed (only the `v1.4.0-beta.*` series is), so a
`.../compare/vX.Y.Z-alpha...` URL 404s. For the current beta series, compare
the actual tags directly: https://github.com/mh-language/mhl-core-runtime/compare/v1.4.0-beta.2...v1.4.0-beta.24

# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Repository overview

This repo is the implementation of **mhl** (Meta-Harness Language, `.mh`): a declarative
language for describing AI agent pipelines — agents, tools, memory, MCP servers,
prompts, and the pipelines that wire them together. It has seven tracked parts:

- **`src/mhl-runtime/`** — the Go implementation of the `mhl` CLI (parser, interpreter,
  runtime, LSP). This is where nearly all engineering work happens.
- **`src/mhl-vscode/`** — a VS Code extension providing syntax highlighting, diagnostics, and
  completion for `.mh` files; it's a thin `vscode-languageclient` wrapper around `mhl lsp`.
- **`src/mhl-studio/`** — **mhl studio**, a Tauri 2 (Rust) + React desktop app. Its default mode is a
  chat (`src/chat/`): each message is one `mhl run` of `agent/chat.mh` (compiled into the app by
  `src-tauri/src/chat.rs`), whose `Write` step hands it to the coding CLI the user picked (codex | claude | devin |
  antigravity | copilot: one `agent` each, `CoderSelector`/`Coder.call`, modelled on the senpai
  project; `src-tauri/src/agents.rs` lists the installed ones and each CLI's models, `limits.rs` the account's usage limits,
  `src/chat/agents.ts` what the picker offers) in the user's folder and whose `Check`/`Repair` steps require `mhl lint` to pass and the `.mh` files the turn created to follow the skills' project layout (`Layout` in `chat.mh`: kebab-case name, tools under `tools/`; change it with the layout of `mhl-guidelines`); the CLI is given
  the sidecar's path and the skills that sidecar embeds (unpacked with `mhl init` into the app
  cache), and its events (`log: live`) feed the activity list (`src/chat/model.ts`). Checked by
  `npm run agent-check` (lint + tests with a stand-in CLI). A flag of either CLI changes in
  `chat.mh`, and a language change that breaks it is fixed there like a skill's example. Beside
  the chat is a preview of what it wrote, the same components as the Designer mode: a Step Functions-style workflow
  designer (React Flow) synced both ways with a Monaco editor. The toolbar's Packages dialog (`src/packages/`) lists the official and installed packages from `mhl extension list --format json`, installs one, and writes an `extension` declaration from a form built on the package's properties (`renderDeclaration`; inserted by `sync/prompts.ts` `insertDeclaration`). A file whose `extension` has no package gets an Install bar (`src/app/MissingPackages.tsx`): it reads the id out of the lint warning's `mhl extension install <id>` (`src/lib/packages.ts`, so a change to `official.InstallHint`'s wording must keep that command) and runs it with the sidecar (`mhl.rs` `extension_install`). Neither runs a workflow: that is the MCP mode only (`src/mcp/`, `mhl serve mcp`), which draws the workflow with the run on it (`FlowProgressView.tsx`, fed by `progress.ts`: a stdio `tools/call`'s `notifications/progress` — `internal/mcpserver/progress.go`, sent when the request carries `_meta.progressToken`; change its `_meta["mhl.run"]` event and `stepEventOf` together — or an HTTP run's `run/status`). It
  vendors the runtime as a sidecar (`npm run sidecar` → `src-tauri/binaries/mhl-<triple>`) and
  never parses `.mh` itself: the diagram is `mhl graph --stdin`, the editor talks to `mhl lsp`. The text is the source of truth —
  diagram edits become span-based text edits (`src/sync/edits.ts`), so a change to `mhl
  graph`'s JSON (`internal/lang/flow`) must be mirrored in `src/lib/types.ts`. Checks: `npm
  run sidecar && npm run agent-check && npm run typecheck && npm test && npx vite build`, then `cargo clippy
  --all-targets -- -D warnings && cargo test` in `src-tauri` (`.github/workflows/studio.yml`, deliberately outside the release gate: the language must release independently of the studio). Released on its own
  `studio-vX.Y.Z` tags (`src/mhl-studio/release.sh` → `.github/workflows/studio-release.yml`:
  studio.yml's checks via `workflow_call`, a tauri-action build per target, draft release
  published once all uploaded, never "Latest"; unsigned for now). The version lives in
  `tauri.conf.json`, `package.json`, `package-lock.json` and `Cargo.toml` — `release.sh --bump`
  sets all four. `release.yml` drops `studio-v*` refs before GoReleaser. See its README.
- **`src/mhl-packages/`** — the official external extension packages (`mhl.a2a`, `mhl.mcp`, `mhl.state.*`,
  `mhl.data.*`, `mhl.model.*`, `mhl.rag.sqlite-vec`, `mhl.otel`, `mhl.mail.smtp`, `mhl.browser.playwright`), one Go module or Cargo crate each, consumed by the runtime only
  through `mhl extension install` (or `mhl extension bundle`) of a `<name>.tar.gz`. `mhl.a2a`
  and `mhl.mcp` are the only MCP/A2A clients — the runtime's built-ins were removed. `mhl.mail.smtp`
  (kind `mail`, send-only: `send`/`verify`) refuses every recipient its declaration's required
  `allowed_recipients` does not match, before it connects. Every package installs by id (`mhl extension install mhl.mcp`) from
  the runtime's official list; `make test`/`functional-test` in `src/mhl-runtime` run the
  runtime's MCP/A2A tests and samples against the listed release of them. The root `Makefile` (`EXTENSIONS` is the
  distribution list) and `scripts/package_release.py` build the six-platform archives,
  `release.json` and `SHA256SUMS`. Checked by `.github/workflows/packages.yml`, outside the
  release gate like the studio, against the latest *released* runtime
  (`scripts/fetch-runtime.sh`, not `src/mhl-runtime`). CI runs **no Docker**: the live-database
  tests and the service packages' smoke are `make integration MHL=…`, local only. A `smoke.sh`
  exits 77 when the runtime cannot load its package (`mhl.a2a`/`mhl.mcp` on v2.3.0 and older):
  `package_release.py smoke_ran` skips it for a `snapshot`, fails a `packages-v*` release. Released on
  `packages-vX.Y.Z` tags (`src/mhl-packages/release.sh` → `packages-release.yml`, never
  "Latest"); the bundle version is only the tag + its `CHANGELOG.md` section, while each
  package's own version lives in `extension.mh` and `src/main.go`/`Cargo.toml`, which must agree
  (`package_release.py check-versions`). Every archive carries the repository's `LICENSE.md` and the package's generated `THIRD_PARTY_NOTICES.md`: `make notices` after a dependency change (`scripts/third_party_notices.py`, `--check` in CI and `release.sh`); the runtime keeps both on install (`cli.isLicenseFile`). `release.yml` drops `packages-v*` refs before
  GoReleaser. See its README.
- **`docs/site/`** — the public site, deployed as-is to GitHub Pages by
  `.github/workflows/page.yml`. Every page loads `site.css`/`site.js` (tokens, theme, header,
  footer, highlighting, copy); the guides (`Docs-*.dc.html`), playground, download and benchmark
  add their own sheet on top. Every complete program (`data-example`) on the main pages
  (`index`, `why-mhl`, `concepts`, `tour`, `examples`, `reference` — a summary, linked by `mhl
  help` — and `ecosystem`) is linted and tested by `examples.test.cjs` (CI's Go job, with the
  build). `Docs-Reference.dc.html` is the single, canonical language reference. Old URLs
  (`start.html`, `docs.html`, earlier fragments) redirect — the binaries, the extension and
  the README link to them, so never delete a published page. There is no separate wiki; some
  example fields may still be aspirational, not yet implemented — see "Docs vs.
  implementation" below before trusting an example as ground truth.
- **`skills/`** — agent skills teaching models to write `.mh`. Every ` ```mh ` block is a
  complete program checked by `MHL=src/mhl-runtime/dist/mhl skills/check.sh`, not by CI; run
  it and update the matching skill when a language change invalidates what they teach.
  `mhl init` embeds a copy in `src/mhl-runtime/internal/scaffold/skills` (go:embed can't reach
  outside the module): after editing a skill run `make sync-skills` there, or `make test`
  fails (`TestEmbeddedSkillsMatchRepo`).

- **`deploy/container/`** — a Docker Compose recipe for `mhl serve mcp --http` in an
  unprivileged container (no root or capabilities, read-only image and workflows, writable
  `/work` and `/state` volumes) whose only egress is a tinyproxy allowlist
  (`egress-allow.txt`). The image installs a released binary by `MHL_VERSION`; its `mhl` and
  `official-list` stages can be swapped with `--build-context` (a source build). `./check.sh [--local]` asserts each limit against a
  live stack, local only. The same Dockerfile is the published image, `ghcr.io/mh-language/mhl`
  (`X.Y.Z`, and `X.Y.Z-full` with `MHL_EXTENSIONS=all`; amd64 + arm64):
  `.github/workflows/container.yml`, called by `release.yml` after GoReleaser or dispatched with a
  tag (retry, rebuild), builds, runs `smoke.sh` (MCP + A2A from a ConfigMap-like mount, drain),
  scans, pushes and attests; `tags.sh` (`tags_test.sh`) decides the tags. On a change to this
  directory it only builds from source and smokes. It is the one workflow that runs Docker, and
  is outside `gate.yml`. Keep its README, the `#container`
  section of `docs/site/Docs-Servers.dc.html` and the serving skill in step.

A `dotnet/` directory may be present locally but is `.gitignore`d in its entirety — it is not
part of this repository and unrelated to `mhl`.

## Commands

All Go commands run from `src/mhl-runtime`:

```sh
make build            # builds dist/mhl and sample/mhl
make test             # go test ./... with the official packages (MHL_BUNDLED_EXTENSIONS=dist/official-extensions), then third_party/participle's tests
make functional-test  # runs `mhl test` against sample/syntax and sample/features, then `mhl eval` on sample/features/evals, same packages
make regress [BASE=vX.Y.Z]  # this tree's language against a release's (default: the latest v* tag), local only: tools/regress/regress.py builds mhl + tools/regress/probe from both (the release via git archive into dist/regress) and diffs, over every .mh git knows, the skills' and site's blocks and generated edge cases (every operator × value kind, every value method and pure json/time/html op of the base's `lsp/signatures.go`, each logging its value or error), the parsed program, parse errors of broken copies, lint, graph, digests and FindPipeline in process, then run/resume/dry-run/test/eval/serve mcp through the CLI in five passes side by side (the release twice, whose disagreeing lines are masked; this tree with the parse cache off, cold and primed); a difference counts only if two side-by-side reruns repeat it. Exit 1 on any difference not named by an INTENDED entry in regress.py (a deliberate change of output adds one there, beside its CHANGELOG line) or by a NEW_SYNTAX one (the error the base gives sources written in syntax or types added since — a source whose base probe carries it explains every key of that source; dropped once the base has it)
make official-extensions  # downloads the official list's mhl.mcp/mhl.a2a (OFFICIAL_TEST_IDS) into dist/official-extensions (once; kept while the list is unchanged)
make official-list TAG=packages-vX.Y.Z  # repoints the official list at that release, every package of it (tools/official-list); a package it adds or drops also takes or loses its entry in internal/extension/official/about.json (kinds + one-sentence summary, written by hand: TestAboutCoversTheList), which `mhl extension list --format json` (cli/extension_catalog.go, shape pinned by catalogVersion and mirrored in src/mhl-studio/src/packages/model.ts) shows for a package not yet installed; a package it adds that a site or skill example declares also takes an INTENDED entry in tools/regress/regress.py, for the install warning the last release does not give (`make regress` fails without it)
go vet ./...
make release          # cross-compiles linux-amd64, darwin-arm64, windows-amd64
make verify-release   # release + asserts each binary is non-empty
./release.sh --bump vX.Y.Z  # repo-root CHANGELOG.md: "## Unreleased" → "## X.Y.Z — <today>" under a fresh empty "## Unreleased"; no commit/tag (the version is only the tag — Makefile's `git describe` — so no source file holds it)
./release.sh vX.Y.Z [--dry-run] [--no-verify-release]  # cut a language release: refuses without a "## X.Y.Z" CHANGELOG section, runs ci.yml's checks, then pushes the v* tag (→ release.yml)
```

Each product has its own `release.sh` next to it and its own tag: the language here
(`vX.Y.Z`), `src/mhl-vscode/release.sh` (`extensions-vX.Y.Z`), `src/mhl-studio/release.sh`
(`studio-vX.Y.Z`), `src/mhl-packages/release.sh` (`packages-vX.Y.Z`). The step-by-step for all
four — order, version choice, each bump's
quirks, verifying, recovering a failed release — is `docs/RELEASING.md`; keep it in sync
when a `release.sh` or release workflow changes.

Focused iteration:

```sh
go test ./internal/lang/parser/...          # one package
go test -run TestName ./...                 # one test by name, across packages
go test ./internal/cli/... -run TestName -v # one test, verbose
```

CI (`.github/workflows/ci.yml`) runs `go vet ./...`, `make build`, `make test`, then
`make functional-test`, in that order — reproduce locally before pushing.

`internal/lang/parser`'s `TestFixturesParse` fails out of the box (`test/fixtures` doesn't
exist in this checkout) — a pre-existing gap, not something a normal change will have caused.

The built CLI itself:

```sh
mhl init [dir]  # scaffolds a project (internal/scaffold): runnable main.mh (+ a test block), mhlproj.json ({mhl, skills} = this binary's version, a record nothing reads yet), .mhl/skills (embedded copy of skills/mhl-*), AGENTS.md pointing at them, .gitignore (.mhl/state/, .env); never overwrites: an existing main.mh/mhlproj.json aborts before any write, any other existing file is skipped
mhl new <type> [template] [path] [-o <path>] [--force]  # one .mh file from the catalogue embedded in the binary (cli/new.go → scaffold/catalog.go): a template is the file internal/scaffold/new/<type>/<template>.mh, so adding a file adds a template (a new type also takes a line in catalog.go's typeSummaries/typeOrder and in help.go's "new" text); its leading `//:` lines are metadata, stripped from the output (the summary `mhl new list` prints; `//: default`, exactly one per type, is what `mhl new <type>` writes); default output ./<type>.mh, -o a file or a directory, `-o -` stdout, never overwrites without --force; a positional that is not a template name is the output path only if it looks like one (looksLikePath), else an error listing the templates. Every template must pass `mhl lint` (warnings allowed: an uninstalled package) and its own tests with no model/network/package — `TestNewTemplates`; the ones with stand-in agents also run in `TestNewTemplatesRun`. When a language change breaks one, fix the template like a skill's example
mhl new list [type] | mhl new help
mhl run <pipeline.mh> [--workflow <name>] [--input key=value ...] [--resume [--force] [--decision <json> | --from <stage>]] [--format text|json|jsonl] [--dry-run] [--no-cache] [--state-dir <path>] [--env-file <path> ...]  # --state-dir: the root of the run's .mhl/state (execsvc.Request.BaseDir; default "."); --no-cache: no agent reply from `cache:` (interpreter.WithoutAgentCache via execsvc.Request.NoCache; fresh replies still written); --workflow picks the declared pipeline/workflow (default: first entry point; execsvc.Request.Workflow); --format jsonl streams events (cli/run_events.go: run_start, step_start/step_end ← execsvc.Request.OnStart/OnStep/OnStepEnd, guard ← OnGuard, router ← OnRouter, log, result); SIGINT/SIGTERM cancel at the step boundary (checkpoint saved), a second one kills; --resume refuses a checkpoint whose pipeline definition changed shape (digest), --force downgrades to warning; --format json emits one typed result/error object (runtime.StepError / InvalidInputsError feed its kind/step/hint), run output → its `log` field; --dry-run = validate (parse/imports/lint/input contract — presence *and* declared value types, via the shared `execsvc.coerceInputs`) + print static plan via execsvc.Inspect, executes nothing
mhl test <file.mh|dir> [--env-file <path> ...]  # run and test first load ./.env, or each --env-file instead (internal/features/dotenv via cli/envfile.go, before extensions load); an already-set variable always wins
mhl eval <file.mh|dir> [--eval <name> ...] [--repeat N] [--concurrency N] [--cache] [--baseline report.json [--tolerance X]] [-o report.json] [--format text|json] [-v] [--env-file <path> ...]  # runs every `eval` declaration (ast.Eval → ast.ReadEvalConfig, shared with lint/eval.go): each case through interpreter.runWorkflowForTest (as a test's Name.run), scorers per run → interpreter.RunEvals/EvalResult.Summary; cli/eval.go writes the versioned JSON report (round4 means, judged against threshold and baseline as rounded); agent cache off (WithoutAgentCache) unless --cache; non-zero exit below a threshold, on a regression or an eval that cannot run. Evals are never merged through imports and are skipped by DefinitionDigest; mhl run/test/serve ignore them
mhl lint [--fix [--dry-run]] [dir]  # --fix rewrites the deprecated spellings in place before linting (cli/lint_fix.go → lint.Fix, lint/fix.go): span edits from the file's own AST positions and parser.Tokens, never a reprint — property hooks → `on <event>`, `description:` → `///`, `Router.delegate` → `.run`, a wait's `timeout:`/`on_error: "collect"`, `checkpoint:` removed, the twin names `not_equal` → `are_not_equal` and `fs.list` → `dir.list` (`lint/traps.go` `deprecatedName`); `repeat:`/`context:`/`spawn:` are never rewritten. The result must parse and gain no lint error, or the file is left alone; the CLI names each workflow whose DefinitionDigest the rewrite changed. A new deprecation with a mechanical rewrite takes a case there, a row in the site's `#deprecated-spellings` table and in the `mhl-language` skill's
mhl graph <file.mh> [--stdin] [--merged [--root <entry.mh>]]  # --merged: each partial workflow from all its fragments in run order (flow.BuildMerged; members from another fragment carry `file` = its abs path, spans index that file — the studio's sync/edits.ts `localGraph` drops them so edits stay single-file); JSON control-flow graph for editors/visual tools, e.g. src/mhl-studio (internal/lang/flow): nodes (with each step's `callSites`)/edges — plus each `tool`'s methods (args, returns, header/body spans) and `Name.` call sites — with byte spans from the AST's parser-set Pos/EndPos (`parser:"" digest:"-"`, so DefinitionDigest is unchanged); flow.GotoTargets/AlwaysDiverts are the one copy execsvc.Inspect and lint use
mhl lsp        # LSP server over stdio, used by mhl-vscode
mhl serve mcp [dir]                 # workflows as MCP tools (stdio JSON-RPC)
mhl serve mcp --http [--addr h:p] [--token t] [--state-dir path] [--principal-header h] [--drain-timeout d] [--max-concurrent-runs n] [--single-replica] [--workflows-pack file] [dir]  # ... over Streamable HTTP (POST /mcp; GET /healthz, /readyz, /metrics); --single-replica (or MHL_SERVE_SINGLE_REPLICA) is required to start with a non-cas `extension state`; --workflows-pack (MHL_SERVE_WORKFLOWS_PACK, key in MHL_SERVE_WORKFLOWS_KEY, unset from the env before anything runs) loads the program from an encrypted DMPK v2 pack (`internal/pack`) in memory only — `execsvc.ParseFS`/`LoadFilesFS` → `interpreter.NewImportCacheFS`, whose read func replaces os.ReadFile for imports/prompts/skills/schemas; [dir] is then only the root a schema's path is composed under
mhl serve a2a [--addr h:p] [--token t] [--principal-header h] [--public-url u] [--drain-timeout d] [dir]  # workflows as A2A skills (HTTP JSON-RPC); GET /healthz, /readyz, /metrics and the drain are a2aserver/ops.go; a task belongs to the principal that sent it (`findTask`), tasks are in memory only (one replica); same bearer/principal-header/Origin/body-cap guard as `serve mcp --http` (a2aserver.Config, security.go); the guard's principal reaches the task's run as `context.principal` (execsvc.Request.Principal)
mhl pack <dir> -o <file> [--new-key]  # seal a workflow dir into a DMPK v2 pack (cli/pack.go → pack.Seal); key in MHL_SERVE_WORKFLOWS_KEY or --new-key (printed as the only stdout line); skips hidden entries, errors on symlinks, verifies via execsvc.ParseFS/LoadFilesFS before an atomic 0600 write
mhl cron add <expr> <file.mh> [--workflow W] [--input k=v ...] [--env-file p ...] [--name id [--replace]] [--state-dir p] [--catch-up once|skip] [--pin] [--no-install]  # schedule on this machine (internal/features/cron + cli/cron.go; docs/MHL-CRON.md): the system runs one entry, `mhl cron tick`, every minute (user crontab line ending `# mhl-cron` on Linux, launchd agent io.github.mh-language.mhl.cron on macOS, Windows refused); the tick (cron.Decide, a pure function of the job and the clock) spawns `mhl cron run <id> --scheduled t` detached for each due job; a run takes the job's flock, chdirs to the add's dir, restores its PATH, checks DefinitionDigest, then calls runPipeline (--format jsonl) into ~/.mhl/cron/<id>/runs/*.jsonl, whose last line is the outcome. add validates like --dry-run (+ refuses Pipeline.CanPause and a broken project extension); tests swap the backend/clock/spawn with export_test.go's SetCron; `make cron-test` installs the real scheduler (local only)
mhl cron list|run <id>|logs <id>|remove <id>
mhl version    # or --version / -v
```

The "serve" adapters share `internal/execsvc` (the reusable run core: `execsvc.Run(Request) →
Result`, `execsvc.Load(dir)` for a directory of workflows). `internal/mcpserver` puts one MCP
tool per pipeline/workflow on top (`tools/call` → `execsvc.Run`, `inputSchema` ←
`runtime.Pipeline.InputSchema()`, `description` ← the `///` lines above the declaration
(`parser/decldocs.go` → `ast.Pipeline.Doc`/`PipelineAlias.Doc`, `digest:"-"`; `ast.Pipeline.Description()`
falls back to the deprecated `description: "..."` property, `lint/description.go`), else generic); its `server.dispatch(ctx, *session, rpcMsg) *rpcMsg` is
transport-independent — `Serve` (stdio, `server.go`) and `ServeHTTP` (Streamable HTTP,
`http.go`: `POST /mcp` — plus `POST /mcp/<method>` thin wrappers so an external policy
engine can gate one method, body `method` still authoritative — JSON responses only,
`Mcp-Session-Id` sessions + the stateless `_meta` form; a `TokenVerifier` (`verifier.go`:
static token, or `--principal-header` trusted-header) yields a principal that keys run
ownership via `httpServer.ownerOf`, else the Phase-0 session hash; loopback-`Origin` guard)
both drive it. HTTP-only, in
`runs.go`: `run/start`/`run/status`/`run/resume`/`run/cancel`/`run/list`/`run/logs` — async
execution (returns a `runId`, poll for current step / `reached` steps / final vars) for
workflows too long to hold a `tools/call` open; backed by `execsvc.Request.OnStep`. Because
this family is HTTP-only, the HTTP transport sets `server.asyncRuns`, so `initialize` /
`server/discover` advertise it under `capabilities.experimental["mhl.run"]`
(`{version, methods}`) and each `tools/list` entry gets `_meta.mhl.run`; stdio has neither.
Because a stock MCP client (VS Code, Claude Desktop) can only call `tools/call`, the HTTP
`tools/list` also carries six `mhl_run_*` **control tools** (`runtools.go`): `serveMCP`
rewrites a `tools/call` on one of those names to the matching `run/*` method
(`bridgeRunToolParams` maps params + carries `_meta` across) before the drain/slot/routing
logic, then `asToolResult` re-frames the reply as a `CallToolResult` (status object →
`structuredContent`). Adding/renaming a `run/*` method → update `asyncRunMethods` **and**
`runToolMethod` in `runtools.go`. Read-only detail is exposed as MCP **resources**
(`resources.go`, `resources` capability, both transports): `resources/list` +
`resources/read` for `mhl://workflow/<name>` (a manifest projected from
`runtime.Pipeline` — steps, inputs, checkpoint, declared deps — so it can't drift; the `.mh`
source is deliberately never served), and HTTP-only `mhl://run/<id>/{logs,result}` (owner-gated
like `run/status`); `dispatch` serves the `workflow` URIs, `serveMCP` splices in the `run`
ones and `asToolResult` adds `resource_link`s to a bridged reply. `run/resume` continues
a stopped run from its checkpoint — per-step checkpointing is on by default
(`runtime.DefaultCheckpointConfig`, applied in `PipelineFromAST`), so the `checkpoint { ... }`
block is optional and only needed to override a field (`ttl`) or opt out entirely
(`checkpoint: { enabled: false }`) — or a run suspended by the
`pause(reason?)` builtin (the HITL primitive — a gate step calls `pause("awaiting …")`, the
run parks in `state: "paused"` / `resumable: true` with its subtree kept, then
`run/resume {runId, arguments}` re-enters that step with the decision merged in; `pause`
writes its own checkpoint even when the block is disabled, and it is a control signal
like `break`, not a catchable error like `fail()`). A **typed gate**, `var d = pause(reason, decision: T)` (`interpreter/gate.go`), returns
the decision a resume passes instead: the pause signal carries a `runtime.Gate{Step, Index, Type}`
(Index = ordinal of the step's gated pauses, counted per step execution), persisted as
`Checkpoint.Gate` and surfaced as `execsvc.Result.Awaiting` (T as JSON Schema via
`Pipeline.TypeSchema`) → `awaiting` in `--format json`/jsonl, `run/status`, paused `tools/call`.
`execsvc.Request.Decision` (`mhl run --resume --decision`, `run/resume {decision}` —
prevalidated by `execsvc.CheckDecision` so the run stays paused) is checked against the
checkpoint's gate before any hook runs (`*execsvc.DecisionError`) and handed to that one gate
via `interpreter.WithGateAnswer` — consumed once, so a later gate pauses again. Re-entry replays
the step's earlier gates: a pause carries the answers that execution already returned
(`runtime.Gate.Answered`), and `GateAnswer.Replay` (re-coerced by `execsvc.replayOf`) hands
each back to its index. Test mode:
`Name.run(decisions: [...])`. `lint/gate.go` checks T and refuses a gate in a `loop`; flow
lists a step's gate types in `Node.Decisions`. Signal path: `interpreter.pauseSignal`
→ `IsPause` → `runtime.PauseSignal` → `RunResult.Paused` / `LoopResult.TerminalReason
"pause"` → `execsvc.Result.Paused` → `mcpserver` `state: "paused"`. Via
`execsvc.Request.{Session,Resume}`; `--state-dir` / `MHL_SERVE_STATE_DIR` makes that run
state outlive the process (else a per-process temp dir), or a single
`extension state <Name> [from "<id>"] { ... }` declaration (legacy kind name `store` still
accepted, both in the declaration and from an older package — `cli/storext.go`'s
`lookupStateExtension`) in the serve dir routes all durable state
(sessions + `run/*` checkpoints/owner) through that extension instead — `cli/serve.go` binds
it host-side (`storext.go`), `mcpserver`'s `ext*` adapters (`extstore.go`) wrap it as the
`KVStore` the `SessionStore`/`CheckpointStore`/`runtime.StateStore` seams speak; the run
*registry* stays in-memory per pod. A caller `--state-dir` also swaps the in-memory
`SessionStore` for `diskSessionStore` (`store.go`: one JSON file per id under
`<state-dir>/.mhl/state/sessions/`), so an `Mcp-Session-Id` minted on one replica resolves on
any other without a forced re-`initialize`; no `--state-dir` keeps `memSessionStore`. When `h.cps.Shared()` (a caller `--state-dir` or an
extension state), `execRun` publishes a `RunStatusRec` per `OnStep` and `reconstructRun`
falls back to it (no checkpoint yet) so another replica's `run/status` sees a `working` run
it never started (marked `remote`, re-read each poll); `run/cancel` for a `remote` run writes
a `cancel` flag the owning replica polls (1s `watchRemoteCancel` + step boundary) →
distributed cancel. When the shared store is an `extension state` that advertised the `cas`
capability (`LockingKVStore`: `PutIfAbsent`/`CompareAndSwap`), `httpServer.lock` (`runlock.go`)
is a coarse per-run lease — `execRun` `acquire`s `run/<id>/lock` and heartbeats it
(`runLockTTL` 30s, renew at `/3`). Each acquisition carries a random `token` in the lease
record (kept per-runID in `runLock.tokens`); `renew`/`release` act only on that exact
acquisition, so a stale holder that lost the lease cannot renew or delete a successor's — and
`release` is a conditional `CompareAndSwap` to an expired tombstone, never an unconditional
`Delete`. A confirmed lease is a hard precondition: an `acquire` **error** fails the run
("could not acquire run execution lease"), it does not proceed uncoordinated; `heartbeatLock`
(`heartbeatDecision`) `cancel()`s the run when the lease is lost **or** when renews have failed
long enough that it is within one heartbeat of expiry (stop before, not after, two writers
become possible). `peek` returns `lockUnknown`+err on a store read failure, distinct from
absent/expired: `runResume` refuses ("cannot verify … lease"), `markIfLeaseExpired` leaves the
run `working`. A second replica's `execRun`/`runResume` for the same `runId` is refused
("executing on another replica"); a genuinely lapsed lock is taken over by `CompareAndSwap`;
`markIfLeaseExpired` makes a `remote` `working` run with an absent/expired lock report
`failed`+`resumable` (takeover is an explicit `run/resume`, never auto). A `Store` without
`cas` is a startup **error** unless `--single-replica` / `MHL_SERVE_SINGLE_REPLICA`
acknowledges a one-writer deployment (`h.lock == nil` then); plain `--state-dir` (no `Store`)
is unchanged. Still not fenced (a stale holder can write a checkpoint — a later increment).
Each run is owned by its caller (`httpServer.ownerOf` —
the `--principal-header` principal hashed, else sha256 of the Mcp-Session-Id);
`run/{status,resume,cancel,list,logs}` only act for that caller — a non-owner gets "unknown
runId". A principal-owned run persists its owner (`CheckpointStore.WriteOwner`), so after a
restart `reconstructRun` hands it back only to that principal; a session-hash owner is not
persisted and the first caller to name the (unguessable) runId reclaims it. End-to-end request flow for all
modes (stdio, HTTP sync, HTTP async, resume) with sequence diagrams:
`internal/mcpserver/FLOW.md`. `internal/a2aserver`
puts one A2A skill per workflow on top
(`message/send` starts a task, `tasks/get`/`tasks/cancel` drive it; skill + inputs are named
explicitly in `message.metadata.skill` / `.input`). Both dispatched from `internal/cli/serve.go`.
A stage is declared only on a `partial` fragment's header (`partial workflow X stage Name {`,
`ast.Pipeline.Stage`; lint `lint/stage.go`: only on `partial`, no name clash, consecutive
fragments). `parser.expandStages` tags every member of that body (`Step.Stage` /
`ParallelGroup.Stage`, `digest:"omitzero"`) and records the stage in `Pipeline.Stages` (span,
member order; `digest:"-"`) — so everything that walks `Body` (runtime, lint, interpreter,
checkpoints) sees plain members. The runtime calls it a *named stage* (`Pipeline.StageOf`/
`StageEntry`/`NamedStages()`) since `runtime.Stage` already means a unit of execution;
`Runner` maps `goto <stage>` to its first member (`StageTarget`), and `Runner.WithResumeFrom`
(`execsvc.Request.From`, `mhl run --resume --from`, MCP `run/resume {from}`; refused up front as
`*execsvc.ResumeFromError`) re-enters a stage at `StageEntry` with the checkpoint's vars, dropping
a pending gate; `execsvc` emits `stage` in
`StepContext` and `Request.OnStages` feeds jsonl/`run/status`; flow projects
`Workflow.Stages` + `Node.Stage` (studio draws ELK compound boxes, `elk.json.edgeCoords:
ROOT`).
A pipeline/workflow body property (`checkpoint`, `spawn`, `repeat`, `context`, `description`,
`output`) is declared once in `ast.PipelineBodyProperties` (`internal/lang/ast/pipeline.go`);
`lint.checkPipelineProperties` and `internal/lsp/properties.go` both derive from it, so adding
one is that entry plus its value-reading case in `runtime.PipelineFromAST`.
A pipeline/workflow may also carry a typed signature, `workflow X(req: In): Out` (`ast.Pipeline.Param`
/`Returns`, projected onto `runtime.Pipeline.InputParam`/`OutputType`): the param type's fields
become `Pipeline.Inputs` (so `ValidateInputs`/`InputSchema`/coercion are unchanged) but are bound
as one object by `Pipeline.BindInputs`; `Out` requires an explicit `output:` (lint
`checkPipelineSignature`) and `execsvc` checks the projection → `runtime.OutputContractError`;
`Pipeline.OutputSchema()` feeds MCP `outputSchema` (enum variants filled in at any depth from
`Pipeline.Enums`). The param is read-only: `interpreter.pipelineConstNames` and
`lint.checkConstReassign` seed it as a const. Shape fields may be optional (`base?: T`,
`types.Type.Optional`). `path`, `url`, `datetime` and `date` are refined strings and `int` (spelled `integer` too; `float` is `number`) a refined number (`types.Type.Format`, `types.Path`/`URL`/`Datetime`/`Date`/`Int`):
`Equal`/`CheckType` ignore the format, so they never separate two types statically; `Check`
(and `Coerce`) validate through `checkFormat` — a `url` (scheme + host, value never echoed), a
`datetime` (RFC 3339 with offset), a `date` (`YYYY-MM-DD`), an `int` (no fraction), never a `path`; `String` and
`JSONSchema` (`"format"`: `"path"`/`"uri"`/`"date-time"`/`"date"`) carry it to `--dry-run`,
`mhl graph` and `inputSchema`, where the studio's `src/mcp/schema.ts` (`SchemaField.format`; a field is a scalar, a `list`
with its `item`, an `object` with its `fields`, else `json`) feeds `src/mcp/FieldInput.tsx`, one
control per kind: a `path` gets file/folder pickers, a `datetime`/`date` a calendar. The form
keeps one string per field (a list's or object's is the JSON of its draft); `coerce` types it. New AST fields are tagged `digest:"omitzero"` so unused ones don't change
`DefinitionDigest` (pinned by `TestDefinitionDigestUnchangedByOmitzeroFields`). Its encoding is
the checkpoint contract: `digest_oracle_test.go` keeps the reflective implementation it
replaced (a per-type field plan, `digestFieldsOf`, plus a buffered writer) and demands the same
bytes for every pipeline/workflow/alias of the repository.

VS Code extension, from `src/mhl-vscode`. Like the studio's sidecar, it vendors the runtime:
`scripts/vendor-runtime.mjs --target <vscode-target>` builds package.json's `"mhlRuntime"` tag
(a released `vX.Y.Z`, via `git archive`; `--source` builds the working tree instead) into `bin/`
(`mhl[.exe]`, `mhl.json` {target, version}, LICENSE/THIRD_PARTY_NOTICES), and `vsce package
--target` carries it. The extension (`serverPath.ts`) starts `mhl.serverPath` if set, else
`bin/mhl` when `mhl.json`'s target matches the host, else `mhl` on `PATH`:

```sh
npm install
npm run compile   # esbuild bundle to out/extension.js
npm test          # node --test test/*.test.mjs (serverPath.ts, vendor-runtime.mjs)
npm run watch
npm run vendor -- [--target darwin-arm64] [--source]   # needs go
npx @vscode/vsce package [--target darwin-arm64]       # .vsix (universal = no bin/)
```
Open `src/mhl-vscode/` in VS Code and press F5 for an Extension Development Host.

The extension ships on its own version and tag, not the runtime's: pushing
`extensions-v<version>` (must equal `package.json`'s version) runs
`.github/workflows/publish-extension.yml`, which builds one VSIX per platform target (matrix ↔
`goTarget`, checked by `test/vendor-runtime.test.mjs`) plus a universal one without `bin/`, and
publishes them all to the VS Marketplace via Trusted Publishing (OIDC, no stored PAT) and to Open
VSX (`OPEN_VSX` secret). `release.yml`'s VSIX (for install.sh) stays universal. The Marketplace
policy names that workflow file, so renaming it means updating the policy.
`src/mhl-vscode/release.sh --bump X.Y.Z [--runtime vA.B.C]` sets package.json/lock, renames the
CHANGELOG's `## Unreleased` to `## X.Y.Z` and optionally pins `mhlRuntime` (no commit); then
`src/mhl-vscode/release.sh [X.Y.Z] [--dry-run]` cuts that tag: it checks package.json/lock/CHANGELOG
agree, the tree is clean and in sync with `origin/main`, `mhlRuntime` is a tag on `origin`,
packages (universal + host target) with the workflow's pinned `vsce`, then pushes the tag — it publishes nothing itself.

## Architecture — `src/mhl-runtime`

`internal/` is split into four groups with a strict, one-way dependency order (see
`src/mhl-runtime/README.md` for the full rationale):

| Group | Answers | Depends on |
|---|---|---|
| `internal/lang/` | What is valid `.mh` syntax, and what does it parse into? | nothing else here |
| `internal/engine/` | How does a parsed program actually run? | `lang`, `features` |
| `internal/features/` | What can a `.mh` program *do*? | `lang/ast` (a few packages only) |
| `internal/cli/` | How is this invoked from a terminal? | `lang`, `engine`, `features` |

`features` packages never import `engine` or `cli`; `engine` never imports `cli`. Most
`features` packages (`memory`, `tools`, `nativeops`, `traffic`, `auth`, `adapters`) have no
idea `.mh` exists at all — they're plain Go APIs the interpreter calls into.

Key packages:

- **`internal/lang/ast`** — the parsed program's Go types. Participle struct tags on each
  node (e.g. `` `parser:"'agent' @Ident?"` ``) *are* the grammar — reserved keywords live next
  to the node they introduce (`agent.go`, `pipeline.go`, ...), not in a separate keywords file.
  `literal.go` holds the shared "unwrap a bare literal" readers (`StringValue`, `BoolValue`,
  `DurationValue`, `BareObject`, ...) that every declaration's static config (an agent's
  `command:`, a pipeline's `checkpoint: { ttl: 7d }`) is read through outside the interpreter's
  full expression evaluator.
- **`internal/lang/parser`** — lexer + compiled Participle parser (`Parse`/`ParseExpr`).
  The lexer (`lexer.go`) is hand-written: nine rules tried in order, first match wins.
  `lexer_oracle_test.go` keeps the regular expressions it replaced as the oracle and checks it
  against them, token for token, on every `.mh` file of the repository plus a fuzz target
  (`go test -fuzz FuzzLexerMatchesRegexOracle`). Change a rule in both, or the test fails. Each
  grammar is built on its first use (`sync.OnceValue`). That is never, in a run whose files all
  come from the parse cache. `ParseCached(path, src)` (`cache.go`) is `Parse` through that
  cache. It is used by every file the run path reads from disk: `execsvc` Run/Inspect/ParseDir,
  the interpreter's imports, and `mhl test`/`eval`/`cron`. It is never used by lint, the LSP,
  graph or the playground. It is also never used by `ParseFS`/`NewImportCacheFS`: a pack's
  program must stay in memory, which `TestLoadFilesFSWritesNoParseRecord` and
  `TestImportCacheFSWritesNoParseRecord` check.
  - Records sit under `MHL_PARSE_CACHE` (default `<UserCacheDir>/mhl/parse`, `off`; off under
    `go test` unless set, via the `test.v` flag, and on Windows).
  - A record is `<sha256(binary, abs path)[:16]>-<sha256(version, binary, source)[:32]>.json`.
    Writing one removes its slot's older records and, once per process, any record older than
    30 days.
  - A record is the program as encoding/json writes it. Sources that are not valid UTF-8 are
    skipped. Reading a record back calls `linkShared`, which shares `Tool.Methods` and a hook's
    first param again, as `Parse` does.
  - `TestCacheRecordRoundTrip` round-trips every repository source and compares what is shared:
    a new pass that shares a node links it in `linkShared`.
  The reflective post-parse passes (shorthand, destructure,
  gate docs, spread, spawn) descend only into `walkFields(t)`, a per-type cache of the fields
  that can hold a node. A new pass that acts on a type of its own adds it to
  `walkfields_test.go`'s `actedOn`.
  participle itself is a patched copy of v2.1.4 in `src/mhl-runtime/third_party/participle`
  (its own module, wired by a `replace` in `go.mod`). It carries two `mhl patch` changes: tag
  lexers cached per struct field, and lookahead branches reused. Its README says what was copied
  and how to update it. Its tests (upstream's + `mhl_patches_test.go`) run in `make test` and in
  CI's gate step of the same name. `go test`/`go vet ./...` from `src/mhl-runtime` skip that
  directory, and upstream's tests do not pass `go vet` (bare struct tags), so vet is not run
  there.
- **`internal/lang/lint`** — static analysis (broken imports, undeclared agents, misconfigured
  config) shared by `mhl lint` and diagnostics published by the LSP. A `Finding` is an error
  unless `Severity: SeverityWarning`: a warning is listed by `mhl lint`/`--dry-run`, shown as
  LSP severity 2 and `mhl graph`'s `"severity": "warning"`, but fails nothing (e.g.
  `lint/stage.go` `checkStageEntries`: a `goto` into another stage past its first member).
  `make functional-test` runs `mhl lint sample/` before the tests.
  Checks run on the entry file merged with its imports; `loadModule` stamps each module's AST
  positions with its file (`stampFile`), and every finding takes its file from the position
  (`fileAt(file, pos)` — use it for a new `Finding`, never a bare `File: file`), so a module's
  finding names the module, not the importer. `lint.Dir` drops exact duplicates; the LSP
  (`diagnostics.go`) puts a finding from another file on line 1 with `file:line:` prefixed.
- **`internal/engine/interpreter`** — the tree-walking evaluator. `eval.go` is expressions;
  `exec.go`/`RunStep` is statements; `agent.go`/`memory_ops.go`/`prompt_ops.go` dispatch
  `Agent.run(...)`/`Memory.method(...)`/prompt rendering; `tool.go`'s `nativeOpCall` dispatches
  the reserved native namespaces (`cmd`, `git`, `fs`, `http`, `json`, `log`) a `tool` method
  body or any expression position can call. This is the one package where `lang` and
  `features` meet.
- **`internal/engine/runtime`** — pipeline execution order, `loop pipeline`'s repeat policy,
  and checkpoint persistence for `--resume`. Knows step *names* only, not step behavior.
  `pipeline` and `workflow` are one node (`ast.Pipeline.Kind`) and run identically here —
  `goto` works in both; `internal/lang/lint` (`checkPipelineGoto`) is what rejects `goto`
  outside a `workflow` and validates the target step exists. An `entry route Name(p: T)`
  (`ast.WorkflowRoute.Entry`) is a workflow's starting point: `PipelineFromAST` prepends a
  stage named after the route (`Pipeline.EntryRoute`), `interpreter.RunStep` evaluates it via
  `execEntryRoute` with `p` bound to the input of that name, and its arm's goto picks the
  step; lint `checkEntryRoutes` (one per workflow, input name+type, no step-name clash);
  `mhl graph` makes its arms the `$start` edges (kind `route`, `Route.entry`). `Runner.Run` / `LoopRunner.Run`
  take a `context.Context` first arg, checked at each step / iteration boundary; `StepFunc` is
  `func(ctx, step, *RunContext) error`. `interpreter.RunStep` takes that ctx too and sets it as
  `evalCtx.goctx`, so a run-level cancel also aborts a blocking call already in flight — an
  agent subprocess/HTTP call, a `cmd`/`git`/`http` native op, an extension call (`goctxOf(ctx)`
  everywhere those are issued). `RunTests` and direct interpreter-test calls pass no ctx;
  `goctxOf` normalizes nil to `context.Background()`. A step's (or a `parallel` group's)
  optional `timeout <dur>` header clause (`ast.Step.Timeout`, projected onto
  `runtime.Pipeline.StepTimeouts`) is enforced in `runner.go`'s `execStage` via
  `context.WithTimeout` on that one step's ctx; an expiry wraps `runtime.ErrStepTimeout` and
  flows through `saveCancelCheckpoint` (resume point written when checkpointing is on), i.e.
  it fails the step like `fail()` — per attempt, deadline never persisted.
  `lint.checkPipelineStepTimeout` rejects a non-positive value. A `parallel` group may end
  with `merge (param) { ... }` (`ast.ParallelMerge`): `runtime.runMerge` runs it after the
  barrier through the same `StepFunc` under the step name `<group>.merge`
  (`ast.MergeStepName`; `interpreter.findStep` resolves it, `Stage.Merge`/`MergeParam`
  carry it), with param bound read-only to `{branch: vars}`; a var two branches wrote
  differently must be assigned there or the group fails. A `goto`/`complete()` in it is
  returned unwrapped and handled by `Run` like one ending a step (`break`/`pause()` are
  refused); `flow` takes the group's edges/`fallsThrough` from the merge body. It is not in
  `Pipeline.Steps` / `RunResult.Executed`. Lint: `lint/merge.go` (`checkParallelMerges`;
  `checkDiscardedResults` flags a bare `name.trim()`-style call, a no-op since values never
  alias; `lint/traps.go` holds the other habits of other languages: `continue`, a `break` in a `for`/`while`, a tool method's named argument out of position — from `run_calls.go`'s walk — and `fail()` in an agent's `after`); `pipelineMemberSteps` includes the merge (`mergeParam` adds its param to scope).
  A group may also declare `var`s before its branches (`ast.ParallelGroup.Vars`,
  `Stage.Vars`): `runParallelStage` seeds them via `Pipeline.GroupVarsInit` (set by execsvc
  and `interpreter/test_run.go` to `interpreter.EvalGroupVars` — the runtime can't evaluate
  expressions; a group with vars and no init fails) each time the group starts, before the
  fork, and deletes them when it ends; lint puts them in scope via `groupScope`. The merge
  param is optional (`merge { ... }`, `Stage.MergeParam ""`).
  A bare `recv.append(x)` statement is sugar for `recv = recv.append(x)`
  (`interpreter.appendSugar`, mirrored by `lint.appendSugarTarget` for const/input checks).
  What is assignable (`x`, `self.x`, `base.x`, each with any `.field`/`[i]` chain) is one
  shared definition, `ast.AssignTarget`: the interpreter (`execAssign` → `writePath`, in
  place) and lint (`checkAssignTarget`) both call it, each resolving `base` against its own
  scope. A pipeline-level `input`/`const`/`var`/`mem` name declared twice, across fragments
  included, is `ast.Pipeline.Rebindings`: `lint/rebind.go` reports it, `runtime.FindPipeline`
  refuses to run it. A `loop pipeline`/`loop
  workflow` declaration may also carry a `max <N>` header clause (`ast.Pipeline.Max`,
  `loop workflow Refine max 3 { ... }`) — pure sugar for `repeat { max_iterations: N }`,
  projected onto `runtime.Pipeline.MaxIterations` in `PipelineFromAST` (an explicit
  `repeat` block's `max_iterations` still wins). `lint.checkLoopMax` rejects a non-positive
  value, use without the `loop` prefix, and use alongside `repeat { max_iterations }`.
  The alternative to those literal clauses is a `limits Name { iterations, timeouts: { default,
  <name> } }` declaration (`ast.Limits`, each value a literal or `env("NAME", default)` read by
  the shared `ast.ReadLimits`), applied by a `limits Name` header clause (`Pipeline.Limits`) and
  named by `timeout Name.timeouts.<entry>` (`Step`/`ParallelGroup.TimeoutRef`, `ast.LimitRef`);
  all three AST fields are `digest:"omitzero"`. Only `runtime.applyLimits` (from `FindPipeline` and
  `pipelineFromAlias`, after `PipelineFromAST`) reads the environment, once per resolution and only
  for values used; a literal `max`/`timeout` wins; it fills `StepTimeouts`/`MaxIterations` and
  `Pipeline.LimitSources` (dry-run). Lint: `lint/limits.go`; LSP/graph/studio never read the env.
- **`internal/engine/value`** — value vs. reference semantics. Plain `[]any`/`map[string]any`
  are values: `interpreter.evalPostfix` returns `value.DeepCopy` of any variable read, so names
  never alias (writes go through `execAssign` on the stored value). `ref { ... }` / `ref (expr)`
  (`ast.RefExpr`) builds a `*value.Ref` (ID + Fields), shared by pointer; `applyTrailers`/index
  helpers/`callValueMethod` `unref` it. Identity is persisted: `RedactVarsForCheckpoint` runs
  `value.EncodeRefs` and `RehydrateVars` runs `value.DecodeRefs` (StateSchemaVersion 2), so both
  the disk store and an `extension state` keep it. A Ref never leaves the interpreter: native-op/
  extension args (`callArgs.materialized`), `memory`/`mem` writes and execsvc results
  (`publicVars`) are `value.Materialize`d; `Ref.MarshalJSON` covers json.Marshal paths.
  `parallel` branches get `value.CloneRefs` copies and `runtime.mergeRefFields` merges them by
  ID + field (same field, different values → conflict). `obj with { field: value, ... }`
  (`ast.Postfix.WithTail`/`ast.WithOp`, `interpreter.evalWithTail`) copies `obj`
  (`value.DeepCopy`, so a `ref`-typed field keeps its shared identity the same way any other
  object-literal field does) and overrides the listed fields on that copy — added as a field on
  `Postfix` rather than a new `Unary.Operand` wrapper type specifically so `DefinitionDigest`
  (`runtime/digest.go`) stays byte-identical for every program that doesn't use it (`digest:
  "omitzero"` alone isn't enough once a *wrapper* type is introduced between two already-hashed
  fields — the wrapper's own field name changes the hash regardless of omitzero on its contents).
  On a declared extension's name the same `WithTail` builds an `*extensionClient`
  (`interpreter/extension_client.go`, from `evalPostfix`): the declaration's properties with the
  overrides, resolved there and checked by `Registry.Check` (no Bind); `applyTrailers` sends its
  methods to `callExtension`. It may hold credentials, so `refuseClient` guards every way out of
  local scope (pipeline/`mem` state, `ref`, field writes, tool returns, native/extension args,
  `break`/`pause`, `output`): a new one must call it. Lint: `lint/extension_client.go`, which
  also warns on a declaration property that reads its caller's scope. LSP: `clientVarSymbols`,
  `blockWith`.
- **`internal/execsvc`** — `Run(Request) (*Result, error)`: the reusable "run a pipeline,
  get a structured result" entry point extracted from `cli.runPipeline`. `internal/cli`'s
  `run` and (later) the MCP/A2A server adapters call it. `Request.Context` carries the
  cancel/deadline; the caller owns `interpreter.SetSessionExtensions`.
- **`internal/extension`** — the extension contract (`Extension`/`Instance`/DTOs, dependency-free so
  lint and the LSP can import it) and the per-execution `Registry`. Providers carry an `Origin`
  (`builtin` < `bundled` < `project`): for a kind only the most explicit origin answers a declaration
  without `from` (`Registry.servingLocked`), and an extension with a less explicit one's ID replaces it.
  The runtime registers **no** built-in (`extension.RegisterBuiltin` is only used by tests' fakes,
  e.g. `lsp/fakeext_test.go`'s `queue` kind): `mcp`/`a2a` are the official packages. `Registry.Resolve` applies the spec's
  property rules before `Bind`: the property set itself (`CheckDeclared`: an undeclared property is an
  error, worded by `UnknownPropertyMessage`, which lint's `checkExtensions` reports too),
  `PropertySpec.Values` (`CheckValues`) and `Sensitive`/`SensitiveKeys`
  (registered via a host that is a `SecretRegistrar`). Before that, `interpreter.requireCredentials`
  (also an agent's `command`/`args`/`env`/`cwd`/`log`) fails closed on each `env("KEY")` without a
  default (`ast.CredentialReferences`) and masks it (`auth.Resolve`), unless the call passes the
  literal `sensitive: false` (`auth.ResolvePlain`: required, masked only by the name rule).
  `external/` runs out-of-process extensions:
  `Discover` resolves the lock entries without hashing; `Set.Load(uses)` hashes what a program declares (once per process, `sync.Once`; across processes `verifycache.go` skips the hash while a record of this user's (`MHL_EXTENSION_VERIFY_CACHE`, default `<UserCacheDir>/mhl/extension-checks`, `off`) stamps every file unchanged — size, inode, ctime, settled 2 s; Windows always hashes; doctor/list never read it; `manifestcache.go` keeps each parsed manifest the same way under `manifests/`, for `Discover` and `SpecFor`/`Providers` only; both, and the parser's cache, share `internal/usercache`: `Dir` (env → dir, none where owners can't be checked), `Trusted` (regular, this user's, not group/other-writable), `Write` (temp + rename, 0600, encodes only once the temp file exists), `Prune`)
  (`interpreter.CheckSessionExtensions`, called by `execsvc.Run`/`Inspect`/`loadFiles`, `RunTests`,
  `RunEvals`; `storext.go` and `telemetry.go` pass their own `extension.Use`) and `External.process`
  starts nothing unverified. `Discover` reads the project lock **and** the bundle next to the binary (`BundledDir`:
  `<exe>/extensions` or `<exe>/../lib/mhl/extensions`, each `<id>/` + `extensions.lock`;
  `MHL_BUNDLED_EXTENSIONS` overrides, empty = off), built by `mhl extension bundle` from
  a pin file (a packaging tool: nothing in this repo ships a bundle). The runtime's official list,
  `internal/extension/official/extensions.json` (id → `packages-v*` archive `#sha256=`, embedded;
  every package of one release — repoint it with `make official-list TAG=packages-vX.Y.Z`,
  `tools/official-list`), is what `mhl extension install <id>` installs (`cli.officialSource`;
  tests swap it with `export_test.go`'s `SetOfficialList`). The `mhl.*` ids are reserved
  (`cli/extension_reserved.go`, `checkReservedID`, shared by install and bundle): from a URL only
  the archive whose `#sha256=` the list pins, else refused unless `--allow-unofficial`; a local
  directory with a warning; both marked `LockEntry.Unofficial` (`bundleCurrent` rebuilds a bundle
  marked otherwise). The packages' `smoke.sh` pass the flag after the source, which runtimes
  before the reservation ignore (`install` read only `args[0]`). `official.InstallHint(kind, provider)`
  feeds the install hint appended to `Registry.Lookup`'s `unknown-extension-kind` /
  `unknown-extension-provider` errors and lint's warning on an unserved declaration
  (`missingOfficialPackage` in `lint/checks.go`; `lint.SetExtensionProviders` tells an absent
  `from` id from one of another kind): a listed `from` id, else the `kinds` map (`mcp` → `mhl.mcp`, `mail` → `mhl.mail.smtp`, `browser` → `mhl.browser.playwright`;
  only kinds exactly one official package serves — `state`/`data` have three and none). `make
  test`/`functional-test` bundle the list's `OFFICIAL_TEST_IDS` (mhl.mcp, mhl.a2a: `mhl extension
  bundle --only`) into `dist/official-extensions` and set `MHL_BUNDLED_EXTENSIONS` (the gate caches the dir by the
  list's hash); `internal/cli`'s MCP/A2A tests call `requireKind` (`official_kinds_test.go`):
  skip under a bare `go test`, **fail** when `MHL_BUNDLED_EXTENSIONS` is set but lacks the
  package. `make bundle` builds the whole list into `dist/extensions`, beside `dist/mhl`. A bundle lock's `package_sha256`
  is `HashPackageContent` (no permission bits), a project lock's `HashPackage`; `executableMode`
  skips the execute-bit check on Windows; `SpecFor`/`Providers` are the read-only,
  file-relative view with the same precedence, used by the LSP and installed into lint with
  `lint.SetExtensionSpecs` (lint alone sees only built-ins, i.e. none outside tests). The process
  gets only the variables `permissions.environment` names, and a capability-gated `$/cancel` when
  a call's ctx ends.
- **`internal/features/telemetry`** — tracing with **no backend and no dependency** (deliberate:
  a tracing standard can change without forcing the core to). Its own span model (`Start`/`End`/
  `Annotate`, `SpanData` records, attribute keys in `attrs.go`) and W3C Trace Context (`w3c.go`:
  `traceparent` header / `TRACEPARENT` env, in and out) — never import OpenTelemetry here.
  `Install(sink)` batches finished spans to a `Sink` (`export.go`: drop when full, report a
  failing sink once, `Shutdown` bounded by ctx); with none installed `Start` records nothing and
  trace context passes through. The CLI's sink is an extension of kind `telemetry`
  (`cli/telemetry.go`'s `startTelemetry`, in `run`/`serve mcp`/`serve a2a`): `MHL_TELEMETRY=<id>`
  binds that installed/bundled extension host-side (like `state`, no `.mh` declaration) and
  calls its `export(spans)`. The OpenTelemetry/OTLP translation is the official package
  `src/mhl-packages/mhl.otel`. Spans: `execsvc.Run` (`mhl.run`), the exec closure (`mhl.step`),
  `interpreter.runAgent`/its retried `call` (`mhl.agent`/`mhl.agent.attempt`), each `guard` check
(`mhl.guard`: phase/check/passed, never the text or reason), `nativeOpCall` for
  `tracedNamespaces` (`cmd`/`git`/`http`), `evalExtensionCall`; a span is made current for nested
  calls by swapping `evalCtx.goctx` (`enterSpan`). Never record prompts, responses, argument
  values or the principal. Trace context in: `mcpserver` `serveMCP` → `dispatch`/`handleRun`
  (async runs via `telemetry.Inherit`: the trace, not the request's cancel), `a2aserver`
  `message/send`, `runPipeline` (`TRACEPARENT`). Out: `withTraceEnv` adds `TRACEPARENT`/
  `TRACESTATE` to a `cli/*` agent's or `cmd.exec`'s `tools.Env` *after* the cache key, never over
  the call's `env`/`env_remove`/`env_clear`. Tests: `telemetrytest.Record(t)`.
- **`internal/features/*`** — `prompt`, `memory` (kv/json/log/jsonl backends),
  `nativeops` (the actual `cmd.exec`/`fs.read`/... implementations behind `tool.go`),
  `tools` (low-level subprocess exec), `adapters` (runs an agent's `cli/*` or `ollama/*`
  engine), `traffic` (retry/backoff, response caching), `auth` (credential resolution).
- **`internal/cli`** — argument parsing/dispatch only; hands off immediately to the packages
  above.
- **`internal/lsp`** — the `mhl lsp` server. Completion (`completion.go`, `blockcontext.go`,
  `properties.go`), symbol discovery (`symbols.go`), and the callable-signature catalogue
  (`signatures.go`, powering completion `detail`/`documentation` and `textDocument/signatureHelp`)
  **duplicate the interpreter's knowledge by hand** — there is no shared source of truth. When
  adding/changing a native op (`tool.go`'s `nativeOpCall`), a value method (`eval.go`'s
  `callValueMethod`), a memory method, or a declaration property (`agent.go`,
  `runtime/pipeline.go`), update the matching LSP tables too — including `signatures.go` and
  the standard-library and native-operation tables in `docs/site/Docs-Reference.dc.html` (and the summary's `#stdlib` in `docs/site/reference.html`). `signatures_test.go` fails when the method *sets* drift, but not
  when a signature's parameter list or prose goes stale.

### Docs vs. implementation

`docs/site/Docs-Reference.dc.html` documents the language surface, runnable examples, and
execution rules. Keep it in sync with `agent.go`, `agent_hooks.go`, and `pipeline_hooks.go`.
For agents specifically,
`internal/engine/interpreter/agent.go` reads `engine`, `command`, `args`, `endpoint`,
`temperature`, `log`, `trace`, `retry`, `cache`, `rate_limit`, `fallback`, `before`, `after`,
and (`agent_timeout.go`) `timeout`/`kill_grace` — a per-attempt deadline enforced by
`tools.Cmd.Timeout` itself (SIGTERM to the process group, the grace, SIGKILL; a Job Object on
Windows), not by a context deadline: it surfaces as `tools.ErrTimeout`, which deliberately does
not wrap `context.DeadlineExceeded` (the retrier never repeats that), and the agent error's
`traffic.RetryTexter` makes `retry_on` see only `"timeout"`, never the captured stderr.
`process_env.go` reads `env`/`env_remove`/`env_clear` (→ `tools.Cmd.Env`, a `tools.Env` applied clear → remove → set, names case-insensitive on Windows; shared with `cmd.exec`/`cmd.exec_all`'s named args of the same names; joins the cache key as an `omitempty` field). `sandbox.go` reads `sandbox: {image, network?, read_only?, credentials?}` — the agent property and `cmd.exec`/`cmd.exec_all`'s named arg — through `ast.ReadSandbox` (lint: `ast.SandboxExprProblems`, from `agent_subprocess.go` and `run_calls.go`'s walk), looks the runtime up once per leg (`tools.FindSandboxRuntime`: `MHL_SANDBOX_RUNTIME`, else docker, else podman; none = a config error, never a host fallback) and sets `tools.Cmd.Sandbox`: `tools/sandbox.go`'s `containerRun` rewrites the command into `<runtime> run --rm -i --init --network none --cap-drop ALL … -v <dir>:/work -w /work -e NAME … image cmd args` (only `Env.Set` reaches it, by name; a sandboxed command skips `commandForCwd`), and `Exec` force-removes the container (`rm -f`) after a timeout or cancel; joins the cache key (`omitempty`). `credentials: ["~/.x"]` (shape: `ast.SandboxCredentialProblem`; existence: `tools.SandboxCredential`, per leg) mounts each path of the host home read-write at the same place under the container's HOME (`/tmp`, or env's `HOME`). CI has no Docker: `make sandbox-test` (`MHL_TEST_DOCKER=1`) checks it against a real runtime. `agent_process.go` reads `cwd` (→ `tools.Cmd.Dir`; resolved/stat-ed once per leg, before
the retrier, so a missing dir is never retried; it joins the cache key as an `omitempty`
field so older keys are unchanged), `log`/`log_mode` (literal = interpolated, any other
expression = per call; under `spawn` only a computed path is written), `args` given as one
whole expression, and builds the non-zero-exit error (`agentExitError`: `partial stdout:`
in `Error()`, the old message alone in `RetryText()`). The property set and the
`Agent.run` argument set live in `ast/agentprops.go` (`IsAgentProperty`, `IsAgentRunArg`):
lint *and* the interpreter reject anything else — an unknown property or `run` argument
fails the call rather than being ignored — and `lsp/agent_properties_test.go` pins
`agentPropertyItems` to that list. An agent may also declare per-call inputs
(`input repo: string [= default]`, `ast.Agent.Inputs`, reusing `PipelineInput`): `run`
accepts them besides the run args; `interpreter/agent_inputs.go`'s `bindAgentInputs` builds
the scope the agent's own expressions and hooks evaluate in (never the call's `prompt:`/
`schema:`), type-checks via `types.Check`, and forwards the call's (not the defaults')
input values to each fallback; `"${input}"` in a literal `args` element/`stdin` is
substituted (`substituteInputPlaceholders`). Lint mirror: `lint/agent_inputs.go`
(declarations, fallback compatibility); every `X.run(...)`/`R.delegate(...)` call site in the
program — tool bodies, tests, hooks, nested calls — is checked by `lint/run_calls.go`'s
reflection walk (`runArgProblems`, every problem of a call; `Router.delegate` = inputs common to all router agents),
not by `checkAgentCall`; `lint/agent_names.go` reports undefined names in the expressions of
an agent *with inputs* (`undefWalker.strict`; no-input agents keep reading the caller's
scope, which `log:` interpolation documents); `lint/spread.go` rejects a literal non-array
spread operand, `checkArgsElements` a literal non-string `args` element, and
`inputValueProblems` a literal input value of the wrong type; LSP: `declsig.go`'s `agentRunSig`. Array spread `[a, ...xs]` is
`ast.Expr.Spread` (a flag on Expr, not a wrapper type, for the digest), rejected outside an
array item by `parser/spread.go`'s reflection walk; `evalSpread` refuses `null`; `args`
spreads go through `resolveArgsSpread`.
Prompt variants (`docs/site/Docs-Reference.dc.html#variants-per-harness-model`): a prompt body may be `default`/`for "pattern"`
arms (`ast.PromptVariant`; `parser/promptvariants.go` moves the default into `Body`/`Source`, so
`Prompt.Variants` holds only `for` arms and a variant-free prompt keeps its digest). A prompt call
still evaluates to its default **string**; `interpreter/prompt_variants.go` records each rendering
of a variant prompt in a per-run table (`WithPromptRegistry`, set by `execsvc.Run`/`test_run.go`;
`evalCtx.prompts`, set at every evaluation root via `rootPrompts` and inherited by tool/closure
contexts), and `text.target(t)` (intercepted in `applyTrailers`, not `callValueMethod`) looks it up.
The agent chooses: `runAgentAttemptWith` binds `prompt` in its property expressions (`propCtx`) and
fills `"${prompt.target(X)}"` (`substitutePromptSpans`, `resolveArgsPromptTargets`;
`promptPlacement` decides whether the prompt is still appended to argv). Lint mirror:
`lint/prompt_variants.go`, `agent_placeholders.go`, `agentPropSeesPrompt` in `agent_names.go`.
`agent_guard.go` runs `guard: { input: [...], output: [...] }` (`ast.AgentGuardConfig`; each check
a one-param lambda or a `Tool.method`, via `invokeToolMethod`, returning `true`/`false`/`{ok, reason}`):
`runAgent` checks the final prompt once before any leg (a refusal: no attempt/retry/fallback), and
`agentCallOptions.checkOutput` checks each response inside the retried `call` and on a cache hit
(a refused cached reply falls through to a live call, a refused reply is never cached). A refusal is
`*runtime.GuardrailError` (`RetryText` `"guardrail"`; `runner.go` classifies the step as Kind
`"guardrail"`); a check that errors or returns anything else is a `guardFault`, wrapped
`traffic.Permanent` and returned before any fallback. The guard is the called agent's, like its
hooks. `interpreter.WithGuardObserver` ← `execsvc.Request.OnGuard` (per step) feeds the jsonl
`guard` event; `cli/run_format.go` and `mcpserver` `toolErrorResult` add `guard: {agent, phase,
check}` to `kind: "guardrail"`. Lint: `lint/agent_guard.go`.
A **model engine** is an agent whose `engine:` is a bare identifier naming an `extension model`
declaration (`ast.AgentModelEngine`; `ast.ModelExtensionKind` = `extension.ModelKind`):
`interpreter/agent_model.go`'s `resolveModelEngine` (per leg, first case of
`runAgentAttemptWith`'s engine switch) checks the declaration and kind, refuses the
subprocess/ollama properties (`ast.AgentModelRefusedProperty`), and turns `tools:`
(`ast.AgentTools`: an array literal of `Tool.method` / `Tool` refs) into `extension.ToolSpec`s —
name `Tool-method`, description the method's `///` (`ToolMethod.Doc`, `digest:"-"`, set by
`parser/decldocs.go`) else its signature, input schema from the param types. `attempt` calls the
extension's `generate(prompt, schema?, tools?)` (`extension.ModelMethod`) with a ctx carrying an
`extension.ToolCaller` (`extension/tools.go`); `external/process.go` routes the extension's
`tool.call {call, name, arguments}` request (`ToolCallMethod`) to the caller of the in-flight
call whose request id is `call`, off the read loop (`tool_error` / `unknown_call`). The caller
runs `invokeToolMethod` under an `mhl.tool` span, one at a time (`modelEngine.toolMu`), with
the ToolCaller stripped from its ctx (an extension the tool calls cannot call the tools back), maps
named args onto the positional prefix, refuses a control signal, materializes and redacts the
result. The cache key adds `agentCacheParams.ModelEngine`; usage lands on the attempt span
(`telemetry.InputTokens`/`OutputTokens`/`Turns`). Lint: `lint/agent_model.go`
(`checkAgentModel`), and `checkAgentCall` skips its engine switch for a model agent. The
engines are the packages `src/mhl-packages/mhl.model.{anthropic,openai,google}`. Tests: `cli/model_engine_test.go`
(a fake builtin `model` extension). A `cli/*`/`ollama/*` agent has no `tools:` (an error): when
it needs a `tool` or `extension`, it is called from a `before`/`after` hook (agent_hooks.go), which are real.
An agent's three hooks are written `on before { ... }`, `on system_prompt(skills, prompt) { ... }`
and `on after(result) { ... }` (`ast.Agent.Hooks`, events and parameter counts in `ast.AgentHooks`),
which `parser/hooks.go`'s `expandAgentHooks` — reached from `expandShorthand`'s walk, so inline
agents are covered — rewrites into the property of the same name (`Property.On`) every reader
uses; the property spelling (`before: () -> {...}`) is deprecated (`lint/agent_hooks.go`
`checkAgentHookSpelling`, which also refuses an unknown event, a repeated one and a wrong
parameter count). `before` runs before the prompt is built — a zero-param lambda whose body
resolves declared `tool`/`extension`/`agent` names, native ops and `mem` like any expression, and
whose returned object's fields become `${...}` bindings the prompt can interpolate. `after`
runs once on the final response — its one parameter, or bound in the body as `result` when it
declares none; a string return replaces `.run()`'s value, anything else is passthrough. Fields the docs may still show (`api_key`,
`system_instructions`) are not read anywhere in `agent.go`; lint and the runtime reject them.
`retry.backoff`, `cache.strategy`, and `rate_limit.on_exceeded` each implement exactly one value
today (`"exponential"`, `"exact"`, `"queue"` respectively — see `ast.AgentRetryConfig` et al.);
declaring any other value is a build-time error (caught by both `mhl lint` and `mhl run`), not
silently accepted. Before relying on a docs example, grep the relevant
`internal/engine/interpreter` or `internal/features/nativeops` file for the exact property/op
name.

A `router` (`interpreter/router.go`, `ast/routerconfig.go`) is called like an agent:
`Router.run(...)` — an agent's and a router's description is the `///` block above it (`Agent.Doc`/`Router.Doc`, `parser/decldocs.go`; `ast.AgentDescription`/`RouterDescription` prefer the deprecated `description:` property while both exist; `lint/description.go`) — (older name `delegate`, deprecated: a warning from `lint/run_calls.go`; both reach `runRouterDelegate`, which picks an agent and
calls `runAgent` with the same call) and `spawn` takes it too (`spawn.go`'s `spawnTarget`). Its
select hook is written `on select(prompt[, call]) { ... }` (`ast.Router.Hooks`), which
`parser/hooks.go`'s `expandRouterHooks` rewrites into the `select` property (`Property.On`) every
reader uses; the property spelling is deprecated (`lint.checkRouterHookSpelling`, which also
refuses any other event). The optional second parameter is `routerCallInfo`'s `{inputs, schema,
skills}`. An `agents:` entry is a `routeTarget`: an agent, or
another router that decides in turn (`routerRun` recurses, `routerCycle` refuses a loop; lint:
`routerCycle` in `checks.go`, and `routerAgentDecls` returns the leaf agents). An agent's
`fallback:` entry may be a router too (`fallbackLeg`, resolved per call by `routerLeafAgent`).
The decider is called through `runAgentArgs` — `runAgent` with arguments already resolved
(`agentCallArgs`) — so its hooks, guard and fallback apply. `routerResolve` is the one decision path of `run` and `Router.decide(...)` (`{agent,
by}`): it sets the `mhl.router` span's attributes and reports a `RouterEvent`
(`interpreter.WithRouterObserver` ← `execsvc.Request.OnRouter`, the jsonl `router` event, like
`guard`'s).

A pipeline/workflow (and `loop pipeline`/`loop workflow`) has its own, unrelated set of five
lifecycle hooks — `session_start`, `session_end`, `step_start`, `step_end`, `stop_failure`
(`internal/engine/interpreter/pipeline_hooks.go`'s `RunPipelineHook`, wired in
`internal/execsvc/execsvc.go`) — written `on <event>[(param)] { ... }` (`ast.PipelineHook`),
which `parser/hooks.go`'s `expandHooks` rewrites right after parsing into the older
single-parameter lambda body property (`ast.PipelineBodyProperties`, `Property.On` set, a
param named `_` when omitted), so everything downstream — and `DefinitionDigest` — sees only
the property; `lint/hooks.go` checks the event name, ≤1 param, one handler per event, and warns
on the deprecated property spelling. An agent's hooks are their own set (`ast.AgentHooks`). They are
observation-only: a non-nil return is a runtime error, and a failure inside any of them aborts
the run like any other error, *except* a failure inside `stop_failure` itself, which is only ever
logged, never allowed to replace the failure it was reporting. `stop_failure`'s `reason` comes
from `runtime.StepError.Kind` — a closed set (`"failed"`, `"timeout"`, `"cancelled"`,
`"guardrail"`, `"max_step_visits"`) plus a `"runtime_error"` fallback for anything not step-shaped — which is
**not** the same thing as a `loop pipeline`'s `LoopResult.TerminalReason == "max_iterations"`: the
latter is a soft, non-error stop that fires `session_end`, never `stop_failure`, despite the
near-identical name. `session_start`/`session_end` fire once per whole run (once per
`execsvc.Run` call, covering every iteration of a loop); `step_start`/`step_end` fire once per
step execution, including once per loop iteration and once per `parallel` branch.

Each hook's single lambda parameter is bound to one of three **builtin global types** —
`SessionContext`, `StepContext`, `FailureContext` — registered in `internal/lang/types/types.go`'s
package-private `aliases` map right alongside `string`/`number`/`bool`/etc., so a bare `: Type`
name anywhere in the language (an `input`, a tool method param/return) resolves them exactly like
a primitive keyword, and a program cannot redeclare one (same "shadows a builtin" static error).
`ast.PipelineBodyProperty.ParamType` names which one a given hook's parameter carries — read only
by `internal/lsp` (`hookcontext.go`'s `hookParamCompletionAt`/`objectTypeFieldItems`), which is
what turns `session.`/`step.`/`failure.` inside a hook body into real field completion, resolved
from `types.Parse` rather than a second hand-written field list. The hook lambda itself is never
type-annotated in practice and the runtime never checks `Param.Type` against the bound value —
mhl lambdas stay fully dynamically typed; the type exists for the annotation surface and the LSP,
not for runtime enforcement. `execsvc.go` always emits every field of the relevant type on every
firing (nil where a particular firing has nothing to say, e.g. `session_start`'s `vars`/`broke`),
never omitting a key — `types.Check`'s `v == nil` bypass is what makes one `SessionContext` shape
correctly describe both `session_start` and `session_end`'s payload; do not go back to omitting
inapplicable keys; a missing key trips Check's "missing field" error for a program that does
type-check against `SessionContext` explicitly.

## Testing conventions

- `internal/cli` tests are largely black-box, end-to-end: write `.mh` source to a temp dir,
  run it through `cli.Run([]string{"run", ...}, buf)`, assert on stdout — exercising the
  parser, interpreter, and runner together the way a real `mhl run` would.
- `internal/features/*` and `internal/lang/*` additionally have focused unit tests beside the
  code they cover.
- `sample/syntax` and `sample/features` (migrated from the old `test/e2e/{lang/syntax,features}`)
  hold real `.mh` programs exercised via `mhl test`/`mhl lint`, not `go test`; `make
  functional-test` runs both directories through the `sample/mhl` binary `make build` produces.
- Prefer table-driven cases for parser/runtime behavior.

## Coding style

Idiomatic `gofmt`-formatted Go, tabs, documented exported identifiers, small package-focused
changes. Lowercase package/file names; `snake_case` only where an existing filename already
requires it. Conventional Commit messages (`feat(scope): ...`, `fix(scope): ...`,
`test(scope): ...`).

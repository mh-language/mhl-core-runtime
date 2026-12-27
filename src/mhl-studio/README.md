# mhl studio

A desktop app for building and running mhl workflows by talking to an agent. You describe
the workflow, the agent writes the `.mh` files in your folder, and the flow is drawn beside
the conversation. A designer in the spirit of the AWS Step Functions Workflow Studio is one
click away, for editing by hand: the diagram and the `.mh` code stay in sync in both
directions. Tauri 2 (Rust) + React + React Flow + Monaco.

The toolbar switches between three modes: **Chat** (the default), **Designer** and **MCP**.

## Chat

- **Conversation:** type what you want in the composer. Under each reply you see what the
  agent did (files read and written, commands run), live while it works. Enter sends,
  Shift+Enter breaks the line, the stop button cancels the turn.
- **Preview:** the right half shows the flow of the file the agent last wrote, redrawn as
  the files change, with the code one click away. A workflow is executed from the **MCP**
  screen only.
- **Composer:** the folder the agent works in, and the agent chip, which opens a panel
  with one row per question; the choices are kept per agent:
  - **Agent:** Codex, Claude, Devin, Antigravity or Copilot. Only those whose CLI is on
    your `PATH` are offered. If the agent in use is no longer installed, the chip asks you
    to choose another; it never swaps on its own, since another CLI is another account
    and another cost.
  - **Model:** the list the CLI itself gives (`codex debug models`, `devin models list`,
    `agy models`, Copilot's ACP session; Claude Code has no such command, so its
    documented aliases), searchable. **Custom…** takes a model id typed by hand, and
    **Use the agent's default** leaves it to the CLI.
  - **Effort:** a scale for the CLIs that take one (Claude, Codex, and Copilot with a
    model other than `auto`). **Default** leaves it to the CLI; where the CLI says which
    level that is (Codex, per model), the bars outline it. Antigravity carries the effort
    in the model id and Devin has none.
  - **Limits:** how much of your account's quota is used in each window (5 hours,
    weekly) and when it resets. Codex is asked directly (`codex app-server`, no model
    call); Claude Code only tells it inside a call, so the panel shows what the last turn
    saw; the other CLIs have no source.
- **Sessions:** the left column lists past conversations by folder. Deleting a session
  never touches the files it wrote. Claude and Codex continue their own CLI session;
  Devin, Antigravity and Copilot are told the last 20 messages each turn, and so is any
  agent you switch to inside a session.

### How the chat works

**The agent is an mhl program, run by the bundled runtime.** `agent/chat.mh` is compiled
into the app and each message is one run of its `Chat` workflow
(`src-tauri/src/chat.rs`):

| Step | What it does |
|---|---|
| `Write` | Hands the message to the chosen coding CLI, working in your folder. The first message of a session (every message, for a CLI that keeps no session) is preceded by a brief: write `.mh` here, read the bundled skills first, call the bundled `mhl` by its full path, lint and test after every change, never `mhl run` for real. A later message of a session the CLI continues is preceded by a short reminder of those rules. |
| `Check` | Runs `mhl lint .` on the folder, and holds the `.mh` files this turn created to the skills' project layout: a kebab-case name, and a tool under `tools/` (`Layout` in `chat.mh`; files the folder already had are left alone). Clean, or after two repairs, the turn ends. |
| `Repair` | Sends those findings back to the same CLI session, then checks again. |

- **Vendored runtime.** The CLI is told the path of the studio's own `mhl` (the sidecar),
  and `Check` runs that same binary.
- **Vendored skills.** The skills are the copy embedded in that runtime. The first turn
  unpacks them with `mhl init` into the app's cache directory, once per runtime build, so
  they always describe the language that binary runs.
- **Live activity.** The agents declare `log: live`, so the CLI's JSONL events are
  streamed into a file the backend follows. `src/chat/model.ts` turns Claude Code's and
  Codex's events into the steps shown under a reply.
- **Preview sync.** The agent edits the folder directly, so after each finished edit or
  command the studio reloads the buffers without unsaved edits and regraphs
  (`syncFromDisk` in `src/app/controller.ts`).
- **Agent selection.** `chat.mh` has one `agent` per CLI, with the flags that let it edit
  and run builds inside the folder only; `CoderSelector.pick_for` maps the choice to its
  agent (an unknown one fails) and `Coder.call` hides what differs: Devin reads its prompt
  from a file and answers in a trajectory export, Antigravity takes one NDJSON event on
  stdin, each has its own output to read the answer from. `src-tauri/src/agents.rs` finds
  the installed CLIs and lists their models; `limits.rs` reads the account limits. The
  selection model, the panel, the flags and the
  parsers follow the senpai project's.
- **Permissions.** Claude Code runs with `--permission-mode acceptEdits` and Bash allowed;
  Codex in its `workspace-write` sandbox with network; Devin with `accept-edits` and a
  per-turn config that allows exec; Antigravity with `accept-edits` and inline rules;
  Copilot with `--sandbox`, shell and write allowed.
- **A command the CLI leaves running.** Claude Code moves a shell command that outlives
  its timeout to the background and then waits for it, so one stray `cat` kept a finished
  turn open until the agent's 40-minute timeout. `ClaudeCoder` sets
  `CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1`: the command is killed at its timeout (two
  minutes by default) and the turn ends. The other CLIs were not seen doing this, and
  have no such guard.
- **Known limit: Copilot cannot run `mhl` itself.** Its path check asks before a command
  names a path outside the folder, and with nobody to answer it refuses. Its work is
  still checked by the `Check` step. `--allow-all-paths` would lift it; it is left off.
- **Checks.** `npm run agent-check` lints and tests `agent/chat.mh` with the sidecar and a
  stand-in CLI: no model is called.

## Designer


- **Design:** a bar of flow states above the diagram (Pass, Choice, Parallel, Human approval,
  Succeed, Fail), an auto-laid-out diagram of the workflow, and an inspector for the selected
  step or for the workflow itself.
- **New files:** the explorer's **+** asks what the file declares — workflow, tool, agent,
  prompt, memory, MCP server, type, enum, test or nothing — and starts it from a template
  that parses and lints clean, its declaration named after the file
  (`flows/review_bot.mh` → `ReviewBot`).
- **Toolbox (left sidebar):** a single outline of what a workflow can call or use, grouped by
  kind: Tools (with their methods), Agents, Prompts, MCP & extensions, Memory, Types. It lists
  both this file's declarations and those of the folder's other `.mh` files; the latter show
  their file's name, plus ✓ once imported. Using an item from another file imports it:
  dragging a method or an agent onto the diagram adds `import { Name } from "./file.mh"`
  (merged into an existing import of that file). If the declaration isn't `export`ed yet, it
  is marked `export` in its own file first, since a named import requires it. To import
  without using, hover the item and click ⤓. A filter box narrows the list. New tool, agent,
  prompt, … files start out `export`ed.
- **Calls in a step:** each step draws one box per agent / tool call it makes (from
  `mhl graph`'s `callSites`); click a box to see the call in the code. Dropping a tool method
  or an agent *onto* a step adds the call inside that step, as `var x = Tool.method(…)` or
  `var reply = Agent.run(prompt: …)`. If the step always leaves through its last statement
  (`goto`, `complete()`, …), the call goes just before it. Dropping on empty diagram space
  creates a new step instead.
- **Tools:** build the `tool`s your steps call. **+** in the Tools list adds one. In the
  inspector you can rename a tool, add or delete methods, and edit a method's signature
  (parameters with types and defaults, return type, `internal`) and its body (an
  expression, or a block of statements). **Run method** calls a method with real arguments.
  Dragging a method onto the diagram adds a step that calls it.
- **Code:** a Monaco editor with mhl highlighting (mhl-vscode's TextMate grammar) and the
  `mhl lsp` language server (diagnostics, completion, hover, signature help, go-to-definition).
- **Packages:** the toolbar's package button opens the project's packages, as the bundled
  runtime reports them (`mhl extension list --format json`).
  - **Install:** every package of the runtime's official list is there with what it is
    for; **Install** adds it to the folder.
  - **Find:** the list is searchable by name, kind and purpose, with the project's packages
    first. A package not installed has an install button on its row.
  - **An installed package** shows where your files already declare it (a click opens the
    file) and what it can do: each method as your steps would call it.
  - **Set it up:** the form takes the whole dialog. A name and a file, then one card per
    property the package declares. A card is a line until you open it: then its full
    description and its editor. A closed set is a row of choices, a list takes one item
    per line, a map takes `Key = value` lines, and a text can be read from an environment
    variable instead (the default for a credential); any property can be a raw mhl
    expression. A package whose descriptions label its properties (`stdio:`, `http:`)
    shows one setting at a time. Beside the form is the declaration as it will be written,
    which is added to the file you choose, or to a new `extensions.mh` (the default). It
    always names its package (`from "<id>"`). Files a package unpacks under `.mhl/` are
    not offered.
  - A package of kind `telemetry` is not declared in a file: the dialog says how it is
    turned on.
  - **Missing package:** when the open file declares an `extension` whose package the
    project does not have, a bar over the diagram names it and **Install** runs `mhl extension install
  <id>` in the folder with the bundled runtime: the archive the runtime's official list
  pins, checked against its hash, unpacked under `.mhl/extensions` and recorded in
  `.mhl/extensions.lock`. It needs the network. Only an id the runtime's own warning names
  is installed. The chat's agent does the same when the workflow it writes needs one.
- **No Run button.** The chat and the Designer write and draw workflows; executing one is
  the **MCP** screen's job (below), where it runs as the tool it will be served as. The
  tool builder's **Run method** still calls one tool method.
- **MCP test bench:** the toolbar's **MCP** mode swaps the editor for a bench that
  serves the open folder with `mhl serve mcp`, the way Claude Desktop or VS Code would see
  it: one tool per workflow, and a manifest resource for each. It is laid out like an API
  client.
  - **Left:** a filterable tree of what the server serves (tools, run control tools,
    resources, runs), each with a method badge.
  - **Middle:** the selected request: method, address and **Send**, then the arguments,
    as a key/value form generated from the tool's `inputSchema` or as JSON.
  - **Below:** the response, with a status, a time and a size. The body can be shown
    **Pretty** (highlighted, foldable JSON), **Raw** or as a **Table**. A string that
    holds JSON, such as an agent CLI's raw output, is shown decoded, marked
    `JSON string`; clicking the mark shows the original string.
  - **While a tool runs:** the workflow's diagram takes the response's place, each step
    coloured as it starts and ends and the path taken highlighted, with the current step
    named under it. Over stdio the bench sends a `progressToken` and the server reports each
    step (`notifications/progress`). An HTTP `tools/call` reports none, so the diagram stays
    plain there. After the call, the **Flow** tab keeps the path it took. The diagram is
    drawn from the saved file that declares the workflow; a tool with none (an alias, a
    control tool) keeps the plain spinner.
  - **Transport:** stdio, or Streamable HTTP on a free loopback port with a random bearer
    token. The URL, token and a ready-made `curl` command can be copied, to point another
    client at the same server.
  - **Async runs (HTTP only):** `run/start` returns at once, and the run is followed under
    **Runs**: the same diagram (the **Flow** tab, from `run/status`), steps reached, vars,
    `run/logs`. A paused run can be resumed with
    new arguments (`run/resume`) and a running one cancelled.
  - **Raw request:** any method with any params.
  - **Console** (bottom): every JSON-RPC message, with status polls hidden by default, and
    the server's own log.
  - **Saved files only:** the server reads the saved files when it starts. The bench flags
    unsaved files, and offers a restart after a save.

## How it works

**The code is the single source of truth.**

- **The diagram is a projection of the code.** The diagram comes from
  `mhl graph <file> --stdin` (`src/mhl-runtime/internal/lang/flow`). That command reports
  every step, parallel group and transition, each with the byte span of the source it came
  from.
- **Diagram edits become text edits.** A diagram or inspector action is turned into minimal
  text edits against those spans (`src/sync/edits.ts`). The edits are applied to the Monaco
  model as one undoable step, and the file is then graphed again.
- **Formatting survives.** Comments and formatting outside the edited range are never
  touched, because the parser drops comments and so the program is never re-printed.
- **Editing the code redraws the diagram.** If the code stops parsing, the diagram keeps the
  last version that did, read-only, until the code is fixed.

**The runtime is vendored.** `npm run sidecar` builds `src/mhl-runtime` for the target into
`src-tauri/binaries/mhl-<target-triple>`, and Tauri bundles it as an external binary. The
studio only ever runs that copy, never an `mhl` on `PATH`, so the language it edits is the
runtime it ships. That copy is used for:

| Feature | `mhl` command |
|---|---|
| Diagram | `mhl graph <file> --stdin` |
| Chat | `mhl run <cache>/agent/chat.mh --workflow Chat --format jsonl --state-dir <cache>/state --input …`, plus `mhl init <cache>/skills/…` once per runtime build for the skills (`src-tauri/src/chat.rs`) |
| Editor intelligence | `mhl lsp`, bridged over stdio by `src-tauri/src/lsp.rs` |
| MCP test bench | `mhl serve mcp .` (stdio) or `mhl serve mcp --http --addr 127.0.0.1:<free port> .` with `MHL_SERVE_TOKEN` in its environment, managed by `src-tauri/src/mcp.rs`. HTTP requests go through the backend (`mcp_http`, a minimal loopback HTTP/1.1 client), not the webview's `fetch`: the server refuses a non-loopback `Origin`, and a `tauri://` page always sends one. The JSON-RPC client is `src/mcp/` (`rpc.ts`, `connection.ts`). |
| Tool "Run method" | `mhl run <tmp>/eval.mh --workflow __mhl_studio_eval --format json`, where `eval.mh` imports the saved file and runs one step, `self.result = Tool.method(…)`, with checkpointing off, so nothing is written to the workspace. The language has no "evaluate an expression" command, so `src-tauri/src/mhl.rs` (`evaluate`) writes that throwaway program. |

| Palette state | Generated `.mh` |
|---|---|
| Pass | `step Step { }` |
| Choice | `step Choose { goto match … { "a" -> A  _ -> fail(…) } }` |
| Parallel | `parallel Fan { step FanLeft { } step FanRight { } }` |
| Human approval | `step Approve { pause("…") }` |
| Succeed / Fail | `complete()` / `fail("…")` |

Tool edits work the same way (`src/sync/tools.ts`), against the spans `mhl graph` reports for
each `tool`: the tool's name, its braces and its `Name.` call sites, and each method's header
and body.

- **Renaming a tool** rewrites its call sites in this file.
- **Renaming a method** rewrites `Tool.method` and `self.method` in this file.
- **Files that import the tool** are not rewritten.

On the diagram:

- **Connecting two steps** appends `goto Target`, or retargets the step's trailing `goto`.
- **Deleting a transition** removes its `goto` or `match` arm line.
- **Deleting a fall-through transition** ends the step with `complete()`.

**Drag and drop is HTML5, so the window sets `"dragDropEnabled": false`.** That option is
in `tauri.conf.json`. With Tauri's default (`true`), the native layer claims every drag over
the window to report OS file drops. The page then never receives `drop`: on macOS, wry skips
WebKit's `performDragOperation`. The studio takes no file drops, so it turns that layer off.

## Develop

Requirements:

- Go (the version in `src/mhl-runtime/go.mod`)
- Node 22
- Rust stable
- On Linux, the Tauri system dependencies (WebKitGTK 4.1, GTK 3, librsvg)

When you add or update a dependency, write the lockfile with **npm 10** — the npm CI
runs (Node 22): `npx npm@10 install`. npm 11 leaves out the dependencies of optional
packages that don't install on your machine (e.g. the WebAssembly fallback of Vite's
bundler on macOS), and npm 10's `npm ci` then refuses that lockfile as out of sync.

```sh
npm install
npm run tauri dev       # builds the sidecar, starts Vite and the app
npm run tauri build     # a release bundle for this platform (sidecar included)
```

Checks (the same as `.github/workflows/studio.yml`, which is not part of the language's release gate):

```sh
npm run sidecar && npm run typecheck && npm test && npx vite build
(cd src-tauri && cargo clippy --all-targets -- -D warnings && cargo test)
```

`npm test` runs every diagram edit against the real vendored `mhl graph`, so run
`npm run sidecar` first. Each edit test applies the edit, graphs the result again, and checks
that the program still parses and has the expected shape.

## Releasing

The studio is versioned and released on its own `studio-vX.Y.Z` tags, independent of the
language (`vX.Y.Z`) and the VS Code extension (`extensions-vX.Y.Z`).

```sh
./release.sh --bump 0.2.0   # sets the version in tauri.conf.json, package.json,
                            # package-lock.json and Cargo.toml — then commit and push main
./release.sh --dry-run      # every check, no tag
./release.sh                # tags studio-v0.2.0 and pushes it
```

The tag runs `.github/workflows/studio-release.yml`. It reruns `studio.yml`'s checks, checks
that the four versions match the tag, and opens a draft GitHub Release. It then builds the
installers on one runner per target, because Tauri does not cross-compile between
OSes: macOS aarch64 and x86_64 (`.dmg`), Windows x86_64 (`.msi`, `-setup.exe`), Windows
aarch64 (`-setup.exe` only: WiX/MSI has no ARM64 support; built on the x64 runner), and
Linux x86_64 and aarch64 (`.deb`, `.rpm`, `.AppImage`; aarch64 on `ubuntu-22.04-arm`). Each installer bundles the `mhl` sidecar for its target. The
release is published only after every target uploaded. It is never marked "Latest", which
stays the language's release.

Before a release, `CHANGELOG.md` needs a `## X.Y.Z` section (the workflow publishes it as
the release notes), and `THIRD_PARTY_NOTICES.md` must list today's dependencies: run
`npm run notices` after changing any npm or Rust dependency. `studio.yml` fails while it is
stale. The file covers the frontend's npm packages, the Rust crates for every released
target, and the bundled runtime's Go modules, and `tauri.conf.json` ships it (with
`LICENSE.md`) inside every installer.

Running the workflow by hand (`workflow_dispatch`) builds every installer as workflow
artifacts and publishes nothing — a way to try a build before tagging.

The installers are **not code-signed yet**. On macOS, Gatekeeper may say the app "is damaged":
run `xattr -dr com.apple.quarantine "/Applications/mhl studio.app"` once. On Windows,
SmartScreen asks for **More info → Run anyway**. The release notes repeat this. Signing
(Apple Developer ID with notarization, a Windows certificate) is a later step: it is a matter
of adding the secrets `tauri-action` reads.

## Layout

```
scripts/build-sidecar.mjs   vendor src/mhl-runtime into src-tauri/binaries/
src-tauri/src/              sidecar.rs (locate/spawn mhl), mhl.rs (graph, evaluate),
                            run.rs (running processes, cancel), lsp.rs (LSP framing),
                            workspace.rs (folder, .mh files)
src/sync/                   offsets.ts (UTF-8 bytes ↔ UTF-16), edits.ts (diagram edit →
                            text edit), tools.ts (tool builder edits), imports.ts (import /
                            export edits), templates.ts (palette, new files)
src/canvas/                 ELK layout, React Flow nodes/edges, drag & drop
src/editor/                 Monaco setup (slim: no bundled languages), LSP client
src/inspector/, src/palette/, src/run/, src/app/ (store, controller, shell)
```

## Known limits

- Windows has no graceful cancel. A console-less child cannot receive CTRL_BREAK, so cancel
  terminates the process tree, and a resume re-runs the step that was interrupted.
- Some transitions cannot be removed from the diagram. Only the ones that map to a whole line
  can be: a plain `goto X`, `if (…) goto X`, a single `goto match` arm or a `route` arm. The rest are
  edited in the code view.
- Released installers are not code-signed yet (see Releasing), and there is no auto-update:
  a new version is downloaded from the GitHub Release.

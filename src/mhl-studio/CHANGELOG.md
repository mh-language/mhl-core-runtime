# Changelog

mhl studio is versioned and released on its own `studio-vX.Y.Z` tags, independent of
the language (`vX.Y.Z`). `release.sh` refuses to tag a version without a `## X.Y.Z`
section here, and the release workflow uses that section as the release notes.

## Unreleased

## 0.16.0

### Changed

- Bundles the mhl runtime v3.18.0. The Packages dialog and the Install bar install the official
  packages of `packages-v1.8.0`, which add `mhl.browser.playwright`: a workflow drives a Chrome
  or Edge that stays open between steps.

## 0.15.0

### Changed

- Bundles the mhl runtime v3.17.1. The Packages dialog and the Install bar install the official
  packages of `packages-v1.7.1`, and keep each package's license and notice files beside its
  binary.
- The MCP mode no longer publishes the `.mh` files inside hidden subdirectories of the open
  folder. Importing one still works.

## 0.14.0

### Changed

- Bundles the mhl runtime v3.16.0.

## 0.13.0

### Added

- **Each input of an MCP tool is drawn as what it holds.** The form used to be text boxes, with
  JSON typed by hand for anything that was not a scalar. Now:
  - a number steps and takes only digits; a boolean is a pair of buttons (pressing the chosen
    one again leaves it blank, so the default applies); an enum is a menu;
  - a list (`string[]`, `path[]`, `Booking[]`, …) is one row per item, each drawn as the item's
    own kind, with a button to add one and one to remove each; a list of paths can also take
    several files at once from the system dialog;
  - an object with declared fields shows each field with its own control, nested as deep as
    the type goes; a wrong value says where it is (`bookings: [2]: day: not a date`);
  - only a value the schema says nothing about (`object`, `any`, an untyped array) is still
    typed as JSON.
- **A gate's decision form has the same controls.** The form a paused run is resumed from
  (`pause(..., decision: T)`) is drawn and checked like a tool's arguments: pickers for a
  `path`, a calendar for a `date`, rows for a list, a field's own controls for a nested object,
  and each field's `///` line beside it. A boolean is the pair of buttons, no longer a checkbox.
- **A `path` input is chosen, not typed.** In the MCP mode's form, an input declared `path`
  has two buttons beside its text box, one to choose a file and one to choose a folder (the
  system dialog picks one kind or the other). An input declared `url` is checked before the
  request is sent.
- **A `datetime` or `date` input has a calendar.** A button beside the text box opens a month
  to pick the day from, with the time under it for a datetime; a click outside or Escape closes
  it. A picked datetime is written in UTC, and an offset can still be typed.
  Both are checked before the request is sent. These need a runtime that has the types.

- **Chat.** The studio now opens on a conversation with an agent that writes mhl for you:
  describe a workflow, and it writes the `.mh` files in your folder while the flow is drawn
  beside the conversation, redrawn whenever a file changes. The preview has the diagram and
  the code.
  - The agent is itself an mhl program (`agent/chat.mh`), run by the bundled runtime. Each
    message is one run: a coding CLI carries it out, then the folder must pass `mhl lint`;
    what lint reports goes back to the same CLI, twice at most.
  - The composer picks the CLI: Codex, Claude, Devin, Antigravity or Copilot. Only the ones
    installed on your machine are offered. Its panel lists the models that CLI offers, asked
    of the CLI itself (searchable; a model id can also be typed), an effort scale for the
    CLIs that take one, and how much of the account's quota is used (Codex, and Claude
    after its first turn). The choice is kept per agent. An agent in use that is no longer installed is
    never swapped for another: the picker asks you to choose.
  - It works from the skills bundled in the runtime, starting with `mhl-guidelines`, whose
    good-practice checklists it walks before replying (then `mhl-language`, `mhl-workflows`, …),
    and lints and tests with the bundled `mhl`, never one on `PATH`.
  - A shell command Claude Code leaves waiting (a `cat` with no input) no longer keeps a
    finished turn open: it is killed at its timeout.
  - It lays a project out in several files, as the style guide asks: the workflow in one,
    each tool in its own under `tools/`, agents and prompts in `agents.mh`, shared types in
    `types.mh`. The preview opens the file that declares the workflow, not the last one written.
  - What the CLI does (files read and written, commands run) is listed live under the
    reply. A turn can be stopped.
  - Sessions are kept per folder in the left column. Claude and Codex continue their own
    CLI session; Devin, Antigravity and Copilot are told the last 20 messages each turn.

- **Packages.** A new toolbar button lists the packages a project can use and the ones it
  has. An official package is installed with one click, and an installed one is configured
  in a form built from the properties it declares (with their descriptions, closed sets as
  lists, credentials read from the environment), which writes the `extension` declaration
  into the file you choose.
- **Install a missing package from the diagram.** A file that declares an `extension` whose package
  the project lacks (`mhl.mcp`, `mhl.a2a`, a model or state package) now shows a bar over
  the diagram with an **Install** button, which runs `mhl extension install <id>` in the
  folder with the bundled runtime. It used to take a terminal and a separately installed
  `mhl`. The chat's agent installs the package a workflow it writes needs.
- **The MCP screen shows the workflow while a tool runs.** Instead of a spinner and a
  counter, the diagram of the workflow is drawn with each step coloured as it starts and
  ends, the path taken highlighted and the current step named. Over stdio the steps come
  from the server's progress notifications (needs the bundled runtime of this version);
  an async run over HTTP shows the same diagram in its **Flow** tab. A `tools/call` over
  HTTP reports no steps. After a call, the **Flow** tab keeps the path it took.

### Removed

- **The Run button and the run panel.** A workflow is no longer executed from the chat or
  the Designer: it is executed from the **MCP** screen, as the tool it will be served as.
  With them go the inputs form, the live step status on the diagram, the "redo stage"
  button and the ⌘J shortcut. The tool builder's **Run method** stays.

### Changed

- **The chat keeps to the skills' project layout through a long conversation.** The brief
  (read the skills, one tool per file under `tools/`, kebab-case names) was sent once, when
  the session started, and nothing checked it: hours later a new tool could land beside
  `main.mh` as `repositoryDb.mh`. Now every later message carries a short reminder of those
  rules, and the turn's check holds the `.mh` files that turn created to the layout, sending
  what it finds back to the CLI together with lint's findings. Files the folder already had
  are never asked to move.
- The former main view is the **Designer** mode (diagram, inspector, files), next to
  **Chat** and **MCP** in the toolbar. Nothing was removed from it.
- **The inspector was redesigned**, for the workflow and for a step.
  - *Workflow.* The name and description are edited where they are shown. Each input is a
    card with its type, its default or **required**, and its `///` doc; a click opens it to
    change the name, type or default (before, an input could only be removed and added
    again). The `output` is shown as written, and the steps are listed: a click selects one.
    **Run once / Loop** replaces the loop checkbox.
  - *Step.* A link at the top goes back to the workflow (a branch goes back to its group).
    Under the name: **Earlier**, **Later**, **Code**, **Delete**; then the calls the step
    makes (a click shows the call in the code), where the run goes next, and the timeout. A
    parallel group lists its branches, vars and merge.
  - *Problems* are a bar docked under the inspector, whatever is selected: **No problems**, or
    a count that opens the list. A problem of the open file puts the cursor on it.

## 0.12.0

### Added

- The inspector shows a workflow's `limits <Policy>` clause next to its `max`, and a
  `timeout` that names a policy's value (`timeout Polling.timeouts.deploy`) as that reference,
  which can be removed there; its badge on the canvas shows it too.

### Fixed

- Turning Loop on, or setting or clearing `max`, in a header that also has a `limits` or
  `stage` clause writes `max N` before those clauses. It used to be appended after them,
  which the parser rejects.

## 0.11.0

### Changed

- The "MCP server" file template says how to install the MCP client: the runtime no longer
  has one built in, so a project runs `mhl extension install mhl.mcp` once. Until then the
  editor shows a warning on the declaration, and a call fails with the same command.

### Security

- Bundles **dompurify 3.5.1**, pulled in by `monaco-editor`. It fixes GHSA-qm7q-q8h9-jg8q and
  GHSA-hrxw-jjj6-2g2j: with `SAFE_FOR_TEMPLATES`, a nested `<form>` or an orphaned end tag let
  a template expression reassemble when the sanitized output was parsed again. Even the
  latest `monaco-editor` (0.58.0) still asks for 3.4.17, so the `dompurify` override in
  `package.json` moved from 3.4.17 to 3.5.1.

## 0.10.0

### Changed

- **Bundles the mhl runtime v2.3.0.** 0.9.0 shipped a build from between v2.0.0 and v2.1.0.
  The diagram, the editor's diagnostics and completion, and runs started from the studio
  now follow the language as of v2.3.0. For example, an agent's `retry`, `cache` and
  `rate_limit` limits and a `wait`'s `timeout` may be computed (`env("RETRIES", "3")`),
  and a duration too large to hold is an error. See the language's changelog for the
  full list.

## 0.9.0

### Fixed

- **Evaluating a tool method no longer writes `.mhl/` into the workspace.** The evaluation
  program turned checkpointing off with `checkpoint: { enabled: false }`, which the
  language now ignores, so a call that failed left a resume point in the workspace's
  `.mhl/state`. The evaluation now runs with `mhl run --state-dir` pointed at its own
  temporary directory, removed when it ends. This needs a runtime with `--state-dir`.

### Changed

- **The inspector writes a workflow's description as `///` lines above it.** This is the
  form the language now reads (`description: "..."` is deprecated). Editing the
  description of a workflow that still has the old property moves the text into the
  `///` lines and removes the property; clearing it removes the lines. A new workflow
  starts with a `/// TODO: what this workflow does` line, and the MCP panel's hint for a
  tool without a description says the same. A description written above another fragment
  of a `partial` workflow is edited in that fragment's file.

## 0.8.0

### Added

- **Run fresh starts over without cached agent replies.** It is in the Run ▾ form and
  in a failed run's panel, next to "Change the inputs…". It is a new session in which
  every agent is called again (`mhl run --no-cache`). A plain Run also starts from the
  first step, but it returns a cached agent's previous reply, bad answers included.

- **Copy a file's or folder's path from the file tree.** Right-click a row and pick Copy
  Path (⌥⌘C) for the absolute path, or Copy Relative Path (⇧⌥⌘C) for the path from the
  workspace root. The shortcuts act on the selected row. Right-clicking the tree's empty
  space copies the workspace folder's own path.

- **The decision form says what it is asking.** A gate's decision is labelled with the
  name the program binds it to, such as `approved`, instead of its type. Its `///` doc is
  shown beside it, in the run panel and the MCP bench. A `bool` decision is a labelled
  checkbox with its description below.

- **Stages ask for their own inputs.** A run is started with the workflow's inputs only.
  When it pauses on entering a stage whose inputs are missing (`awaiting_inputs`):
  - the stage card shows "needs …", highlighted;
  - the run panel shows a form with only those inputs;
  - "Continue stage S" resumes the run passing just them as `--input`s.

  The run inputs popover groups each stage's inputs under it. They are optional there, so
  filling them in runs straight through. Resume and "↻ redo" on a stage send only that
  stage's inputs. A resume refused for a missing stage input stays resumable.
- **Stage inputs are shown one step at a time, with the journey to the rest.**
  - **Workflow inspector.** For a staged workflow it shows the inputs of the step you are in:
    what the run needs to start, or the open (or focused) stage's. Under them, a list of every
    step in run order (Start, then each stage) names what each asks for; click one to go to
    it. A stage input with no default reads "on entry" instead of "required".
  - **Run inputs popover.** It asks for the start inputs. Later stages are folded, each saying
    what it will ask for when the run reaches it; open one to give its inputs now.
- **The MCP test bench guides a staged workflow's run.**
  - **Arguments.** A tool's arguments follow the run: step 1 is what it needs to start, then
    each stage in run order. With run/start a stage's inputs are folded away, asked for when
    the run reaches it, and can still be given now. A workflow whose stages stop for inputs
    starts with run/start by default. With tools/call, which can't resume, the inputs a
    stage would stop for are required, and a link switches to run/start. Arguments follow
    the declaration order (`"x-mhl-order"`), not alphabetical.
  - **Runs.** A run shows its stages: done, the one it is in or paused at (and what it needs),
    and what the ones ahead will ask for.
  - **Resume.** A run paused for a stage's inputs asks run/resume for only those, each
    required, and sends nothing else.
  - **Paused tools/call.** It says which inputs it stopped for.
- **The MCP test bench answers typed gates.** A run paused at `pause(..., decision: T)`
  (`awaiting`) shows the decision form the run panel uses, one field per part of T, built
  from its schema. "run/resume with decision" sends `{runId, decision}` and no arguments. A
  decision the server refuses is shown, and the run stays paused. A paused `tools/call` names
  the decision type its gate waits for.

### Changed

- **The file side bar mirrors the workspace.**
  - **What it lists.** Every file and folder shows: a script without an extension
    (`agilespec`), `check.sh`, `LICENSE`, images, `.py` and `.txt` files, and hidden ones
    like `.gitignore`. Before, only `.mh`/`.mhl`, `.md`, `.json` and env files showed, so a
    folder of anything else looked empty. Only `.git` (and other VCS folders), `.DS_Store`
    and `Thumbs.db` are left out.
  - **Large folders.** Dependencies and build output (`node_modules`, `target`, `dist`,
    `vendor`, a Python virtualenv) are listed but not walked into, and say so. A folder with
    more than 20 000 entries is listed in part, with a note saying so.
  - **Folded at first.** Hidden folders (`.mhl`, `.mhl-cache`), `__pycache__` and those
    listed without contents start folded, as in VS Code. What you open is remembered.
  - **Opening files.** Any text file opens in the editor, highlighted by name, extension or
    `#!` line: Python, shell, YAML, TOML, JavaScript/TypeScript, CSS, INI, XML,
    Dockerfile, Makefile, SQL. A binary file or one over 5 MB is not opened, and a message
    says why; there is no silent failure.

- **The code editor highlights `base.`.** It applies to the base fragment's state of a
  `partial` workflow, including `base.{f} = ...`. Inside a `"${...}"`, `self.` and `base.`
  are highlighted as outside strings. The grammar is vscode-mhl's.
- **Inputs show their `///` documentation.** It appears in the run inputs popover, in a
  stage's input form, and on a line under the input in the workflow inspector. The MCP test
  bench shows it in the arguments' Description column, from the `inputSchema`.
- **The MCP test bench runs a workflow that may pause with run/start only.** A `tools/call`
  can't resume, so it would stop for good at the first gate or at a stage asking for inputs.
  - **Over HTTP.** For such a workflow (`_meta["mhl.run"].pauses`, or a stage input with no
    default) the method is fixed to run/start. A note under the URL says where it pauses and
    why tools/call is not offered.
  - **Over stdio**, where only tools/call exists, the note offers to restart on HTTP.
  - **Workflows that never pause** keep the choice. The picker is now a menu saying what each
    method does: tools/call waits for the result and can't resume a pause; run/start returns
    a runId, followed and resumed under Runs.
- **The MCP test bench shows a response pane only once there is a response.** Before
  anything is sent, the request (a tool's arguments, a resource, a raw request) takes the
  whole height instead of half, so a staged workflow's last steps are no longer cut off by an
  empty "Click Send" area. The pane appears when a request is sent, with its spinner, then
  the reply.

### Fixed

- **A resume refused for an input of the wrong type can be resumed again.** The run panel
  now offers "Fix cmd…" instead of treating the run as over, and Resume stays available.
  Before, the refusal showed as "other". The runtime now reports it as `invalid_inputs`
  with `resumable`.
- **A run input the run would refuse is caught in the form.** This covers a list typed as
  plain text, a number that isn't one, and a bool other than true/false. The field says what
  it must be. A `string[]` typed as a command line offers its words, e.g. `Use ["ls","-la"]`
  for `ls -la`. Run, Resume and a stage's Continue wait until it is fixed. Before, the run
  started and failed with `"Ls" is not valid JSON for a string[] value`.
- **An enum input from another fragment is a dropdown of its variants.** An input of a
  partial workflow can be declared in a fragment that imports its enum, such as AgileSpec's
  `specification_mode`. Its field was free text, with the enum-qualified default as
  placeholder. That invited values like `SpecificationMode.New`, which the run refused.
- **A long choice no longer pushes an input's field past the form.** A select was as wide
  as its longest option and now fits its column. An enum's default shows as its variant,
  such as `default (Existing)` instead of `default (SpecificationMode.Existing)`.
- **Run works with a fragment of a partial workflow open.** Run, Resume and the dry-run
  load the file that starts the workflow, the one with the `entry` fragment, as the diagram
  already did. Before, they loaded the open fragment. That fragment has no `entry` and does
  not import the others, so the run failed with "expected exactly one `entry step` … found 0".
- **Several gotos back up from one step no longer fork.** Each now leaves the step's side from
  its own point and climbs in its own lane. AgileSpec's PrepareRevision, which goes back to
  Specification or Implementation, is an example. Before, they left from one shared point,
  climbed together, then split with a jog.

## 0.7.0

### Added

- `.mhl` files — the alias of `.mh` — show in the explorer and open as mhl: highlighting,
  the diagram, runs, and the explorer's rename/drag treat them like `.mh`. New files are
  still created as `.mh`.

## 0.6.0

### Changed

- **Stages open on their own diagram.** A workflow with stages is drawn as its
  phases: each stage is one card (its steps listed, with their run status), and
  the gotos between two stages are merged into one edge, their conditions joined.
  Click a card to open the stage: its steps in its box, with only the steps,
  routes and stages they come from or go to drawn around it. A stage declared in
  another fragment opens that file, so its steps can be edited. The bar over the
  diagram leads back to the whole workflow (or press Esc), and **All steps** shows
  every stage expanded, as before.
- **The phases line up.** The path a run takes when no condition holds — each
  step's fallthrough or unconditional `goto` — is drawn first and straight, so the
  stages stand in one column from Start to End and the conditional exits (a
  rejection, a revision) sit below them, instead of between two phases because
  their step was declared earlier. A stage card shows its name on a line of its own,
  its step count and file underneath.
- **Each edge leaves from the side that fits it.** The main line runs straight
  down the middle, from the centre of each step's bottom into the centre of the
  next one's top. A conditional exit off it (a rejection, a revision) leaves the
  step from the side its target is drawn on — the exits alternate left and right
  in the order they are declared, so one keeps its side in every view — and a goto
  back up (`revise_specs`) leaves and enters from the side, climbing beside the
  diagram instead of over the top. A condition that skips a step runs down its
  right side. A step's ↻ ask-again loop moved up by its header, out of the way.
- **An open stage and "All steps" are laid out like the whole workflow.** A stage's
  steps are laid out with the rest, in a band of layers of their own, and its box
  is drawn around them afterwards, instead of being laid out apart inside it:
  what comes before and after the stage lines up with its steps, and with every
  stage expanded the phases stand in one column, the exits below them.

## 0.5.0

### Added

- **A split workflow is drawn whole.** A `partial` workflow is graphed with
  `mhl graph --merged`, from the workspace file that declares its `entry` step, so
  every fragment shows in one diagram. Steps from another file are dashed, carry
  that file's name, and are read-only here: double-click one (or its file chip) to
  open its file; the inspector shows it with **Open file** / **Show in code**.
  Renaming or deleting a step that another fragment's `goto` targets is refused,
  and a name another fragment declares counts as taken.
- **Stages are boxes.** A stage — the `stage Name` on a `partial` fragment's
  header — is drawn as a titled box around that fragment's steps and parallel
  groups (an ELK compound node) in the whole-workflow diagram; a `goto` to the
  stage lands on the box, which takes its steps' status during a run, and a
  transition drawn onto it writes `goto <stage>`.
- **`stage` is highlighted** in the code editor (the shared TextMate grammar of
  the VS Code extension): the keyword and the stage's name, only in a header's
  `stage Name {`.
- **Redo a stage.** When a run has stopped (paused or failed), each stage box
  shows **↻ redo**: it resumes the run at that stage's first step
  (`mhl run --resume --from`), with the variables as of the stop.
- **Lint warnings look like warnings** in the inspector's Problems list (`warning ·`,
  amber) — such as a `goto` into the middle of another stage.
- **Resume a gate with a form.** A run paused at a typed gate
  (`pause(reason, decision: T)`) shows a decision form built from `T` — a select
  per enum, a checkbox per bool, a field per string/number — and **Resume with
  decision** passes it (`mhl run --resume --decision`). A gate step is labelled
  `Gate · T` on the diagram.

### Changed

- **Big diagrams read better.** Steps are laid out in the order a run reaches
  them, so a shared step declared early (a revision step in the entry fragment)
  sits after its callers instead of above the whole diagram, and a stage keeps
  its steps in the order they are written. A step's guard `fail(...)` no longer
  draws an edge to Fail: its ✕ badge lists the conditions on hover (a
  `goto match`/route arm to `fail` still goes to the Fail terminal). A step that
  asks again (`goto` itself) gets a short `↻` loop on its side, its conditions on
  hover, and a long condition label is cut with the full text in its tooltip. On
  the AgileSpec story workflow: 2386 → 775 px wide, 79 → 42 bends.

## 0.4.0

### Fixed

- **macOS: no more "is damaged and can't be opened".** The app bundle is now
  ad-hoc signed as a whole (`bundle.macOS.signingIdentity: "-"`), not just its
  executable by the linker, so Info.plist and resources are sealed. A downloaded
  copy now gets Gatekeeper's "could not verify" prompt, which System Settings →
  Privacy & Security → **Open Anyway** clears without a terminal. Still not
  Developer ID–signed or notarized.

## 0.3.0

### Added

- **Light/dark theme switch.** A toolbar button next to the runtime version cycles
  the theme through System → Light → Dark. System, the default, follows the OS as
  before and still switches live when the OS does. The choice is remembered across
  launches and applies to the whole window: panels, diagram, code editor and the
  native title bar.

## 0.2.0

### Added

- **Native ARM builds.** Windows on ARM gets its own installer
  (`mhl.studio_X.Y.Z_arm64-setup.exe`) instead of the x64 one under emulation. There
  is no ARM64 `.msi`, because WiX does not support it. Linux on ARM gets an
  `.AppImage`, a `.deb` and an `.rpm`. Each bundles the `mhl` runtime built for ARM64.

## 0.1.0

First public preview. The installers are not code-signed yet.

### Added

- **A workflow diagram kept in sync with the code.** The diagram is drawn from the
  `.mh` file (`mhl graph`). Every diagram action becomes a minimal text edit, as one
  undoable step, and comments and formatting outside it are never touched.
- **States bar:** drag Pass, Choice, Parallel, Human approval, Succeed and Fail onto
  the diagram.
- **Routes on the diagram.** A `route` is a node of its own: callers point at it and
  its arms leave it. An `entry route` is where Start leads. A route no step calls is
  drawn apart, with its arms listed inside.
- **Calls in a step,** one box per agent or tool call. Drop a tool method or an agent
  on a step to add the call, or on empty space for a new step.
- **Toolbox** of the folder's tools, agents, prompts, MCP servers, memory and types.
  Using one from another file adds the `import`, and marks it `export` in its own
  file when needed.
- **Tool builder:** rename a tool, edit its methods' signatures and bodies, and
  **Run method** with real arguments.
- **Code editor** with MHL highlighting and the `mhl lsp` language server.
- **Live runs:** an inputs form, each step's status and the path taken on the
  diagram, event history, logs and final variables. Pause, resume and cancel.
- **MCP test bench** (the toolbar's **Editor | MCP** switch): serves the open folder with
  `mhl serve mcp`, over stdio or HTTP, and calls it like an API client would. You pick a
  tool, fill in a form generated from its `inputSchema`, and **Send**. The response comes
  back as highlighted, foldable JSON, with JSON held in strings shown decoded, or as raw
  text or a table. It also covers the workflow manifests, async runs over HTTP (start,
  follow, resume a paused run, cancel) and raw requests. A console logs every JSON-RPC
  message.
- **New files from templates** that already lint clean: workflow, tool, agent,
  prompt, memory, MCP server, type, enum and test.
- Installers for macOS (Apple Silicon and Intel), Windows and Linux, each bundling
  the `mhl` runtime it was built with.

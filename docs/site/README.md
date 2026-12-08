# MHL documentation site

Public documentation for the Meta-Harness Language. The site is static and the
playground runs the MHL runtime compiled to WebAssembly in a browser worker.

| File | What it is |
| --- | --- |
| `index.html` | Short introduction with an abstract workflow illustration and links to the first run and examples. |
| `start.html` | CLI installation, a runnable `hello.mh`, and a follow-up example that branches based on input. |
| `examples.html`, `examples-runner.js` | Six examples that run in the browser, including a resumable approval and contract tests. The model-backed refinement example runs in a terminal. |
| `docs.html` | Architecture diagram and index of task guides, the language reference, and advanced documentation. |
| `why-mhl.html` | Comparison with framework-based orchestration and an overview of how MHL works with agent harnesses, including capability gaps. |
| `benchmark.html`, `benchmark-en.html` | Portuguese and English MHL × LangGraph comparison of four AWS runs on x86 and Graviton on 2026-12-08, with charts, architecture diagrams, methodology, cost estimates, and raw results. Both pages share the benchmark styles, chart script, and data files. |
| `home.css`, `home.js` | Responsive layout, light/dark themes, en/pt translation, and copy controls for the introductory pages. Reuses the playground tokenizer without its editor UI. |
| `home-redirects.js` | Compatibility redirects for links to sections previously hosted on the homepage. |
| `home.test.cjs` | Checks navigation, links, copy targets and legacy fragments. Optional runtime checks run the first workflow, routing, loop ceilings, fan-out/wait policies, parallel steps, pause/resume, and typed contracts. |
| `playground.html`, `playground-en.html` | Portuguese and English playgrounds: 18 lessons in four sections, editable MHL, per-lesson drafts, explicit completion, challenges, source links, downloads, and CLI commands. |
| `playground-lessons.js` | Complete `.mh` programs and teaching notes, from values to loops, deadlines, concurrency, recovery, routing, and MCP/A2A. |
| `playground-lessons.en.js` | English lesson text, comments, and program messages; preserves the original lesson IDs, filenames, and execution contracts. |
| `playground-core.js`, `playground.js`, `playground.css` | Editor, syntax highlighting, lesson state, run controls, and responsive layout. |
| `playground-runner.js`, `playground-worker.js` | Shared browser execution used by Examples and Playground. The worker loads the compiled Go runtime on the first run. |
| `playground.test.cjs` | Node regression tests with optional integration against the CLI and WebAssembly builds. |
| `download.html`, `download.css`, `download.js` | The download page: detects the visitor's system, then reads the latest `studio-v*` and `v*` releases from the GitHub API (cached 15 min in `sessionStorage`) to link the right studio installer, CLI archive and `.vsix` directly, beside the CLI one-liners and the VS Code Marketplace/Open VSX links. Without JavaScript, or when the API can't be reached, every button still leads to the matching releases page; while no `studio-v*` release exists it says so and offers build-from-source. |
| `download.test.cjs` | Download-page link checks, and unit tests of `download.js`'s system detection and release/asset picking (against the real `v1.11.1` asset names and tauri-action's installer names). |
| `Docs-Reference.dc.html` | The canonical language reference. Copyable examples sit beside execution rules, standard-library signatures, and the formal grammar. |
| `Docs-Specification.dc.html`, `reference.html` | Redirects for older reference URLs. The specification redirect maps renamed or moved section anchors. |
| `language-docs.css`, `language-docs.js` | Shared documentation layout, search, code tabs, tables, and traces. |
| `language-docs.test.cjs` | Checks anchors and trace frames, and optionally runs the copyable examples with the MHL CLI. |
| `Docs-Servers.dc.html` | Serve example workflows over MCP stdio, Streamable HTTP, or A2A. Includes tabbed calls and traces for async progress, cancellation, and approval. Covers resources, caller ownership, state, and deployment options. |
| `Docs-Studio.dc.html` | Install Studio, explore the annotated window, and edit, run, or serve the tabbed SupportTriage example. Includes screenshots of the actual app and interactive diagrams for approval and drag-and-drop. |
| `Docs-Extensions.dc.html` | Install and call an extension, look up manifest and JSON-RPC examples, and trace provider selection and cancellation. Covers permissions, locks, and distribution bundles. |
| `Docs-Proposta.html` | A pt-BR executive deck, not part of the language documentation set. |
| `review-types.mh` | Shared type module retained for existing review examples. |
| `studio-guide.css` | Styles for screenshot figures and markers in the Studio window tour. |
| `extensions.css` | Storage architecture diagram styles in the extensions guide. |
| `support.js` | The design-canvas runtime the `.dc.html` pages load; generated, do not hand-edit. |

The reference and guides build their search indexes from the pages' headings,
examples, and expandable notes.
Traces illustrate the behavior of the linked examples with preset inputs. The CLI
runs the examples themselves. Use `data-example="filename.mh"` on a complete
MHL program to give its copyable block a filename and include it in lint checks.

The Portuguese playground loads its scripts in order: lessons, core, then UI.
The English page also loads `playground-lessons.en.js` immediately after the base
lessons. Serve both pages, their scripts, and the generated runtime assets over HTTP.

```sh
make -C src/mhl-runtime playground
python3 -m http.server 8000 --directory docs/site
```

Open `http://localhost:8000/playground.html` for Portuguese or
`http://localhost:8000/playground-en.html` for English.

## Playground maintenance

The playground lints and runs the edited source with the shared Go engine.
It accepts JSON inputs, shows output and test results, and keeps pause checkpoints
in the tab until the code changes or a new run replaces them. Reference output
describes the original lesson. The browser supplies a local `echo` adapter for the
agent examples. Remote integrations, other commands, and host files require the CLI.

Completion is user-controlled. Drafts, current lesson, and completed lesson IDs are
stored separately per language: the existing `mhl-playground-v2` key for Portuguese
and `mhl-playground-v2-en` for English. The language link preserves the current
lesson's URL fragment; it never translates or overwrites a user's draft. The examples page
links to the playground matching the selected language. The introductory pages share the
`mhl-lang` and `mhl-theme` preferences with the reference pages and stay usable if storage is unavailable.
Unavailable storage keeps editing functional for
the current tab. Tab moves focus by default; indentation is opt-in and Escape
restores focus navigation. Each lesson has a stable URL fragment.

Run browser-independent regression checks from the repository root:

```sh
node --test docs/site/*.test.cjs
```

To validate all original programs in both languages with the real parser/linter and run all local
examples (including iteration ceilings, timeout failure, and pause/resume), build
the runtime and pass its absolute path:

```sh
cd src/mhl-runtime
go build -o /tmp/mhl-playground-check ./cmd/mhl
cd ../..
MHL_BIN=/tmp/mhl-playground-check node --test docs/site/*.test.cjs
```

To test the browser worker against the compiled engine, build the playground and run
`MHL_WASM=1 node --test docs/site/playground.test.cjs`.

Integration checks generate files and runtime state in an isolated temporary
directory and remove them afterward. The MCP/A2A lesson is linted but never
executed by the tests: its URLs are placeholders and require user configuration.
The Claude-based refinement example is linted as shown, then executed
with an Echo substitute to verify its three rounds, fan-out and feedback without
calling a model. The other examples run as copied, including approval
in the same session and the assertions embedded in the typed workflow example.

## Keeping it honest

Every `.mh` snippet on these pages is meant to be accepted by the runtime in
`src/mhl-runtime`. To re-check after a language change, extract the
`<code class="language-mhl">` blocks and run them through `mhl lint`; standalone
programs must report *No problems found.* (Deliberate fragments — a few statements with
no enclosing pipeline, or a call to an agent declared elsewhere on the page — will
report a parse or "not found" error and are fine.)

## Publishing

The GitHub Pages workflow builds the runtime assets before uploading `docs/site`.

`benchmark.html` integrates the full comparative report from
`benchmark/runs/aws-relatorio-20261208/relatorio.html`. `benchmark-en.html`
translates the same snapshot and uses the same section anchors. The four
`benchmarks/aws-*/` directories hold the manifests and raw results. The
previous Mac run's data and the shared MASSIVE license are in
`benchmarks/20261208-135435/`. See the [benchmark README](../../benchmark/README.md)
for running the harness again.

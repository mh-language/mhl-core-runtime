# MHL documentation site

Public documentation for the Meta-Harness Language. The site is static and the
playground runs the MHL runtime compiled to WebAssembly in a browser worker.

| File | What it is |
| --- | --- |
| `index.html` | Short introduction with an abstract workflow illustration and links to the first run and examples. |
| `start.html` | CLI installation, a runnable `hello.mh`, and a follow-up example that branches based on input. |
| `examples.html` | Task links to six local workflows, a model-backed refinement example, and the playground. |
| `docs.html` | Index of task guides, the language reference, and advanced documentation. |
| `why-mhl.html` | Comparison with framework-based orchestration. |
| `home.css`, `home.js` | Responsive layout, light/dark themes, en/pt translation, and copy controls for the introductory pages. Reuses the playground tokenizer without its editor UI. |
| `home-redirects.js` | Compatibility redirects for links to sections previously hosted on the homepage. |
| `home.test.cjs` | Checks navigation, links, copy targets and legacy fragments. Optional runtime checks run the first workflow, routing, loop ceilings, fan-out/wait policies, parallel steps, pause/resume, and typed contracts. |
| `playground.html`, `playground-en.html` | Portuguese and English playgrounds: 18 lessons in four sections, editable MHL, per-lesson drafts, explicit completion, challenges, source links, downloads, and CLI commands. |
| `playground-lessons.js` | Complete `.mh` programs and teaching notes, from values to loops, deadlines, concurrency, recovery, routing, and MCP/A2A. |
| `playground-lessons.en.js` | English lesson text, comments, and program messages; preserves the original lesson IDs, filenames, and execution contracts. |
| `playground-core.js`, `playground.js`, `playground.css` | Editor, syntax highlighting, lesson state, run controls, and responsive layout. |
| `playground-worker.js` | Loads the compiled Go runtime on the first run and isolates editor execution from the page. |
| `playground.test.cjs` | Node regression tests with optional integration against the CLI and WebAssembly builds. |
| `download.html`, `download.css`, `download.js` | The download page: detects the visitor's system, then reads the latest `studio-v*` and `v*` releases from the GitHub API (cached 15 min in `sessionStorage`) to link the right studio installer, CLI archive and `.vsix` directly, beside the CLI one-liners and the VS Code Marketplace/Open VSX links. Without JavaScript, or when the API can't be reached, every button still leads to the matching releases page; while no `studio-v*` release exists it says so and offers build-from-source. |
| `download.test.cjs` | Download-page link checks, and unit tests of `download.js`'s system detection and release/asset picking (against the real `v1.11.1` asset names and tauri-action's installer names). |
| `Docs-Reference.dc.html` | The canonical language reference. Copyable examples sit beside execution rules, standard-library signatures, and the formal grammar. |
| `Docs-Specification.dc.html`, `reference.html` | Redirects for older reference URLs. The specification redirect maps renamed or moved section anchors. |
| `language-docs.css`, `language-docs.js` | Reference layout, search, and workflow traces. The reference shares the homepage's visual styles, preferences, and copy controls. |
| `language-docs.test.cjs` | Checks anchors and trace frames, and optionally runs the copyable examples with the MHL CLI. |
| `Docs-Servers.dc.html` | The server side of `mhl serve`: stdio and Streamable HTTP MCP transports, the async `run/*` methods and their `mhl_run_*` control tools, `pause()`/`run/resume` for human-in-the-loop, `mhl://` resources, per-caller ownership, `--state-dir`, and A2A skills. |
| `Docs-Studio.dc.html` | mhl studio, the optional desktop IDE: install (and the unsigned-installer caveats), an annotated tour of the window over `assets/mhl-studio.png`, file templates and the agent picker, how each diagram shape maps to the language (steps, Choice, `route`/`entry route`, parallel/merge, pause, terminals), editing by drag and drop, the inspector, the tool builder, the code editor, running (live status, pause/resume, events), the MCP test bench, the `support-desk` example every screenshot uses, and known limits. Screenshots live in `assets/studio/` (WebP, cropped from 2× captures of the real app). Uses `styles.css` + `docs-modern.css` and its own inline styles. |
| `Docs-Extensions.dc.html` | For runtime developers: external extension manifests, permissions, the newline-delimited JSON-RPC process protocol, and locked installation. |
| `Docs-Proposta.html` | A pt-BR executive deck, not part of the language documentation set. |
| `review-types.mh` | Shared type module retained for existing review examples. |
| `styles.css`, `docs-modern.css`, `serve.css`, `extensions.css` | Stylesheets for the extension, server, and Studio guides. |
| `support.js` | The design-canvas runtime the `.dc.html` pages load; generated, do not hand-edit. |

The language reference builds its search index directly from the page's headings,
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

# MHL documentation site

The public site of the Meta-Harness Language, deployed as-is to GitHub Pages
(<https://mh-language.github.io/mhl-core-runtime/>) by `.github/workflows/page.yml`. It is
static; the playground runs the MHL runtime compiled to WebAssembly in a browser worker. The
site is in English. Only the playground and the two benchmark reports also have a Portuguese edition.

## Main pages

They present the language: what MHL is, why it exists, how it thinks, its whole surface, and
the tools around it. Every page of the site loads `site.css` and `site.js` and shows the same
header and footer.

| File | What it is |
| --- | --- |
| `index.html` | Home. Code in the first screen (source, `mhl run`, `mhl serve mcp` tabs), what "meta-harness" means, the anatomy of a `.mh` file, seven language features with code, the developer loop, benchmark figures with their caveats, the ecosystem, learning paths (`#learn`). |
| `why-mhl.html` | The problem, the bet, a comparison with prompt-only harnesses and frameworks, MHL and harnesses (provides / scope and limits), when it fits and when it does not, what it is not, evidence, maturity and known limits. |
| `concepts.html` | The mental model: program model, execution, the four end states, recovery and resume, where state lives, inside an agent call, the determinism boundary, callers, runtime architecture, design principles. |
| `tour.html` | The language tour: every construct, chapter by chapter, with checked programs and links to playground lessons and the full reference. Its first program is the `main.mh` that `mhl init` writes. |
| `examples.html` | Complete, realistic programs, each with the commands to run it and real output. |
| `reference.html` | Language at a glance: declarations, types, operators, statements, every agent property, the standard library, the CLI, environment variables and limits. `mhl help` links here. A fragment this page does not have is forwarded to `Docs-Reference.dc.html` (the page used to be only that redirect). |
| `studio.html`, `studio.css` | mhl studio as a product: what the app is, the four places a workflow goes through (Chat, Designer, Packages, MCP), every feature with a screen of the app, what is new in the current version, and the installers. Its screens are `assets/studio/*.webp`, written by `src/mhl-studio/scripts/screens/shots.mjs` from the app itself. A studio release updates the version in its hero badge and its *New in* section. |
| `ecosystem.html` | Install, CLI, mhl studio, VS Code, playground, skills for coding agents, the official packages, the container recipe, release channels. |
| `site.css`, `site.js` | Shared styles (light and dark) and behavior for every page: theme (the `mhl-theme` preference), menu, MHL/shell/JSON highlighting with wrapped lines, copy buttons, tabs, table-of-contents tracking. |
| `redirects.js` | Fragments of the previous home and examples pages (`#start`, `#panel-approval`, …) open the place their content moved to. |
| `start.html`, `docs.html` | Redirects for pages of the previous site: Get started → `tour.html#hello` (`#install-*` → `ecosystem.html#install`), Documentation → `index.html#learn`. The README and older posts link to both. |
| `examples.test.cjs` | Lints, and runs the `test` blocks of, every complete program on the main pages with a real `mhl`. |
| `home.test.cjs` | Every page on `site.css`/`site.js` with one navigation; links, copy targets and anchors of the main, download, benchmark and playground pages; old fragments and redirects; the tour's `mhl init` sample; both benchmark reports and their published data. |

## Guides, playground, download and benchmark

These pages add their own sheet (and script) on top of `site.css`/`site.js`, under the same header
and footer as the main pages.

| File | What it is |
| --- | --- |
| `benchmark.html`, `benchmark-en.html` | Portuguese and English comparison of MHL, LangGraph, CrewAI, Microsoft Agent Framework and plain Python, one run at a time, from the AWS runs on x86 and Graviton of 2026-12-22 (accuracy and tokens: MHL × LangGraph, 2026-12-08), with charts, architecture diagrams, methodology, cost estimates, and raw results. Both pages share `benchmark.css`, `benchmark.js` (chart tooltips; `#lang-toggle`, the link to the other edition, keeps the section being read) and the data files. |
| `benchmark-concurrency.html`, `benchmark-concurrency-en.html` | Portuguese and English concurrency report of the same 2026-12-22 runs: the six engines as MCP servers and as cold processes under 1 to 64 concurrent clients, on x86 and Graviton, with throughput, latency, orchestration, memory and CPU charts, the suite's architecture, and raw results. Same `benchmark.css`/`benchmark.js` as the per-run report. |
| `playground.html`, `playground-en.html` | Portuguese and English playgrounds: 18 lessons in four sections, editable MHL, per-lesson drafts, explicit completion, challenges, source links, downloads, and CLI commands. |
| `playground-lessons.js` | Complete `.mh` programs and teaching notes, from values to loops, deadlines, concurrency, recovery, routing, and MCP/A2A. |
| `playground-lessons.en.js` | English lesson text, comments, and program messages; preserves the original lesson IDs, filenames, and execution contracts. |
| `playground-core.js`, `playground.js`, `playground.css` | Editor, syntax highlighting, lesson state, run controls, and responsive layout. The editor's highlight layer is a `<pre data-plain>`, which `site.js` leaves alone. |
| `playground-runner.js`, `playground-worker.js` | Browser execution for the playground. The worker loads the compiled Go runtime on the first run. |
| `playground.test.cjs` | Node regression tests with optional integration against the CLI and WebAssembly builds. |
| `download.html`, `download.css`, `download.js` | The download page: detects the visitor's system, then reads the latest `studio-v*` and `v*` releases from the GitHub API (cached 15 min in `sessionStorage`) to link the right studio installer, CLI archive and `.vsix` directly, beside the CLI one-liners and the VS Code Marketplace/Open VSX links. Without JavaScript, or when the API can't be reached, every button still leads to the matching releases page; while no `studio-v*` release exists it says so and offers build-from-source. |
| `download.test.cjs` | Download-page link checks, and unit tests of `download.js`'s system detection and release/asset picking (against the real `v1.11.1` asset names and tauri-action's installer names). |
| `Docs-Reference.dc.html` | The canonical language reference. Copyable examples sit beside execution rules, standard-library signatures, and the formal grammar. |
| `Docs-Specification.dc.html` | Redirect for an older reference URL. It maps renamed or moved section anchors. |
| `language-docs.css`, `language-docs.js` | Shared documentation layout, search, code tabs, tables, and traces. |
| `language-docs.test.cjs` | Checks anchors and trace frames, and optionally runs the copyable examples with the MHL CLI. |
| `Docs-Servers.dc.html` | Serve example workflows over MCP stdio, Streamable HTTP, or A2A. Includes tabbed calls and traces for async progress, cancellation, and approval. Covers resources, caller ownership, state, and deployment options. |
| `Docs-Studio.dc.html` | Install Studio, explore the annotated window, start in the Chat, edit on the diagram, add a package, and run the tabbed SupportTriage example from the MCP mode. Includes screenshots of the actual app (`src/mhl-studio/scripts/screens`) and interactive diagrams for approval and drag-and-drop. The example's files are those of `src/mhl-studio/scripts/screens/demo/support-desk`. |
| `Docs-Extensions.dc.html` | Install and call an extension, look up manifest and JSON-RPC examples, and trace provider selection and cancellation. Covers permissions, locks, and distribution bundles. |
| `mhl-one-page.html` | A pt-BR one-page pitch, not linked from the site. |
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
lesson's URL fragment; it never translates or overwrites a user's draft. Every page shares the
`mhl-theme` preference and stays usable if storage is unavailable.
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

On the main pages, every complete program is written as
`<code class="language-mhl" data-example="page-name.mh">`; blocks without `data-example` are
deliberate fragments. `data-env="NAME=value"` swaps a model CLI for a stand-in in that program's
tests, and names with a folder (`ex-release/main.mh`) are written side by side, so multi-file
examples can import each other. `examples.test.cjs` lints each one (a warning that an official
package is not installed is allowed) and runs its `test` block. The guides use `data-example`
for `language-docs.test.cjs` instead.

```sh
cd src/mhl-runtime && go build -o /tmp/mhl ./cmd/mhl && cd ../..
MHL_BIN=/tmp/mhl node --test docs/site/examples.test.cjs
```

Terminal output on the main pages was captured from real runs (3.5.1), with stand-in agents
where a model would be called. Re-capture it when a change alters what a command prints.

## Publishing

The GitHub Pages workflow builds the runtime assets before uploading `docs/site`.

A language release changes two hand-written version mentions: the hero eyebrow of `index.html`
(`v3.5`) and the *Latest* column of `ecosystem.html#releases`. The download page reads the
releases API and needs no edit.

`benchmark.html` and `benchmark-en.html` are generated, `<main>` and head metadata only, by
`benchmark/site_benchmark.py` from the two runs in
`benchmarks/aws-{x86_64,arm64}-20261222-173955/`, and from the previous two,
`benchmarks/aws-*-20261220-122129/`, only to say what changed since. Edit the generator, not the pages, except for
three parts it keeps from the page: the header, the footer, and the accuracy and token sections
(`#qualidade`, `#tokens`), which come from the x86 run of 2026-12-08. The earlier runs stay
published because the pages link to them: `benchmarks/aws-*-20261208-*/`,
`benchmarks/aws-*-20261209-*/`, `benchmarks/aws-*-20261219-*/`, `benchmarks/aws-*-20261220-*/` and the Mac run in `benchmarks/20261208-135435/`, which also holds
the MASSIVE license. See the [benchmark README](../../benchmark/README.md) for running the harness
again and for publishing a run.

`benchmark-concurrency.html` and `benchmark-concurrency-en.html` are generated the same way by
`benchmark/site_concurrency.py` from the same two runs; their header and footer come from
`benchmark.html`/`benchmark-en.html`. After changing the runs or a generator, rebuild with
`cd benchmark && .venv/bin/python site_benchmark.py && .venv/bin/python site_concurrency.py`, in
that order, and run `node --test home.test.cjs`. A generator stops when the data no longer
supports one of its sentences. `index.html` and `why-mhl.html` quote figures from these runs by
hand: update them too.

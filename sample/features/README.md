# features

Examples of mhl's higher-level building blocks — the declarations a pipeline is made of, and
how they're wired together at runtime.

- [agents/](agents/README.md) — declaring `agent`s and calling `.run()`
- [router/](router/README.md) — declaring a `router` over a set of agents and calling `.delegate()`
- [memory/](memory/README.md) — declaring `memory` stores and reading/writing them
- [prompts/](prompts/README.md) — declaring and rendering `prompt` templates, and their per-harness/model variants
- [pipelines/](pipelines/README.md) — wiring an agent into a `pipeline` `step`
- [browser/](browser/README.md) — a model browses the web in a real Chrome, through `extension browser` (`mhl.browser.playwright`, a prototype)
- [mcp/](mcp/README.md) — declaring an `extension mcp` and calling it with `.call(...)`
- [a2a/](a2a/README.md) — declaring an `extension a2a` and calling a remote A2A agent with `.send(...)`/`.agent_card()`/`.get_task(...)`/`.cancel(...)`
- [time/](time/README.md) — datetime as plain RFC3339 strings: `time.now/parse/format/add/diff/compare`
- [uuid/](uuid/README.md) — the `uuid` native namespace: `uuid.v4` (random) and `uuid.v7` (time-ordered)
- [fs/](fs/README.md) — the `fs` / `dir` native namespaces: `dir.clear` (create-or-empty a directory)
- [schemas/](schemas/README.md) — `schema Name from "file.json"`: a JSON Schema as `{content, path}`
- [cmd/](cmd/README.md) — the `cmd` native namespace: `cmd.exec`/`cmd.exec_all` with `timeout:`, `encoding:` and `cwd:`
- [git/](git/README.md) — the `git` native namespace: `git.status/diff/log/rev_parse/add/commit`
- [http/](http/README.md) — the `http` native namespace: one op per verb (`get/post/put/patch/delete/head/options`) plus `download`, with `query`, `body`/`text`/`form`, `auth`, `tls` (PEM client certificates), `proxy`, and secret redaction
- [html/](html/README.md) — the `html` native namespace: `html.parse` into plain `{tag, attrs, text, children}` nodes, `get_element(s)`/`get_element_by_id`/`get_attribute`/`get_text`/`to_html`
- [env/](env/README.md) — `.env` files: `./.env` (or `--env-file`) loaded before `mhl run`/`mhl test`, the shell's variables winning
- [evals/](evals/README.md) — `eval` declarations and `mhl eval`: a workflow scored over a set of cases, against thresholds and an earlier report
- [graph_and_events/](graph_and_events/README.md) — machine interfaces for tools: `mhl graph` (a workflow as a JSON graph with source spans) and `mhl run --format jsonl` (a run as streamed step events)

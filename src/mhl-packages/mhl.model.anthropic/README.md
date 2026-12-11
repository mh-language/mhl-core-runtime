# mhl-model-anthropic

The **official** Claude `model` extension for mhl. An agent whose `engine:` names a
declaration of this package is answered by Claude through the Claude API (the Messages API).
The tools the agent lists are the model's to call: this package runs the tool-use loop, and
the runtime runs each tool method the model asks for, in the program, under the agent's own
`guard`, `timeout`, `retry`, `cache` and tracing.

A `cli/*` agent hands the prompt to a coding CLI (Claude Code, Codex), which runs its own
tools. This engine is for the other case: a model with no CLI around it, whose only tools are
the `tool` methods the program declares.

## Use

```sh
mhl extension install mhl.model.anthropic   # once per project (or use a bundle that ships it)
```

```mh
extension model Claude from "mhl.model.anthropic" {
    api_key: env("ANTHROPIC_API_KEY")
    model: "claude-opus-5-5"
}

tool Repo {
    /// Reads a file of the repository.
    read_file(path: string): string -> fs.read(path)
}

agent Reviewer {
    engine: Claude
    tools: [Repo.read_file]
    timeout: 5m
}

workflow Review {
    step Ask { log(Reviewer.run(prompt: "Review src/main.go")) }
}
```

`tools:` lists tool methods (`Repo.read_file`) or whole tools (`Repo`: every method that is
not `internal`). The model sees each as `Tool-method`, described by the method's `///` doc
(else its signature), with its parameters as the input schema. A tool that fails, or gets
arguments of the wrong type, is not a failed call: its error goes back to the model, which
can try again. Tools run one at a time.

## Configuration

| Property | |
|---|---|
| `api_key` | Required. Use `env("ANTHROPIC_API_KEY")`: the host resolves it and redacts it from every output. It is sent as `Authorization: Bearer`. |
| `model` | The model id. Default `claude-opus-5-5`. |
| `system` | A system prompt for every call. |
| `max_tokens` | The most tokens of one reply. Default 16000. A reply cut off there fails the call. |
| `max_turns` | The most requests of one call: each turn after the first answers the tools the model asked for. Default 20. |
| `effort` | `low`, `medium`, `high`, `xhigh` or `max` (`output_config.effort`). Default: the model's own. |
| `fallbacks` | `default` or `off`. With `default`, a request the model declines is served by the fallback model the API picks for the refusal's category, in the same call (the `server-side-fallback-2026-07-01` beta). Default `default` for `claude-fable-5-2`, `claude-fable-5-1`, `claude-opus-5-5`, `claude-opus-5` and `claude-sonnet-5-5`, `off` for any other model. A refusal that is not served fails the call with its category. |
| `base_url` | The API's URL. Default `https://api.anthropic.com`. |

The agent's `timeout:` bounds the whole call, tools included; its `retry:` repeats it. The
properties a process reads (`command`, `args`, `env`, `cwd`, `sandbox`, `temperature`, …) do
not apply to a model engine, and lint and the runtime refuse them.

When the agent call passes a `schema:`, the system prompt asks for a reply that is only a JSON
value matching it; the runtime checks the reply against the schema itself.

The process sees no other environment variable than the proxy ones (`HTTPS_PROXY`,
`NO_PROXY`, …) and `SSL_CERT_FILE`/`SSL_CERT_DIR`.

## Embeddings

This package has no `embed`: the Claude API has no embeddings endpoint (Anthropic points to
Voyage AI for them). A program that answers with Claude embeds its texts with something else,
and keeps this engine for the agent:

- `mhl.model.openai` or `mhl.model.google`: a declaration that names an `embedding_model` has
  an `embed` method, and needs no `model` when it only embeds. `mhl.model.openai`'s
  `base_url` also reaches a local, free Ollama (`http://localhost:11434/v1`).
- A `tool` method of the program: `http.post` to an embeddings API, or `cmd.exec` of a local
  CLI that prints the vector, e.g. `ollama run nomic-embed-text "<text>"`.

Whichever it is, every vector of one `rag` collection (`mhl.rag.sqlite-vec`) must come from
the same embedding model: the model that answers does not matter.

## What a call returns

The runtime calls one operation, `generate(prompt, schema?, tools?)`, and gets:

```json
{"text": "…", "turns": 3,
 "usage": {"input_tokens": 5120, "output_tokens": 830,
           "cache_read_input_tokens": 4096, "cache_creation_input_tokens": 512}}
```

`input_tokens` counts every prompt token of every turn, cached or not. The runtime records
`input_tokens`, `output_tokens` and `turns` on the agent attempt's span
(`mhl.agent.input_tokens`, `mhl.agent.output_tokens`, `mhl.agent.turns`), and each tool run is
an `mhl.tool` span under it.

## Wire contract

While a `generate` call is in flight, the package asks the host to run a tool with the
extension → host request `tool.call`:

```json
{"id": 1, "method": "tool.call", "params": {"call": 7, "name": "Repo-read_file", "arguments": {"path": "a.go"}}}
```

`call` is the request id of the `generate` call. The reply's `result` is the tool's value; a
tool that fails replies with an error of code `tool_error`, whose message goes back to the
model as an `is_error` tool result. The host's `$/cancel` ends the call: its request to the
API and any `tool.call` it is waiting on.

## Build and test

```sh
make build test vet
make smoke MHL=/path/to/mhl   # fake Messages API in python3; exit 77 on a runtime without model engines
```

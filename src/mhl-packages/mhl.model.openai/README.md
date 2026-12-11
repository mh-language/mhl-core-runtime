# mhl-model-openai

The **official** OpenAI `model` extension for mhl. An agent whose `engine:` names a
declaration of this package is answered by an OpenAI model through the Responses API. The
tools the agent lists are the model's to call: this package runs the function-calling loop,
and the runtime runs each tool method the model asks for, in the program, under the agent's
own `guard`, `timeout`, `retry`, `cache` and tracing.

A `cli/*` agent hands the prompt to a coding CLI (Codex, Claude Code), which runs its own
tools. This engine is for the other case: a model with no CLI around it, whose only tools are
the `tool` methods the program declares. `mhl.model.anthropic` and `mhl.model.google` are the
same engine for Claude and Gemini.

A workflow can also call [`embed`](#embeddings) on a declaration itself: the vectors of its
texts, through the embeddings API, to fill or query a `rag` collection
(`mhl.rag.sqlite-vec`).

## Use

```sh
mhl extension install mhl.model.openai   # once per project (or use a bundle that ships it)
```

```mh
extension model GPT from "mhl.model.openai" {
    api_key: env("OPENAI_API_KEY")
    model: "gpt-6.2-sol"
}

tool Repo {
    /// Reads a file of the repository.
    read_file(path: string): string -> fs.read(path)
}

agent Reviewer {
    engine: GPT
    tools: [Repo.read_file]
    timeout: 5m
}

workflow Review {
    step Ask { log(Reviewer.run(prompt: "Review src/main.go")) }
}
```

`tools:` lists tool methods (`Repo.read_file`) or whole tools (`Repo`: every method that is
not `internal`). The model sees each as a function tool `Tool-method`, described by the
method's `///` doc (else its signature), with its parameters as the input schema, not in
strict mode (a defaulted parameter is optional). A tool that fails, or gets arguments of the
wrong type, is not a failed call: its error goes back to the model as the call's output,
prefixed `error: `, and the model can try again. Tools run one at a time.

## Configuration

| Property | |
|---|---|
| `api_key` | Required. Use `env("OPENAI_API_KEY")`: the host resolves it and redacts it from every output. It is sent as `Authorization: Bearer`. |
| `model` | Required to generate (an agent's engine). The model id. |
| `system` | A system prompt for every call (the request's `instructions`). |
| `max_tokens` | The most tokens of one reply, reasoning included (`max_output_tokens`). Default: the model's own. A reply cut off there fails the call. |
| `max_turns` | The most requests of one call: each turn after the first answers the function calls the model made. Default 20. |
| `effort` | `none`, `minimal`, `low`, `medium`, `high`, `xhigh` or `max` (`reasoning.effort`); a model takes some of these. Default: the model's own. |
| `base_url` | The API's URL. Default `https://api.openai.com/v1`. Another server that speaks the Responses API works too; `http://` only for a loopback host (the key is never sent in plain text elsewhere). |
| `embedding_model` | Required to [embed](#embeddings). The embedding model id, e.g. `text-embedding-3-small`. No default: vectors of two models do not compare. |
| `embedding_dimensions` | The length of each vector, for a model that can shorten it (`dimensions`; the `text-embedding-3-*` models can). Default: the model's own. |

The agent's `timeout:` bounds the whole call, tools included; its `retry:` repeats it. The
properties a process reads (`command`, `args`, `env`, `cwd`, `sandbox`, `temperature`, …) do
not apply to a model engine, and lint and the runtime refuse them.

When the agent call passes a `schema:`, the instructions ask for a reply that is only a JSON
value matching it; the runtime checks the reply against the schema itself.

The process sees no other environment variable than the proxy ones (`HTTPS_PROXY`,
`NO_PROXY`, …) and `SSL_CERT_FILE`/`SSL_CERT_DIR`: no `OPENAI_*` variable reaches the SDK.

### Stored responses

Each turn after the first is chained to the previous response with `previous_response_id`, so
the API keeps the responses of a call (`store`, the API's default) for as long as it keeps
stored responses. An organization with zero data retention, which cannot store responses,
cannot use this package yet. A model that declines answers with a refusal, which fails the
call; a response that ends `failed` or `incomplete` fails it too, with the API's reason.

## Embeddings

`embed(input, task?)` returns the embedding of each text, made by `embedding_model`. A
declaration that only embeds needs no `model`; one that names both is an agent's engine and an
embedder at once.

```mh
extension model Embedder from "mhl.model.openai" {
    api_key: env("OPENAI_API_KEY")
    embedding_model: "text-embedding-3-small"
}

workflow Index {
    step Embed {
        const one = Embedder.embed("How many vacation days do I have?")
        const many = Embedder.embed(["first chunk", "second chunk"], task: "document")
        log("${one.size()} numbers, ${many.size()} vectors")
    }
}
```

- `input` is a string, answered with one vector (`number[]`), or an array of strings,
  answered with one vector per text in the same order. An empty array is answered `[]`
  without a request; an empty text fails the call.
- Many texts are sent in requests of at most 2048 texts and 300,000 bytes, one after the
  other; the call returns all the vectors together.
- A reply carries at most 8 MiB: about 200 vectors of 3072 numbers, 400 of 1536, 850 of 768.
  A call with more fails, with no request after the one that shows it, and the error says
  how many texts fit. Embed a long list a slice at a time, e.g.
  `texts.enumerate().filter((e) -> e.index < 200).map((e) -> e.value)`.
- `task` (`"document"` or `"query"`) is accepted so a workflow can move to
  `mhl.model.google`, which embeds the two differently. OpenAI's models embed both the same
  way, so it changes nothing here.
- The numbers are float32s, the models' own precision. The usage is not returned; the API
  bills each request by its tokens.

`base_url` reaches any server that speaks the OpenAI embeddings API. Ollama, for one, is
free and local (`ollama pull nomic-embed-text`). It ignores the key, but the package requires
one:

```mh
extension model Local from "mhl.model.openai" {
    api_key: "ollama"
    base_url: "http://localhost:11434/v1"
    embedding_model: "nomic-embed-text"
}
```

## What a call returns

An agent call runs the operation `generate(prompt, schema?, tools?)`, which returns:

```json
{"text": "…", "turns": 3,
 "usage": {"input_tokens": 5120, "output_tokens": 830,
           "cache_read_input_tokens": 4096, "reasoning_tokens": 512}}
```

`text` is the reply's messages, leaving out a `commentary` message (a progress note between
function calls). `input_tokens` counts every prompt token of every turn, cached or not;
`output_tokens` counts reasoning tokens too. The runtime records `input_tokens`,
`output_tokens` and `turns` on the agent attempt's span (`mhl.agent.input_tokens`,
`mhl.agent.output_tokens`, `mhl.agent.turns`), and each tool run is an `mhl.tool` span under
it.

## Wire contract

While a `generate` call is in flight, the package asks the host to run a tool with the
extension → host request `tool.call`:

```json
{"id": 1, "method": "tool.call", "params": {"call": 7, "name": "Repo-read_file", "arguments": {"path": "a.go"}}}
```

`call` is the request id of the `generate` call. The reply's `result` is the tool's value; a
tool that fails replies with an error of code `tool_error`, whose message goes back to the
model as the function call's output. The host's `$/cancel` ends the call: its request to the
API and any `tool.call` it is waiting on.

## Build and test

```sh
make build test vet           # Go 1.26 (the OpenAI Go SDK's minimum)
make smoke MHL=/path/to/mhl   # fake Responses and embeddings API in python3; exit 77 on a runtime without model engines
```

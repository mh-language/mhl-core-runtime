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
| `model` | Required. The model id. |
| `system` | A system prompt for every call (the request's `instructions`). |
| `max_tokens` | The most tokens of one reply, reasoning included (`max_output_tokens`). Default: the model's own. A reply cut off there fails the call. |
| `max_turns` | The most requests of one call: each turn after the first answers the function calls the model made. Default 20. |
| `effort` | `none`, `minimal`, `low`, `medium`, `high`, `xhigh` or `max` (`reasoning.effort`); a model takes some of these. Default: the model's own. |
| `base_url` | The API's URL. Default `https://api.openai.com/v1`. Another server that speaks the Responses API works too; `http://` only for a loopback host (the key is never sent in plain text elsewhere). |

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

## What a call returns

The runtime calls one operation, `generate(prompt, schema?, tools?)`, and gets:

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
make smoke MHL=/path/to/mhl   # fake Responses API in python3; exit 77 on a runtime without model engines
```

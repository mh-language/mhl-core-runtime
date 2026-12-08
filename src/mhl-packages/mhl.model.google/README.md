# mhl-model-google

The **official** Gemini `model` extension for mhl. An agent whose `engine:` names a
declaration of this package is answered by a Gemini model through the Gemini API
(`generateContent`). The tools the agent lists are the model's to call: this package runs the
function-calling loop, and the runtime runs each tool method the model asks for, in the
program, under the agent's own `guard`, `timeout`, `retry`, `cache` and tracing.

A `cli/*` agent hands the prompt to a coding CLI (Gemini CLI, Claude Code), which runs its own
tools. This engine is for the other case: a model with no CLI around it, whose only tools are
the `tool` methods the program declares. `mhl.model.anthropic` and `mhl.model.openai` are the
same engine for Claude and OpenAI models.

## Use

```sh
mhl extension install mhl.model.google   # once per project (or use a bundle that ships it)
```

```mh
extension model Gemini from "mhl.model.google" {
    api_key: env("GEMINI_API_KEY")
    model: "gemini-3.8-flash"
}

tool Repo {
    /// Reads a file of the repository.
    read_file(path: string): string -> fs.read(path)
}

agent Reviewer {
    engine: Gemini
    tools: [Repo.read_file]
    timeout: 5m
}

workflow Review {
    step Ask { log(Reviewer.run(prompt: "Review src/main.go")) }
}
```

`tools:` lists tool methods (`Repo.read_file`) or whole tools (`Repo`: every method that is
not `internal`). The model sees each as a function `Tool-method`, described by the method's
`///` doc (else its signature), with its parameters as the JSON Schema of its arguments
(`parametersJsonSchema`). A tool that fails, or gets arguments of the wrong type, is not a
failed call: its error goes back to the model as the function response `{"error": "…"}`
(else `{"output": value}`), and the model can try again. Tools run one at a time.

## Configuration

| Property | |
|---|---|
| `api_key` | Required. Use `env("GEMINI_API_KEY")`: the host resolves it and redacts it from every output. It is sent as `x-goog-api-key`. |
| `model` | Required. The model id. |
| `system` | A system prompt for every call (the request's `systemInstruction`). |
| `max_tokens` | The most tokens of one reply (`maxOutputTokens`). Default: the model's own. A reply cut off there fails the call. |
| `max_turns` | The most requests of one call: each turn after the first answers the function calls the model made. Default 20. |
| `effort` | `minimal`, `low`, `medium`, `high` or `xhigh` (`thinkingConfig.thinkingLevel`); a model takes some of these. Default: the model's own. |
| `base_url` | The API's URL. Default `https://generativelanguage.googleapis.com`. |

The Gemini API only, with an API key: Vertex AI, which authenticates with Google Cloud
credentials, is not supported.

The agent's `timeout:` bounds the whole call, tools included; its `retry:` repeats it. The
properties a process reads (`command`, `args`, `env`, `cwd`, `sandbox`, `temperature`, …) do
not apply to a model engine, and lint and the runtime refuse them.

When the agent call passes a `schema:`, the system instruction asks for a reply that is only a
JSON value matching it; the runtime checks the reply against the schema itself.

The process sees no other environment variable than the proxy ones (`HTTPS_PROXY`,
`NO_PROXY`, …) and `SSL_CERT_FILE`/`SSL_CERT_DIR`: no `GEMINI_*`/`GOOGLE_*` variable reaches
the SDK.

Each turn after the first sends the whole conversation, the model's turns as they came (their
thought signatures included). A prompt the API blocks fails the call with its block reason; so
does a reply that stops for safety, recitation, a blocklist, prohibited content or sensitive
personal data, or that does not finish for another reason (a malformed function call, …).

## What a call returns

The runtime calls one operation, `generate(prompt, schema?, tools?)`, and gets:

```json
{"text": "…", "turns": 3,
 "usage": {"input_tokens": 5120, "output_tokens": 830,
           "cache_read_input_tokens": 4096, "thoughts_tokens": 512}}
```

`text` is the reply's parts, leaving out thoughts. `input_tokens` counts every prompt token of
every turn, cached or not; `output_tokens` counts the reply and the thinking,
`thoughts_tokens` the thinking alone. The runtime records `input_tokens`, `output_tokens` and
`turns` on the agent attempt's span (`mhl.agent.input_tokens`, `mhl.agent.output_tokens`,
`mhl.agent.turns`), and each tool run is an `mhl.tool` span under it.

## Wire contract

While a `generate` call is in flight, the package asks the host to run a tool with the
extension → host request `tool.call`:

```json
{"id": 1, "method": "tool.call", "params": {"call": 7, "name": "Repo-read_file", "arguments": {"path": "a.go"}}}
```

`call` is the request id of the `generate` call. The reply's `result` is the tool's value; a
tool that fails replies with an error of code `tool_error`, whose message goes back to the
model in the function response. The host's `$/cancel` ends the call: its request to the API
and any `tool.call` it is waiting on.

## Build and test

```sh
make build test vet
make smoke MHL=/path/to/mhl   # fake Gemini API in python3; exit 77 on a runtime without model engines
```

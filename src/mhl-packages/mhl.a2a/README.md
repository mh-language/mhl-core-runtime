# mhl-a2a

The **official** `a2a`-kind [mhl extension](https://github.com/mh-language/mhl-core-runtime/blob/main/docs/site/Docs-Extensions.dc.html):
a client for remote agents that speak the [Agent2Agent (A2A)](https://a2a-protocol.org)
protocol, revision **0.2.x**, which means JSON-RPC 2.0 over HTTP(S) with header authentication.
It is stateless. Every call is an independent request, and a blocking `send()` polls
`tasks/get` until the task ends, keeping nothing but the task id.

It replaces the A2A client built into the mhl runtime. It has the same id (`mhl.a2a`), the
same declaration and the same results. The runtime ranks providers by origin: a package a
project locks, then one bundled with the runtime, then the built-in. So once this package is
installed or bundled, it serves every `extension a2a` declaration, and the built-in stays only
as a fallback.

> **Runtime.** Needs an mhl runtime newer than v2.3.0: one that lets a package replace a
> built-in, and that reads `sensitive [...]` and `permissions.environment` in a manifest.
> v2.3.0 and older cannot load this package; they use their built-in client.

```mhl
extension a2a Translator {
    url: "https://agents.example.com/a2a"
    headers: {
        "Authorization": "Bearer " + env("A2A_TOKEN")
    }
    poll_interval: 1s     # default
    poll_timeout: 120s    # default
}

pipeline Translate {
    step ask {
        var r = Translator.send("Translate 'hello world' to French")
        log(r.text)       # the task's text artifacts, then its status message
    }
}
```

## Properties

| property | type | |
|---|---|---|
| `url` | string | The agent's JSON-RPC endpoint. Required. The Agent Card is read from `/.well-known/agent-card.json` on the same origin. |
| `headers` | object | Sent with every request. `Authorization`, `Proxy-Authorization` and `Cookie` are **sensitive**: the runtime redacts their values from all output, even when written as literals. |
| `poll_interval` | duration | Delay between `tasks/get` polls while a sent task is still working. Default `1s`. |
| `poll_timeout` | duration | Give up polling a sent task after this. Default `120s`. |

A duration literal (`5ms`, `2s`) is evaluated by the runtime. A string such as `"2s"` (for
example from `env(...)`) is accepted too.

## Methods

| method | |
|---|---|
| `send(message, context?)` | `message/send` (blocking), then `tasks/get` until the task is `completed`, `canceled`, `failed` or `rejected`. Pass `context` (a context id) to continue a prior conversation. |
| `agent_card()` | `GET /.well-known/agent-card.json`: the agent's advertised capabilities, as an object. |
| `get_task(id, history_length?)` | `tasks/get` for one task id. `history_length` caps the messages in its history. |
| `cancel(id)` | `tasks/cancel` for one task id. |

`send`, `get_task` and `cancel` return one of two shapes:

```text
{kind: "message", text, parts, message_id, context_id}
{kind: "task", task_id, context_id, state, text, artifacts, history, status}
```

A task's `text` is the text parts of its artifacts, then of its status message, one per line.
A task that stops in `input-required` or `auth-required` is an error: the client cannot
supply that input.

## Differences from the built-in client

Errors read the same (`Translator.send: a2a: call "message/send" to agent "Translator"
failed: …`). These are the differences:

- **Cancellation.** The handshake advertises the `cancel` capability. When a run is cancelled
  or a step times out, the runtime's `$/cancel` stops that call's HTTP request or polling at
  once. The built-in kept polling until `poll_timeout`.
- **User-Agent.** Requests carry `User-Agent: mhl-a2a/<version>` instead of Go's default. A
  `User-Agent` entry in `headers:` overrides it.
- **Environment.** The process inherits only the proxy and CA variables
  (`HTTP(S)_PROXY`, `NO_PROXY` in either case, `SSL_CERT_FILE`, `SSL_CERT_DIR`), which is what
  the client needs to reach an agent the way the runtime would.
- **Reply size.** The extension protocol carries at most 8 MiB per message. A larger result
  is an error for that call, not a broken connection.
- **Argument errors** read `Translator.send: requires a non-empty string message as its
  first argument`. The built-in had no colon after the method name.

## Permissions

`network: ["*"]` (any agent URL), `secrets: []` (credentials come in resolved through
`env(...)` in `headers:`), and `environment` as above. The runtime enforces `secrets` and
`environment`. `network` is advisory: the runtime warns once per run for an extension a
project installs, and not for one bundled with the runtime.

## Layout

| File | |
|---|---|
| `src/main.go` | JSON-RPC loop: concurrent calls, `$/cancel`, shutdown, the 8 MiB reply cap |
| `src/ops.go` | the four operations, declaration → config, result normalization |
| `src/client.go` | the A2A 0.2.x client (JSON-RPC over HTTP, Agent Card, polling) |
| `src/*_test.go` | unit tests against `httptest` agents, and the wire protocol through pipes |
| `extension.mh` | manifest and declaration, in a single file |
| `smoke.sh` | end-to-end run through the mhl runtime against a fake agent (python3, 127.0.0.1) |

Standard library only, so there is nothing to vendor and nothing in the runtime's `go.mod`.

## Build & test

```sh
cd mhl.a2a
make build      # -> bin/mhl-a2a  (host arch; ad-hoc codesigned on macOS)
make test       # unit + wire-protocol tests (no network beyond 127.0.0.1)
make vet
make smoke      # build + install into a scratch project + run against a fake A2A agent
make dist       # dist/mhl-a2a/: metadata only (extension.mh, README.md)
make release    # dist/mhl-a2a/ + bin/mhl-a2a-<goos>-<goarch> x6, then dist/release/mhl-a2a.tar.gz
```

`smoke.sh` exits 77 (skipped) on a runtime that cannot load the package.
`package_release.py smoke` accepts that for a snapshot build and fails a `packages-v*`
release on it.

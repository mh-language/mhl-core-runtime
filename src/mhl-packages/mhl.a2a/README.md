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
    timeout: 60s          # default: the deadline of each HTTP request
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
| `timeout` | duration | The deadline of each HTTP request: the Agent Card, `message/send`, every `tasks/get` of a waiting `send`, `tasks/cancel`. Default `60s`. It bounds one request, not a waiting `send`: `poll_timeout` bounds that. See [Deadlines](#deadlines). |
| `poll_interval` | duration | Delay between `tasks/get` polls while a sent task is still working. Default `1s`. |
| `poll_timeout` | duration | Give up polling a sent task after this. Default `120s`. |

A duration literal (`5ms`, `2s`) is evaluated by the runtime. A string such as `"2s"` (for
example from `env(...)`) is accepted too. `0s`, `null` and a blank string keep the default,
so `env("A2A_TIMEOUT", default: "")` is optional. A negative duration, or a string that is not
one, is an error; before 1.2.0 it silently fell back to the default.

An `env(...)` without a default in a property is masked in all output, whatever the property.
A url or a timeout is not a secret: on a runtime that supports it (v3.3.0 and later), write
`env("A2A_URL", sensitive: false)` to keep it readable. It still fails when unset. The
credential headers stay masked either way.

```mhl
extension a2a Raven {
    url: env("RAVEN_URL", sensitive: false)
    headers: { "Authorization": "Bearer " + env("RAVEN_TOKEN") }
    timeout: env("RAVEN_TIMEOUT", sensitive: false)
}
```

## Methods

| method | |
|---|---|
| `send(message, context?, skill:, input:, metadata:, wait:, timeout:, on_error:)` | `message/send` (blocking), then `tasks/get` until the task is `completed`, `canceled`, `failed` or `rejected`. Pass `context` (a context id) to continue a prior conversation. The options are by name; see below. |
| `agent_card(timeout:, on_error:)` | `GET /.well-known/agent-card.json`: the agent's advertised capabilities, as an object. |
| `get_task(id, history_length?, timeout:, on_error:)` | `tasks/get` for one task id. `history_length` caps the messages in its history. |
| `cancel(id, timeout:, on_error:)` | `tasks/cancel` for one task id. |

`send`, `get_task` and `cancel` return one of two shapes:

```text
{kind: "message", text, data, parts, message_id, context_id}
{kind: "task", task_id, context_id, state, text, data, artifacts, history, status}
```

A task's `text` is the text parts of its artifacts, then of its status message, one per line.
`data` is the object of the first data part, in the same order, or `null`: the typed result of
a skill served by `mhl serve a2a`, for example. A task that stops in `input-required` or
`auth-required` is an error: the client cannot supply that input.

An unknown named argument, or more positional arguments than the method takes, is an error.

### Deadlines

Every method takes `timeout:` by name: this call's deadline for each of its HTTP requests,
instead of the declaration's `timeout`. `0s` keeps the declaration's.

```mhl
var t = Raven.send(skill: "Register", input: {issue_number: 42}, wait: false, timeout: 5s)
```

Without a `timeout`, a waiting `send` asks the agent to hold `message/send` until the task
ends (`configuration.blocking: true`), then polls `tasks/get` if it is still running.
`mhl serve a2a` holds such a request for up to 30 s. A held request lasts as long as the task,
so it cannot keep within a deadline. With a `timeout` (on the declaration or the call), a
waiting `send` asks `blocking: false` instead: the agent answers at once, and the client
polls `tasks/get` every `poll_interval` until the task ends or `poll_timeout` passes. Each
request then keeps within the deadline, however long the task runs.

### Typed skills: `skill:`, `input:`, `metadata:`

`mhl serve a2a` picks the skill to run from `message.metadata.skill` and reads its inputs from
`message.metadata.input`. `skill:` and `input:` send them; the message text is then optional
and defaults to the skill's name. `metadata:` adds any other keys, for other A2A agents; a key
given both ways is an error.

```mhl
var r = Raven.send(skill: "RegisterIssue", input: {notification_id: "n-1", issue_number: 42})
log(r.data.status)    # the workflow's output, as an object
```

### Without waiting: `wait: false`

`send(..., wait: false)` sends `configuration.blocking: false` and returns the task as
`message/send` left it, usually `submitted` or `working`, without polling. Keep its `task_id`
and follow it later with `get_task`. The server keeps the task; `mhl serve a2a` keeps it for an
hour, in memory, so a restart of the server loses it (`get_task` then fails with -32001).

### Errors as values: `on_error: "result"`

Every method takes `on_error:`. The default, `"error"`, raises a failure, and `catch (e)` binds
its text. `"result"` returns a failure the agent or the network caused as a value instead, so the
program can read its code:

```text
{kind: "error", method, reason, code, http_status, message, task_id, state}
```

| `reason` | `code` | |
|---|---|---|
| `"rpc"` | the JSON-RPC error code | The agent answered with an error, e.g. -32001 for an unknown task, -32602 for invalid params. `http_status` is the response's, usually 200. |
| `"http"` | the HTTP status | A non-2xx response, e.g. 401 for a wrong token. |
| `"transport"` | 0 | No usable response: refused connection, DNS, TLS, a request past its `timeout` (60 s by default). `http_status` is 0. |
| `"invalid_response"` | 0 | The response is not JSON-RPC (or the card is not JSON). |
| `"poll_timeout"` | 0 | A waiting `send` gave up after `poll_timeout`. The task is still running remotely: `task_id` and `state` say which and where. Follow it with `get_task` rather than sending again. |
| `"interrupted"` | 0 | The task stopped in `input-required` or `auth-required`; `task_id` and `state` say which. |

`message` is the text the raised error would carry. `task_id` and `state` are `null` unless the
reason names a task. An argument or declaration mistake (no `url`, a missing task id) and a
call the run cancelled still raise, and so does a `timeout:` that is not a duration.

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
| `src/ops.go` | the four operations and their arguments, declaration → config, result normalization, errors as values |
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

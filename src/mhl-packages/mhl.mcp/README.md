# mhl-mcp

The **official** `mcp`-kind [mhl extension](https://github.com/mh-language/mhl-core-runtime/blob/main/docs/site/Docs-Extensions.dc.html):
a client for [Model Context Protocol](https://modelcontextprotocol.io) servers, over stdio (one
server process per call) or Streamable HTTP. It speaks the stateless revision **2026-07-28**
and the `initialize` handshake of **2025-11-25** and **2025-06-18**. With `protocol: "auto"`
(the default) it finds out which of the two the server speaks before it sends the call.

It replaces the MCP client built into the mhl runtime. It has the same id (`mhl.mcp`), the same
declaration, the same protocol revisions and the same results. The runtime ranks providers by
origin: a package a project locks, then one bundled with the runtime, then the built-in. So once
this package is installed or bundled, it serves every `extension mcp` declaration, and the
built-in stays only as a fallback.

> **Runtime.** Needs an mhl runtime newer than v2.3.0: one that lets a package replace a
> built-in, and that reads `sensitive [...]` and `permissions.environment` in a manifest.
> v2.3.0 and older cannot load this package; they use their built-in client.

```mhl
extension mcp Files {
    transport: "stdio"
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "."]
}

extension mcp GitHub {
    transport: "http"
    url: "https://api.githubcopilot.com/mcp/"
    headers: {
        "Authorization": "Bearer " + env("GITHUB_TOKEN")
    }
}

pipeline Explore {
    step list {
        var r = Files.call("list_directory", { path: "." })
        log(json.stringify(r))
    }
}
```

## Properties

| property | type | |
|---|---|---|
| `transport` | string | `"stdio"` or `"http"`. |
| `command` | string | stdio: the server executable, found on `PATH` like any command (`npx`, `uvx`, a script). |
| `args` | string[] | stdio: arguments for `command`. |
| `env` | object | stdio: variables added to the environment the server inherits, for this server only. One of the same name replaces the inherited one. Values must be strings, and are **sensitive** (see below). |
| `url` | string | http: the server endpoint. |
| `headers` | object | http: sent with every request. `Authorization`, `Proxy-Authorization` and `Cookie` are **sensitive**: the runtime redacts their values from all output, even when written as literals. |
| `protocol` | string | `"auto"` (default), `"2026-07-28"`, `"2025-11-25"` or `"2025-06-18"`. A revision pins it, with no fallback. |
| `timeout` | duration | The limit of one operation as a whole: starting a stdio server, finding its revision, the handshake and the answer. A literal (`2m`) or a string (`"2m"`). Default 60s. |

A stdio server inherits mhl's whole environment and working directory, so `command: "npx"` or
`"uvx"` works with no other configuration: the tool finds its cache, its registry settings and
any token the server reads from the environment. `env` gives one server a variable the others do
not see, or a value of its own:

```mhl
extension mcp Issues {
    transport: "stdio"
    command: "npx"
    args: ["-y", "@example/issues-server"]
    env: { "ISSUES_TOKEN": env("WORK_ISSUES_TOKEN") }
    timeout: 2m
}
```

The runtime redacts every `env` value from output and checkpoints, literals included, except
values under 6 characters, numbers and booleans. An ordinary word given there
(`"production"`) is redacted too, wherever it occurs. `command` itself is found on mhl's own
`PATH`, not on one set in `env`.

## Methods

| method | |
|---|---|
| `call(tool, arguments?)` | `tools/call`; returns the decoded result. `arguments` is the tool's own input, shaped by its `inputSchema`. Over http, arguments the schema annotates with `x-mcp-header` are also sent as `Mcp-Param-*` headers. |
| `list_tools()` | `tools/list`: the server's whole tool catalogue, live. When the server splits it into pages (`nextCursor`), the client reads them all and returns one list, without `nextCursor`. More than 100 pages, a repeated cursor or a failed page is an error, never a shorter list. |
| `discover()` | `server/discover`: the server's advertised versions, capabilities and identity. Under a handshake revision, the `initialize` result instead. |

A result that asks for more input (`resultType: "input_required"`: elicitation, sampling) is an
error. The client does not support Multi Round-Trip Requests.

A server may send notifications (logging, progress) before its response: they are skipped, and
the response is the message that carries the request's id.

## How `"auto"` finds the revision

Before the first call to a server, the client sends a request that changes nothing, in the
stateless form: `server/discover` over stdio, `tools/list` over HTTP (which a `call` needs anyway
for `x-mcp-header`). An answer means the server is stateless. A rejection, or no answer within
5s, leads to the `initialize` handshake. A stateless server that is slow to start refuses
`initialize`, and gets the call in the stateless form after all. The package remembers the
revision for as long as it runs, so later calls skip the probe.

`tools/call` is never the probe. Only `timeout` limits it, and it is not sent again after a
timeout, since the server may have run the tool. It is sent a second time, over the handshake,
only when the server rejects the stateless form (`-32602`, `-32600`, HTTP 400).

## Differences from the built-in client

Results, and errors that carry the server's own message, read the same
(`GitHub.call: mcp: http transport call to "GitHub" failed: …`). These are the differences:

- **Cancellation.** The handshake advertises the `cancel` capability. When a run is cancelled
  or a step times out, the runtime's `$/cancel` reaches the call in flight. A stdio server
  process is killed at once. An HTTP request is aborted, and the server is sent a best-effort
  `notifications/cancelled` naming that request (reason `"cancelled by the caller"` or
  `"timed out"`), because on Streamable HTTP a dropped connection is not a cancellation. It
  goes out within 2s, and never for `initialize`. The built-in ran each call to its 30s
  timeout.
- **Revision.** The built-in used the call itself to find out the revision, and gave it 5s.
- **User-Agent.** HTTP requests carry `User-Agent: mhl-mcp/<version>` instead of Go's default.
  A `User-Agent` entry in `headers:` overrides it.
- **Reply size.** The extension protocol carries at most 8 MiB per message. A larger result
  is an error for that call, not a broken connection.
- **Argument errors** read `Server.call: requires a string tool name as its first argument`
  and `Server.list_tools: takes no arguments`. The built-in had no colon after the method
  name.

`clientInfo` in `initialize` names the runtime's version, as the built-in did.

## Permissions

`network: ["*"]` (any server URL), `secrets: []` (credentials come in resolved through
`env(...)` in `headers:`), `subprocess: true` (stdio servers) and `environment: ["*"]`. The
whole environment is deliberate: a stdio server is an arbitrary program, and `npx`, `uvx` or a
server reading its own token need variables no fixed list can name. The runtime enforces
`secrets` and `environment`. `network` and `subprocess` are advisory: the runtime warns once
per run for an extension a project installs, and not for one bundled with the runtime.

## Layout

| File | |
|---|---|
| `src/main.go` | JSON-RPC loop: concurrent calls, `$/cancel`, shutdown, the 8 MiB reply cap |
| `src/ops.go` | the three operations, declaration → config, `x-mcp-header` |
| `src/negotiate.go` | the `"auto"` probe, the call's time limit, a stdio server's environment |
| `src/messages.go` | picking the response out of a stdio or SSE stream |
| `src/client.go` | the stateless 2026-07-28 client (stdio and HTTP), `notifications/cancelled` |
| `src/handshake.go` | the `initialize` handshake (2025-11-25, 2025-06-18) |
| `src/protocol.go` | wire types and revisions |
| `src/*_test.go` | unit tests against `httptest` and re-executed stdio servers, and the wire protocol through pipes |
| `extension.mh` | manifest and declaration, in a single file |
| `smoke.sh` | end-to-end run through the mhl runtime against fake servers (sh, python3, 127.0.0.1) |

Standard library only, so there is nothing to vendor and nothing in the runtime's `go.mod`.

## Build & test

```sh
cd mhl.mcp
make build      # -> bin/mhl-mcp  (host arch; ad-hoc codesigned on macOS)
make test       # unit + wire-protocol tests (no network beyond 127.0.0.1)
make vet
make smoke      # build + install into a scratch project + run against fake MCP servers
make dist       # dist/mhl-mcp/: metadata only (extension.mh, README.md)
make release    # dist/mhl-mcp/ + bin/mhl-mcp-<goos>-<goarch> x6, then dist/release/mhl-mcp.tar.gz
```

`smoke.sh` runs the repo's `sample/features/mcp/stdio_mock_server_*.mh` (or `MCP_SAMPLES`),
and exits 77 (skipped) on a runtime that cannot load the package.
`package_release.py smoke` accepts that for a snapshot build and fails a `packages-v*`
release on it.

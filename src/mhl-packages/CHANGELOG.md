# Changelog

Changes to the **official mhl extension packages** bundle (`src/mhl-packages`). The format
follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). A bundle is tagged
`packages-vX.Y.Z`; each package also keeps its own version in its `extension.mh`, recorded per
release in `release.json`. A version's section here becomes its GitHub Release notes.

## Unreleased

## 1.8.0 — 2026-12-31

### Added

- **`mhl.browser.playwright` 0.2.0: drive a browser from a workflow.** A new package of the new
  `browser` kind (`extension browser Chrome from "mhl.browser.playwright" { allowed_hosts:
  ["example.com"] }`). `open`, `snapshot`, `click`, `type`, `screenshot` and `close` act on a
  Chrome or Edge that stays open between steps, through the Playwright MCP server. The browser
  reaches only the hosts in the required `allowed_hosts`, redirects and page resources
  included. `login()` opens a window for a person to sign in, SSO included, and saves the login
  to `storage_state` for later runs. It goes through the network's proxy (`HTTPS_PROXY` or
  `proxy:`), with a Basic login or none. It needs Node 20 or newer and the browser installed;
  `npx` downloads the server on the first run, unless `server:` names an installed one.

## 1.7.1 — 2026-12-30

### Fixed

- **Every package carries its licenses.** Each archive now holds `LICENSE.md`, the package's
  own, and `THIRD_PARTY_NOTICES.md`, the license of every dependency its binaries link. The
  runtimes up to v3.17.0 leave both files out when they install a package; read them in the
  archive. Every package has a new version: `mhl.a2a` 1.2.1, `mhl.data.postgres` 1.0.3, `mhl.data.redis` 1.0.2, `mhl.data.sqlite` 1.0.2, `mhl.mail.smtp` 0.1.1, `mhl.mcp` 1.1.2, `mhl.model.anthropic` 0.1.1, `mhl.model.google` 0.2.1, `mhl.model.openai` 0.2.1, `mhl.otel` 0.1.2, `mhl.rag.sqlite-vec` 0.1.1, `mhl.state.postgres` 1.0.3, `mhl.state.redis` 1.0.2, `mhl.state.sqlite` 1.0.2.

### Security

- `mhl.otel` and `mhl.model.google` use OpenTelemetry for Go 1.48.0, which fixes the
  medium-severity vulnerabilities a scan reports for 1.47.0. `mhl.otel` also moves to
  gRPC 1.85.0.

## 1.7.0 — 2026-12-28

### Added

- **`mhl.mail.smtp` 0.1.0: send e-mail through an SMTP server.** A new package of the new
  `mail` kind (`extension mail Notify from "mhl.mail.smtp" { host: "smtp.example.com" ... }`).
  `send(to, subject, text, html:, cc:, bcc:, reply_to:, from:, attachments:, message_id:)`
  sends one message and returns its `Message-ID`, the recipients and the server's reply.
  `verify()` connects and logs in without sending. Every recipient must match the
  declaration's required `allowed_recipients` (`"ana@example.com"`, `"*@example.com"`,
  `"*@*.example.com"` or `"*"`), checked before the package connects. The connection uses
  STARTTLS by default and fails when the server does not offer it; `tls: "implicit"` is TLS
  from the first byte and `tls: "none"` no encryption, which a declaration with a password
  may only use with a server on the same machine. It logs in with `AUTH PLAIN`, else
  `LOGIN`; OAuth 2 is not supported. A line break in a subject or an address is an error.
  `send` is not idempotent: pass a stable `message_id` when a step may run twice.

## 1.6.1 — 2026-12-24

### Fixed

- **`mhl.mcp` 1.1.1: `list_tools()` returns every page of the catalogue.** With a server that
  splits `tools/list` into pages, it returned the first page and a `nextCursor` that nothing
  could use. It now reads all the pages, on the same stdio process or handshake session, and
  returns one list. `timeout` limits the whole operation. More than 100 pages, a repeated
  cursor or a failed page is an error, never a shorter list.
- **`mhl.mcp` 1.1.1: over HTTP, `call` finds a tool that is not on the first page.** Its
  `x-mcp-header` arguments were not sent as headers, so the server could refuse the call.

## 1.6.0 — 2026-12-24

### Added

- **`mhl.mcp` 1.1.0: `timeout` and `env`.** `timeout: 2m` limits one operation as a whole:
  starting a stdio server, finding its revision, the handshake and the answer. The default is
  60 s; it was a fixed 30 s before. The error of a call that reaches it names the
  limit. `env: { "TOKEN": "..." }` adds variables to the environment a stdio server inherits,
  for that server only. The runtime redacts the values, literals included.

### Fixed

- **`mhl.mcp` 1.1.0: a notification before the response no longer breaks a call.** Over stdio
  the call returned `null` with no error, and over HTTP it failed with `malformed JSON-RPC
  response`. Messages that are not the response to the request (by its id) are now skipped, and
  a response with neither a `result` nor an `error` is an error. An SSE stream that the server
  keeps open after the response no longer holds the call.
- **`mhl.mcp` 1.1.0: with `protocol: "auto"`, a tool may take longer than 5 s.** The first
  attempt was the call itself, cut at 5 s. The client now finds the revision with a harmless
  request (`server/discover` over stdio, `tools/list` over HTTP), remembers it per server, and
  never repeats a `tools/call` that timed out. A handshake-only server that ignores the
  stateless form, or exits on it, now gets the handshake, as the README said it did.

### Changed

- **`mhl.mcp` 1.1.0:** the default limit is 60 s instead of 30 s, and covers an operation
  as a whole, where the `tools/list` before an HTTP call and the fallback each had a limit of
  their own. A server that hangs is therefore reported later than before; `timeout` shortens
  it. The first
  `auto` call to a stateless stdio server starts one more process, for the probe. A pinned
  handshake revision over HTTP no longer sends that `tools/list`, whose result it did not use.

## 1.5.0 — 2026-12-12

### Added

- **`mhl.rag.sqlite-vec` 0.1.0: a vector store for retrieval-augmented generation.** A new
  package of the new `rag` kind, in Rust, with SQLite and
  [sqlite-vec](https://github.com/asg017/sqlite-vec) 0.1.9 linked statically: no server, no
  system library, no network. A declaration names a SQLite file and a collection (a `vec0`
  table: `extension rag Docs { path: "data/docs.db", dimensions: 768, filterable: { source:
  "text" } }`). `upsert`/`upsertMany` keep chunks (an id, an embedding, its text, a metadata
  object; a batch in one transaction), `search(embedding, k?, filter?, max_distance?)` returns
  the k nearest, nearest first, as `{id, distance, text, metadata}`, and `get`, `delete`,
  `deleteWhere`, `count` and `info` complete it. A filter (`eq`, `ne`, `gt`, `gte`, `lt`,
  `lte`, `in`) applies to the `filterable` metadata keys before the k nearest are picked.
  Metrics: `cosine` (default), `l2`, `l1`. A collection's shape is recorded in the file, so a
  query-side declaration needs only its `path`, and one that contradicts it fails. The package
  does not compute embeddings: the workflow does, with any model. The musl builds pass
  `-D_GNU_SOURCE -include sys/types.h` to the C compiler (`.cargo/config.toml`), which
  sqlite-vec 0.1.9's source needs there.
- **`mhl.model.openai` 0.2.0 and `mhl.model.google` 0.2.0: `embed`.** A workflow calls
  `Name.embed(input, task?)` on a declaration that names the new `embedding_model` property
  (no default) and gets the embedding of each text: one vector (`number[]`) for a string, one
  per text in input's order for an array of strings. An empty array makes no request. OpenAI
  uses `POST /embeddings` (requests of at most 2048 texts and 300,000 bytes), Gemini
  `batchEmbedContents` (100 texts a request); the requests are made one after the other.
  `embedding_dimensions` shortens the vectors (`dimensions` / `outputDimensionality`). `task`
  is `"document"` or `"query"`: Gemini sends it as taskType `RETRIEVAL_DOCUMENT` /
  `RETRIEVAL_QUERY`, OpenAI accepts it and changes nothing. The numbers are float32s, written
  in their shortest form. A call whose vectors would pass the 8 MiB reply limit fails with no
  request after the one that shows it, and says how many texts fit. `mhl.model.openai` also
  reads an embedding that an OpenAI-compatible server sends as base64 float32s.

### Changed

- **`mhl.model.openai` and `mhl.model.google`: `model` is required only to generate.** A
  declaration that only embeds names an `embedding_model` and no `model`; an agent whose
  engine is such a declaration fails as before, with `model is required`.
- **`mhl.model.anthropic` README: why there is no `embed`.** The Claude API has no embeddings
  endpoint; its README points to `mhl.model.openai`/`mhl.model.google`'s `embed`, Ollama and
  a `tool`.

### Security

- **Every Go package is built with Go 1.26.12** (the `go` line of `mhl.model.openai`, which
  `packages.yml` builds them all with), which fixes GO-2026-7049, GO-2026-7051 and
  GO-2026-7052 in `net/http`.
- **Dependencies with known vulnerabilities, upgraded.** `govulncheck` now reports none,
  reachable or not, in these packages:
  - `mhl.model.google` 0.2.0: `golang.org/x/net` v0.64.0, `google.golang.org/grpc` v1.83.2,
    `golang.org/x/text` v0.44.0 and OpenTelemetry v1.47.0 (through the Google auth libraries).
  - `mhl.otel` 0.1.1: `golang.org/x/net` v0.64.0, OpenTelemetry v1.47.0 and
    `google.golang.org/grpc` v1.83.2.
  - `mhl.data.postgres` 1.0.2 and `mhl.state.postgres` 1.0.2: `golang.org/x/text` v0.41.0.

  `mhl.model.google` and `mhl.otel` now need Go 1.26 to build from source (the new
  `golang.org/x/net` requires it).

## 1.4.0 — 2026-12-08

### Added

- **`mhl.model.anthropic` 0.1.0: Claude as an agent's engine.** A new package of the new
  `model` kind. An agent whose `engine:` names a declaration of it
  (`extension model Claude from "mhl.model.anthropic" { api_key: env("ANTHROPIC_API_KEY") }`,
  then `engine: Claude`) is answered by the Claude API, through the official Go SDK. The
  package runs the tool-use loop over the agent's `tools:`: each tool the model asks for is run
  by the runtime, through the extension → host request `tool.call`, and its result or error
  goes back to the model. Properties: `api_key` (required, sensitive), `model` (default
  `claude-opus-5-5`), `system`, `max_tokens`, `max_turns`, `effort`, `fallbacks` (server-side
  refusal fallbacks, on by default for the models that take them) and `base_url`. It returns
  the token usage of the call, which the runtime records on the agent's span. It needs a
  runtime with model engines; on an older one its smoke is skipped.
- **`mhl.model.openai` 0.1.0 and `mhl.model.google` 0.1.0: OpenAI and Gemini models as an
  agent's engine.** The same `model` engine as `mhl.model.anthropic`, on the official Go SDK
  of each provider: `mhl.model.openai` answers through the OpenAI Responses API (turns
  chained with `previous_response_id`, so the API stores the responses of a call),
  `mhl.model.google` through the Gemini API (`generateContent`, API key only: not Vertex AI).
  Each runs the function-calling loop over the agent's `tools:`, each tool run by the runtime
  through `tool.call`. Properties, the same names in all three packages: `api_key` (required,
  sensitive), `model` (required), `system`, `max_tokens`, `max_turns`, `effort`
  (`reasoning.effort` / `thinkingConfig.thinkingLevel`) and `base_url` (for
  `mhl.model.openai`, `http://` only for a loopback host). A refusal, a blocked prompt or a
  reply cut off at `max_tokens` fails the call. `mhl.model.openai` needs Go 1.26 to build, and
  the packages CI now sets up the Go of its `go.mod`.
- **`mhl.otel` 0.1.0: OpenTelemetry tracing for mhl runs.** A new package of the new
  `telemetry` kind. With `MHL_TELEMETRY=mhl.otel`, the runtime hands it the spans of each run
  (run, step, agent call and attempt, `cmd`/`git`/`http` operation, extension call), and it
  sends them over OTLP with the OpenTelemetry Go exporters' clients, `http/protobuf` or
  `grpc`. The standard `OTEL_*` variables configure it: endpoint, headers, timeout,
  compression, TLS, service name and resource attributes. It needs a runtime with
  `MHL_TELEMETRY`; on an older one its smoke is skipped.

## 1.3.0 — 2026-12-07

### Added

- **`mhl.a2a` 1.2.0: a deadline for each request.**
  - `timeout:` on the declaration sets the deadline of each HTTP request the package makes:
    the Agent Card, `message/send`, every `tasks/get` of a waiting `send`, and `tasks/cancel`.
    It takes a literal (`timeout: 10s`) or a string, for example from `env(...)`. Without it
    the deadline stays 60 s. It bounds one request, not a waiting `send`: `poll_timeout`
    still bounds that.
  - Every method also takes `timeout:` by name, which replaces the declaration's for that call.
  - With a timeout, a waiting `send` sends `configuration.blocking: false` and polls
    `tasks/get`, so no request outlasts the deadline: an agent that holds a blocking
    `message/send` until the task ends (`mhl serve a2a` holds it up to 30 s) would otherwise
    exceed it. Without a timeout a waiting `send` still asks to block.
  - A request past its deadline fails with reason `transport`, code 0, as before.

### Changed

- **`mhl.a2a` 1.2.0: a duration that is not one is an error.** A `timeout`, `poll_interval` or
  `poll_timeout` that is negative, or a string that does not parse (`"soon"`), used to fall
  back to its default without a word. It now fails the call. `0s`, `null` and a blank string
  still mean the default.

## 1.2.0 — 2026-12-07

### Added

- **`mhl.a2a` 1.1.0: typed skills, sending without waiting, and errors as values.**
  - `send(skill: "Register", input: {...})` sends `message.metadata.skill` and
    `message.metadata.input`, which `mhl serve a2a` reads to pick the skill and its inputs.
    The message text is then optional. `metadata: {...}` adds other keys for other agents.
  - `send(..., wait: false)` returns the task right after `message/send`, usually `submitted`
    or `working`, without polling. Follow it with `get_task(task_id)`.
  - `on_error: "result"` on every method returns a failure the agent or the network caused as
    `{kind: "error", method, reason, code, http_status, message, task_id, state}` instead of
    raising. `reason` is `rpc`, `http`, `transport`, `invalid_response`, `poll_timeout` or
    `interrupted`, so a poll timeout (the task is still running) is no longer mistaken for a
    transport failure. `code` is the JSON-RPC code, the HTTP status, or 0. Argument mistakes
    and a cancelled call still raise.
  - Results have a `data` field: the object of the first data part, or `null`. It carries the
    typed output `mhl serve a2a` now adds to a completed task.
  - An unknown named argument, or too many positional ones, is now an error instead of being
    ignored, so a typo such as `wiat: false` cannot make a call wait.
  - A plain `send("text")` is unchanged.

### Fixed

- **`mhl.state.postgres`, `mhl.state.redis` and `mhl.state.sqlite` 1.0.1: each declaration
  uses its own store.** Like the `data` packages fixed in 1.1.1, each sidecar configured
  itself from its first call and served every `extension state` declaration of the process
  with that store. `mhl serve` accepts only one, but a program calling two declarations
  (`A.put(...)`, `B.get(...)`) read and wrote the first one's file, database, table or key
  prefix.
  - A store now belongs to the declaration's resolved properties: postgres `dsn` (or
    host/port/dbname/user/password/sslmode), `table`, `prefix`, `max_conns`,
    `statement_timeout`, `auto_migrate`; redis `url` (or addr/username/password/db/tls),
    `tls_skip_verify`, `pool_size`, timeouts, `key_prefix`; sqlite `path`, `table`,
    `prefix`, `busy_timeout_ms`, `journal_mode`, `auto_migrate`. Declarations that resolve
    to the same configuration share one.
  - At most 16 postgres pools, 16 redis clients or 32 sqlite handles stay open; the least
    recently used idle one closes to make room.
  - A store that fails to open is retried on the next call instead of failing every later
    call. `mhl.state.postgres` no longer exits on it: the exit took down the other
    declarations' pools, and after the host's 3 restarts the store stayed down for good.

## 1.1.1 — 2026-12-06

### Fixed

- **`mhl.data.sqlite` 1.0.1: each declaration uses its own connection.** The sidecar opened
  one connection, with the `path` and `read_only` of the first call, and used it for every
  declaration of the process. Two `extension data` declarations with different paths wrote
  to the same file, and `mhl test <dir>` shared one database across files.
  - A connection now belongs to the declaration's resolved `path`, `read_only`, `max_rows`,
    `busy_timeout_ms` and `statement_timeout_ms`. A read-only declaration of a file another
    one writes still refuses writes.
  - A `path` computed by an expression opens the new file on the call that computes it,
    never writing to the previous one.
  - At most 32 connections stay open; the least recently used one closes to make room.
  - A failed open is retried on the next call instead of failing every later call.
- **`mhl.data.postgres` 1.0.1: each declaration uses its own pool.** The sidecar opened one
  pool, with the configuration of the first call, and used it for every declaration of the
  process. Two `extension data` declarations with different `dsn`s ran against the first
  database, and a `read_only: true` declaration could write through a read-write one's pool.
  - A pool now belongs to the declaration's resolved connection (`dsn` or host/port/dbname/
    user/password/sslmode), `read_only`, `max_rows`, `max_conns` and `statement_timeout`.
    Declarations that resolve to the same configuration share one pool.
  - At most 16 pools stay open; the least recently used idle one closes to make room.
  - A failed connect is retried on the next call instead of failing every later call.
- **`mhl.data.redis` 1.0.1: each declaration uses its own client.** The sidecar connected
  once, with the configuration of the first call, and used that client for every declaration
  of the process. Two `extension data` declarations with a different `db`, server or
  `key_prefix` read and wrote the first one's keys, with its default `ttl`.
  - A client now belongs to the declaration's resolved server (`url` or addr/username/
    password/db/tls), `tls_skip_verify`, `pool_size`, timeouts, `key_prefix` and `ttl`.
    Declarations that resolve to the same configuration share one client.
  - At most 16 clients stay open; the least recently used idle one closes to make room.
  - A failed connect is retried on the next call instead of failing every later call.

## 1.1.0 — 2026-12-05

### Changed

- Every package is now **1.0.0**, out of beta. The code is unchanged:
  - `mhl.a2a` and `mhl.mcp` were 1.0.0-beta.1;
  - `mhl.data.postgres`, `mhl.data.redis`, `mhl.data.sqlite`, `mhl.state.postgres`,
    `mhl.state.redis` and `mhl.state.sqlite` were 1.0.0-beta.3.

  A project whose lock pins a `packages-v1.0.0` archive keeps working, since that release
  stays published. Installing from this release updates the lock to 1.0.0.

## 1.0.0 — 2026-12-05

### Added

- **`mhl.a2a` 1.0.0-beta.1** (`mhl-a2a`): the Agent2Agent (A2A) 0.2.x client, moved out of
  the runtime. It has the built-in's id, declaration, results and error text, so a project that
  locks it, or a runtime that bundles it, uses it instead of the built-in. The differences:
  - a cancelled run or a timed-out step stops its request or polling at once (`$/cancel`);
  - requests carry `User-Agent: mhl-a2a/<version>`;
  - the process inherits only the proxy and CA variables;
  - a result over 8 MiB fails its call.

  It needs a runtime newer than v2.3.0, which cannot load it. Its smoke runs against a fake
  agent on 127.0.0.1, so CI covers it.
- **`mhl.mcp` 1.0.0-beta.1** (`mhl-mcp`): the Model Context Protocol client, moved out of the
  runtime. It speaks the same revisions (stateless 2026-07-28, the 2025-11-25 and 2025-06-18
  handshakes, `"auto"`) over stdio and HTTP. It has the built-in's id, declaration and results,
  so a project that locks it, or a runtime that bundles it, uses it instead of the built-in.
  A stdio server still inherits mhl's whole environment and working directory, so
  `command: "npx"` needs no configuration. The differences:
  - a cancelled run or a timed-out step kills its stdio server at once, or aborts its HTTP
    request and sends the server `notifications/cancelled`;
  - HTTP requests carry `User-Agent: mhl-mcp/<version>`;
  - a result over 8 MiB fails its call.

  It needs a runtime newer than v2.3.0, which cannot load it. Its smoke runs the repo's
  `stdio_mock_server_*.mh` samples and fake servers on 127.0.0.1, so CI covers it.
- A package's `smoke.sh` can exit 77 when the runtime cannot load the package. CI treats that
  as a skip. A `packages-v*` release fails on it instead, because its `release.json` records a
  runtime that would not run every package.

### Changed

- The packages moved back into the mhl monorepo
  ([`mh-language/mhl-core-runtime`](https://github.com/mh-language/mhl-core-runtime)), under
  `src/mhl-packages`. Bundles are now released there on `packages-vX.Y.Z` tags (cut with
  `release.sh`), instead of `vX.Y.Z` tags in `mh-language/mhl-packages`. That repository is
  gone, and with it the `v1.0.0-beta.1` to `v1.0.0-beta.3` bundles: a project whose lock file
  pins one of their URLs must reinstall the package from a `packages-v*` release, which also
  changes its pinned hash.
- CI no longer runs Docker: the live-database tests and the smoke of the packages that need a
  service run locally with `make integration`. CI still runs the unit tests, vet/clippy, the
  six-platform archives and the smoke of the packages that need no service (the SQLite ones).
- CI tests against the newest `v*` runtime release of the monorepo, stable before beta, now
  that its releases also carry `studio-v*` and `packages-v*` tags.

### Removed

- **`mhl.blob.s3`** (`mhl-blob-s3`, the S3-compatible `blob` extension) is no longer part of
  the bundle: bundles from this one on have no `mhl-blob-s3.tar.gz`. Object storage is being
  reworked as a different proposal. The runtime is unchanged: extension kinds are generic, so a
  project can still install its own `blob`-kind extension.

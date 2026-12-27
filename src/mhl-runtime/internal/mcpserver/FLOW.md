# `mcpserver` — end-to-end request flow

Three ways to invoke the same workflows. All converge on `execsvc.Run`; what
differs is the transport and **who waits for the run to finish**.

| Flow | Transport | Blocks the client? | Per-step progress? |
|---|---|---|---|
| 1. stdio | one JSON-RPC line on stdin/stdout | yes (one message at a time) | yes, when the call sends `_meta.progressToken`: a `notifications/progress` per step start/end (`progress.go`) |
| 2. HTTP synchronous (`tools/call`) | `POST /mcp` | yes, for the whole run | no (one JSON body: nowhere to write a notification) |
| 3. HTTP asynchronous (`run/*`) | `POST /mcp` | no — returns a `runId` | yes, via `run/status` |
| 3b. HTTP async via control tools (`mhl_run_*`) | `POST /mcp` → `tools/call` | no — returns a `runId` | yes, via `mhl_run_status` |

HTTP server config: default bind `127.0.0.1:8711`; `--token` /
`MHL_SERVE_TOKEN` turns on `Authorization: Bearer`; `--principal-header` /
`MHL_SERVE_PRINCIPAL_HEADER` (requires `--token`) keys run ownership on a
verified principal from that header; `Origin`, when sent, must be loopback.
`--state-dir` / `MHL_SERVE_STATE_DIR` persists async run state across a restart. `--drain-timeout` / `MHL_SERVE_DRAIN_TIMEOUT` (default 0 =
cancel at once) gives in-flight async runs that long to finish on SIGTERM.
`--max-concurrent-runs` / `MHL_SERVE_MAX_CONCURRENT_RUNS` (default 0 =
unlimited) bounds executing runs; extras are `queued`.

Per-method paths: `POST /mcp/<method>` (`/mcp/run/resume`, `/mcp/tools/call`, …)
run the identical dispatch as `POST /mcp`, but let an Istio `AuthorizationPolicy`
/ API Gateway route / WAF rule match one method without parsing the JSON-RPC
body. The body's `method` stays authoritative; a mismatch is `-32600` (400).
POST-only (no DELETE); `GET` → 405.

Operational endpoints, unauthenticated: `GET /healthz` (liveness, always 200
while up), `GET /readyz` (200, or 503 once draining), `GET /metrics`
(Prometheus text — run counters, duration sum/count, tool-call counters,
`intake_claims_total` / `intake_reconciled_total` counters, and live
`runs_active` / `runs_queued` / `runs_pending` (fleet-wide durable-intake depth —
a `count_pending` index query on a `scan`-capable store, else a status scan per
scrape) / `sessions_active` gauges; 404 if a non-Prometheus
`MetricsSink` is configured). Lifecycle events also go to
stderr as JSON (`log/slog`), keyed by `runId` and `owner`.

---

## Shared core — `execsvc.Run`

Every `tools/call` / `run/start` ends up here. `Request` carries `Context`
(cancels the run at the next step boundary), `BaseDir` (the run's own
`.mhl/` state tree), `Out` (diagnostics), and — in flow 3 — `OnStep`.

```mermaid
sequenceDiagram
    autonumber
    participant Adap as adapter (callTool / execRun)
    participant X as execsvc.Run
    participant RT as runtime.Runner
    participant IT as interpreter.RunStep

    Adap->>X: Request{Context, Program, Workflow, Inputs, BaseDir, Out, OnStep?}
    X->>X: FindPipeline · ResolveSession · coerce inputs against declared types
    X->>RT: Runner(BaseDir).Session(id).Run(ctx, pipeline, exec, resume)
    loop each step, while ctx not cancelled
        RT->>RT: ctx.Err()? aborts before the step (in-flight step still finishes)
        RT->>X: exec(ctx, step)
        X->>X: writes "step: name" line to Out · OnStep(step, i, total) if set
        X->>IT: RunStep(ctx, prog, step, ...)
        IT-->>X: err | *BreakSignal | *GotoSignal
    end
    RT-->>X: RunResult{Executed, FinalVars}
    X-->>Adap: Result{Vars, Executed, SessionID}  |  error
```

---

## Flow 1 — stdio (`mhl serve mcp <dir>`)

`cli.runServeMCP` without `--http` calls `mcpserver.Serve(ctx, dir,
os.Stdin, os.Stdout, os.Stderr)`. `ctx` is the signal context
(SIGINT/SIGTERM). A single `session` lives for the whole process; messages
are handled in order, one at a time.

```mermaid
sequenceDiagram
    autonumber
    participant C as MCP client
    participant S as Serve (server.go)
    participant D as server.dispatch
    participant X as execsvc.Run

    Note over S: startup — execsvc.Load(dir) builds the workflow map · one session
    C->>S: JSON-RPC line on stdin
    S->>S: bufio.Scanner + json.Unmarshal into rpcMsg
    S->>D: dispatch(ctx, session, msg)
    alt initialize
        D->>D: session.initialized = true · negotiate version
        D-->>S: result (no resultType · serverInfo at top level)
    else notifications (no id)
        D-->>S: nil (nothing to reply)
    else tools/list · tools/call · ping
        D->>D: requireProtocolContext(session) — legacy passes · stateless needs params._meta
        D->>X: callTool → MkdirTemp + execsvc.Run(Context: ctx)
        X-->>D: Result{Vars}  |  runErr
        D-->>S: toolResult(json(vars), isError=runErr!=nil)
    end
    S->>C: JSON-RPC line on stdout (when the reply is not nil)
    Note over S,C: temp dir removed after the call · SIGINT cancels ctx and the run aborts
```

---

## Flow 2 — HTTP synchronous (`POST /mcp` → `tools/call`)

`cli.runServeMCP --http` calls `mcpserver.ServeHTTP(ctx, addr, dir, token,
logw)`. `http.Server.BaseContext` ties `r.Context()` to the server context,
so **client disconnect OR shutdown** cancels the run.

```mermaid
sequenceDiagram
    autonumber
    participant C as HTTP client
    participant H as handleMCP (http.go)
    participant D as server.dispatch
    participant X as execsvc.Run

    C->>H: POST /mcp  { jsonrpc, id, method:"tools/call", params }
    H->>H: bearer token? · Origin loopback? · method POST?
    H->>H: read body (max 8 MiB) · unmarshal into rpcMsg  (error → -32700)
    H->>H: MCP-Protocol-Version header known? (lenient when absent)
    alt Mcp-Session-Id header present
        H->>H: sessions.Get(sid) → 404 if unknown/expired  (diskSessionStore when --state-dir → any replica resolves it)
    else method == "initialize"
        H->>D: dispatch(r.Context(), session, msg)
        H->>H: mint Mcp-Session-Id · store(session) · sweep stale sessions/runs
        H-->>C: 200 + result + Mcp-Session-Id header
    else no session
        H->>H: ephemeral session (stateless path — dispatch requires params._meta)
    end
    H->>D: dispatch(r.Context(), session, msg)
    D->>D: requireProtocolContext(session)
    D->>X: callTool(r.Context()) → MkdirTemp + execsvc.Run
    Note over H,X: the HTTP handler is BLOCKED here for the whole run
    X-->>D: Result{Vars}  |  runErr
    D-->>H: toolResult(...)
    H-->>C: 200 + JSON-RPC envelope   (notification → 202, no body)
    Note over C,H: DELETE /mcp ends the session (204 / 404) · GET → 405
```

---

## Flow 3 — HTTP asynchronous (`run/start` → `run/status` → `run/cancel`)

`run/*` is routed in `handleMCP` **before** `dispatch` (it is HTTP-only — it
needs the `h.runs` registry). It passes the same protocol-context gate as
`tools/*`. Because it is HTTP-only, the HTTP transport sets `server.asyncRuns`,
so `initialize` / `server/discover` advertise the family under
`capabilities.experimental["mhl.run"]` (`{version, methods:[run/start…]}`) and
each `tools/list` entry carries `_meta.mhl.run` — a client discovers that a long
pipeline must use `run/start` instead of a blocking `tools/call`. Over stdio,
where `run/*` is not routed, neither is present.

**Control tools (Flow 3b).** A stock MCP client (VS Code, Claude Desktop) can
only send `tools/call`, never a custom `run/*` method — so the HTTP `tools/list`
also carries six synthetic tools, `mhl_run_start` / `mhl_run_status` /
`mhl_run_resume` / `mhl_run_cancel` / `mhl_run_list` / `mhl_run_logs`
(`runtools.go`). In `serveMCP`, right after the body is parsed, a `tools/call`
whose name is one of these is rewritten in place: `msg.Method` becomes the
matching `run/*`, `msg.Params` becomes `bridgeRunToolParams(...)` (for
`mhl_run_start`, `{workflow}` → `{name}`; for the rest the arguments object is
already the `run/*` params; the original `params._meta` is carried across so the
protocol-context gate still sees it). It then flows through the ordinary `run/*`
routing below, and `asToolResult` re-frames the reply as a `CallToolResult`
(`structuredContent` = the run-status object, plus a pretty-printed text block); a
`-32602` stays a JSON-RPC error. The rewrite happens before the drain / slot
checks, so `mhl_run_start` is refused while draining exactly like `run/start` and
never takes the synchronous `tools/call` slot. `runToolMethod` /
`asyncRunMethods` are the two lists to extend when adding a `run/*` method.

The run lives in a goroutine whose context descends from
`h.runsCtx`, **not** from `r.Context()`. `runsCtx` is deliberately detached from
the SIGINT/SIGTERM context (`context.WithoutCancel` in `buildHTTP`): a signal
alone does not stop an async run — only `drain()` (`runsCancel`, gated by
`--drain-timeout`) or a per-run `cancel()` (`run/cancel`, shutdown) does.

**Across replicas** (`h.cps.Shared()` — a `--state-dir` on shared storage, or an
extension store): `execRun` publishes a `RunStatusRec` (state, current step,
and — on the terminal publish — the run's final `vars`, stored through
`runtime.RedactVars` so no resolved credential reaches the shared store) each
`OnStep`, so another replica's `run/status` reconstructs a `working` run it
never started, or a finished one with the same result, and its `run/cancel`
writes a `cancel` flag under `run/<id>/` that the owning replica observes (a 1 s
`watchRemoteCancel` poll + each step boundary) and turns into a local
`cancel()`. `reconstructRun` falls back to the status record when there is no
checkpoint (a run without `per_step` still working elsewhere, or a completed one
whose checkpoint was cleared); such a run is marked `remote` and `run/status`
re-reads the record on each poll. A terminal run's record is **not** deleted
when `execRun` finishes — doing so made the same `runId` resolve on the replica
that ran it and 404 everywhere else — it is kept for `terminalRunTTL` (default
10 min; `HTTPConfig.TerminalRunTTL` / `MHL_SERVE_TERMINAL_RUN_TTL`) and then the
whole `run/<id>/` subtree is deleted by `sweepRuns` (see below). Splitting this
from `sessionTTL` bounds a shared store's size — and every reconcile / sweep
scan's cost tracks it directly. The `h.runs` registry itself stays
process-local.

**Run lock** (`h.lock != nil` — only when the store is an extension store that
advertised the `cas` capability, i.e. implements `PutIfAbsent` /
`CompareAndSwap`; see `runlock.go`): before `execRun` drives a run it
`acquire`s `run/<id>/lock` = `{holder, token, expires}` and renews it on a
`runLockHeartbeat` (`runLockTTL/3`; `runLockTTL` defaults to 45s, widened by
`HTTPConfig.RunLockTTL` / `MHL_SERVE_RUN_LOCK_TTL` on a CPU-contended host so a
slow renew does not read as a dead replica — `setRunLockTiming` re-derives the
heartbeat, renew budget, and `reconcileStaleAfter` from it). Each `acquire`
mints a random `token` and
returns an immutable `leaseHandle{runID, token}`; `execRun` keeps it for the
attempt and passes it to `renew` / `release`, which compare-and-swap only
against a record that still carries this replica's `holder` **and** that exact
`token` — a later `acquire` of the same run (this replica lost the lease and
took it back) yields a different handle, so a stale holder's late `renew` /
`release` cannot touch the successor's (or its own new) lease. `release` is a
conditional `CompareAndSwap` to an expired tombstone (the next `acquire`
overwrites it; `Remove` sweeps it) — never an unconditional `Delete`.

A confirmed lease is a hard precondition. An `acquire` that returns an **error**
(store unreachable) fails the run — `execRun` does not fall back to running
uncoordinated. A second replica's `acquire` that finds a fresh lock marks the
run `failed` ("executing on another replica"); `runResume` does the same `peek`
up front for a clean `-32602`, and refuses with `-32603` when `peek` itself
errors (`lockUnknown` — it cannot rule out a live worker). `heartbeatLock`
(`heartbeatDecision`) `cancel()`s the run when `renew` reports the lease is gone
**or** when renews have been failing long enough that the lease is within one
heartbeat of expiring — it stops *before* a takeover elsewhere could begin, not
merely after N failures. Each `renew` is bounded by `renewBudget` (a ctx
timeout) so a wedged store cannot stall the loop, and an independent watchdog
timer in the same `select` cancels the run if no `renew` succeeds within the
safe window even if a `renew` call never returns. If the holder simply stalls
past `runLockTTL`, another replica's `acquire` takes the lapsed lock over via
`CompareAndSwap`.
`reconstructRun` / `refreshRemote` run `markIfLeaseExpired`: a `remote` run the
status says is `working` but whose lock is positively absent/expired is reported
`failed` + `resumable` — a store read error leaves it `working` — and takeover
is an explicit `run/resume`, never automatic.

Without a `cas`-capable store the lock is `nil`: a configured `Store` then
refuses to start unless `--single-replica` / `MHL_SERVE_SINGLE_REPLICA`
acknowledges a one-writer deployment.

Checkpoint writes are **fenced on the lease**: the `extStateStore` `execRun`
builds carries a `stateFence` with the run's lock key, this replica's holder id
and the lease token. When the store advertises `"fence"` (`FencedWriter` —
`mhl-store-postgres` `put_fenced` / `delete_fenced`), each `Save` / `Clear` is
one atomic statement conditioned on the lease record still naming this
holder+token — a replica that stalled past its lease and was taken over has the
write **rejected by the store**, no TOCTOU window. Without `"fence"` it degrades
to a check-then-write via `runLock.ownsLease` (a narrow window). Either way the
loser gets `ErrLeaseLost`.

```mermaid
sequenceDiagram
    autonumber
    participant C as HTTP client
    participant H as handleRun (runs.go)
    participant Reg as h.runs (registry)
    participant G as execRun goroutine
    participant X as execsvc.Run

    C->>H: POST /mcp  run/start { name, arguments }
    H->>H: gate (session or params._meta) · resolve tool  (-32602 if unknown)
    H->>H: ctx,cancel = WithCancel(runsCtx)   %% runsCtx detached from SIGTERM
    H->>Reg: runs[runId] = asyncRun{ state:"working", cancel, done }
    H->>G: go execRun(ctx, rn, resume=false)
    H-->>C: 200 + { runId, state:"working" }
    Note over H,C: immediate reply — connection released

    Note over G: runs in the background
    G->>X: execsvc.Run(Context: ctx, BaseDir: h.runsDir, Session: runId, OnStep: cb)
    loop each step
        X->>Reg: cb → rn.step / rn.stepIndex / rn.stepTotal / rn.reached / rn.updated  (under rn.mu)
    end
    X-->>G: Result{Skipped, Executed, Vars}  |  runErr
    G->>Reg: rn.state = completed / failed / canceled / paused · rn.resumable = checkpoint on disk (always, for paused) · close(rn.done)
    Note over G: completed → runtime clears the per-step checkpoint; the status record (with redacted vars) is kept for sessionTTL, then swept · failed/canceled/paused → whole state subtree kept for run/resume

    C->>H: POST /mcp  run/status { runId }
    H->>Reg: ownedRun = lookupRun · else reconstructRun (claims it) · reject if owner != caller
    H-->>C: 200 + { state, step, stepIndex, stepTotal, reached[], resumable?, vars?, error? }
    Note over H,C: a run belongs to the session that started it — a non-owner (and an unknown id) both get -32602 "unknown runId"

    opt cancellation
        C->>H: POST /mcp  run/cancel { runId }
        H->>Reg: rn.cancel() and, if "working", rn.state = "canceled"
        H-->>C: 200 + { state:"canceled" }
        Note over G,X: runCtx.Err() at the next step boundary ends the run (in-flight step finishes · execRun does not overwrite "canceled")
    end

    opt resume (a `failed` run needs checkpoint { strategy: "per_step" }; a `paused` run always qualifies)
        C->>H: POST /mcp  run/resume { runId, arguments? }
        H->>Reg: lookupRun · else reconstructRun · reject if working or no checkpoint
        H->>Reg: merge arguments over rn.args · fresh ctx,cancel,done · rn.state = "working"
        H->>G: go execRun(ctx, rn, resume=true)
        H-->>C: 200 + { state:"working" }
        Note over G,X: execsvc.Run(Session: runId, Resume: true) → Runner loads the checkpoint,<br/>restores vars, restarts at NextStep (the failed / pausing step) · inputs re-applied shadow checkpoint vars
    end

    Note over Reg: run/list returns only the caller's runs · `initialize` AND a 1-minute `housekeepLoop` timer drop completed runs older than sessionTTL (default 1 h; `MHL_SERVE_SESSION_TTL`) from the in-memory registry and, on a shared store, delete the whole `run/<id>/` subtree of terminal runs older than `terminalRunTTL` (default 10 min; `MHL_SERVE_TERMINAL_RUN_TTL`) with no resumable checkpoint; the same tick sweeps idle sessions · reconcile runs on its own ~15 s cadence, not every claim-loop tick · a resumable run is kept in the registry for the process lifetime so its owner binding holds · on-disk state is GC'd by runtime.PruneExpired · shutdown cancels all and, only for a temp runsDir, deletes it
```

### `asyncRun` states

`RunState` (`runstate.go`) is the typed enum. Its underlying type is `string`,
so the wire JSON is unchanged. `IsTerminal()` = completed/failed/canceled;
`IsPreExecution()` = pending/claimed/queued (safe to cancel with no goroutine
to stop and no external effect yet).

```
pending ──▶ claimed ──▶ working    (durable intake — Etapa 1, no producer yet:
        │            │              run/start writes a `pending` record to a CAS
        │            │              store, a per-replica claim loop flips it to
        │            │              `claimed` then acquires the lease)
        └────────────┴─▶ canceled  (run/cancel on a pre-execution run)

queued  ──▶ working           (a concurrency slot freed — see --max-concurrent-runs)
        └─▶ canceled          (run/cancel or shutdown while still waiting for a slot)

working ──▶ completed         (run finished with no error — per-step checkpoint cleared;
        │                      on a shared store the status record, with redacted vars,
        │                      lingers for terminalRunTTL so every replica agrees, then sweepRuns deletes it)
        ├─▶ failed            (runErr != nil and ctx not cancelled — resumable if a checkpoint is on disk;
        │                      a step's `timeout <dur>` clause elapsing lands here, `error` wraps
        │                      runtime.ErrStepTimeout, and a resume re-enters the step with a fresh budget)
        ├─▶ paused            (a step called `pause(...)` — a human-in-the-loop hand-off, not a failure;
        │                      `reason` carries the pause value, `vars` the state at the pause point,
        │                      always `resumable` (pause writes its own checkpoint, no `checkpoint {}` block
        │                      required), and the state subtree is kept — not removed like `completed`)
        └─▶ canceled          (run/cancel, or runErr with ctx cancelled)

failed / canceled / paused ──▶ queued|working   (run/resume — re-enters the failing / pausing step)
```

A run starts `working` immediately unless `--max-concurrent-runs` is set and
every slot is taken — then it is `queued`. A run status carries no queue
position: deriving one meant scanning the whole registry on every reply (and
O(n^2) inside `run/list`), so aggregate queue depth lives in `/metrics` as
`mhl_serve_runs_queued` instead. A synchronous `tools/call` does not queue: it
holds the client connection while it waits up to ~5s for a slot, then either
runs or returns `-32000` "server at capacity".

**`runId` contract:** `run/start` returns a `runId` that is durable from that
call — it is not a placeholder that a later step upgrades. There is no separate
`claim_id`. When durable intake lands, that same `runId` names the `pending`
record and every state after it. `run/start` / `run/resume` also reject
arguments that are not JSON-serialisable or exceed 256 KiB (`checkRunInputs`),
because they travel with the durable run record.

**`ClaimNext` seam:** `claim.go`'s `claimNext` takes the next `pending` run via a
native `ClaimNexter` fast path when the store or KV offers one — `mhl-store-postgres`
backs it with `SELECT … FOR UPDATE SKIP LOCKED` (the `"claim"` capability;
`extKV.ClaimNext`), returning `ErrClaimNextUnsupported` otherwise so the caller
falls back to `claimNextCAS`, a compare-and-swap scan that flips the oldest
`pending` `RunStatusRec` to `claimed` and stamps `Holder`. The per-replica claim
loop (`claimLoop` / `drainClaims`) drives it, bounded by the concurrency
semaphore; each claim's store round-trip feeds `mhl_serve_intake_claim_latency_seconds`.
Durable intake needs a CAS-capable extension store, like the run lock. The
loop's other job, `reconcileRuns` — returning a `claimed` / `working` / `paused`
run whose lease is positively gone to `pending` — runs on its own ~15 s cadence
(not every 1 s tick) and reads the whole status set through `ListStatuses`: a
`scan`-capable store answers that with one `list_statuses` query instead of a
`list` plus a `get` per run.

`reached` is the ordered list of steps that **started** (fed by `OnStep`);
on completion it becomes `Result.Skipped ++ Result.Executed` (authoritative,
and across a resume it includes the steps the resume skipped over). `vars`
appears in `completed` and `paused`; `error` only in `failed` / `canceled`;
`reason` only in `paused`; `resumable` whenever `run/resume` can continue the
run.

`run/logs { runId, since? }` returns `{ text, nextSince, dropped? }` — this
run's own ~64 KiB rolling copy of its `step:` / `log()` output, cursored by
byte offset (poll with the previous `nextSince`). Owner-gated like
`run/status`. A run reconstructed from disk after a restart has an empty
buffer (its output happened in the previous process). The same output is also
written to the server's stderr diagnostics sink.

`text` is redacted as a stream, not per-response: a resolved credential is
masked even when it is split across two writes or lands on a poll boundary.
While the run is still producing output, `run/logs` withholds a trailing
window the length of the longest registered secret (a secret could still be
arriving) and never advances `nextSince` into the middle of a masked value;
the tail is released once the run reaches a terminal state. A poll that
returns no new `text` leaves `nextSince` unchanged.

### Resources (`resources.go`)

Read-only detail, addressed by `mhl://` URI, behind the `resources` capability
(advertised on both transports):

- `mhl://workflow/<name>` — a JSON manifest projected from the loaded
  `execsvc.Workflow` / `runtime.Pipeline` (`workflowManifest`): ordered steps,
  typed inputs, `inputSchema`, checkpoint config, parallel groups, step
  timeouts, loop config, and the program's `declared` agents/tools/memory/…
- The `.mh` source is deliberately **not** a resource: a deployment's program
  and prompts may be confidential, and a client needs only the interface.
- `mhl://run/<id>/logs` and `.../result` — an async run's `ringLog` output and
  `runView` JSON. **HTTP-only** (need the registry) and owner-gated exactly
  like `run/status`.

`resources/list` + `resources/read` are cases in the shared `server.dispatch`
(gated by `requireProtocolContext`); `dispatch`'s `readResource` only serves
`mhl://workflow/*`. `serveMCP` intercepts first: `resources/list` there returns
`workflowResourceList(...)` ++ `h.runResourceList(sess)`, and a `resources/read`
whose `uri` is `mhl://run/*` (`isRunResourceURI`) goes to `h.readRunResource`
before `dispatch` sees it. `asToolResult` also appends `resource_link` items
(logs + result) to any bridged `mhl_run_*` reply that carries a `runId`. Adding
a resource kind → `workflowResourceList` / `readWorkflowResource` (or the run
pair) plus the URI constants.

### Identity & ownership

`handleMCP` runs a `TokenVerifier` (verifier.go) on every request: `staticToken`
(the historical `Authorization: Bearer <--token>` check, principal `""`) or —
with `--principal-header` — `trustedHeader`, which requires that bearer check to
pass *and then* reads the principal from the named header (set by an upstream
authorizer; see `tests_e2e/cloud/README.md`). serve.go refuses `--principal-header`
without `--token`.

`rn.owner` = `httpServer.ownerOf(session)` — `sha256("principal:"+p)` when the
verifier produced a principal `p`, else the Phase-0 `sha256(Mcp-Session-Id)`
fallback (so a plain `--token` / no-verifier deployment is unchanged; stateless
callers still share the `""` owner). `ownedRun` gates `run/status` /
`run/resume` / `run/cancel` / `run/logs`, and `run/list` filters to the
caller's own runs; a non-owner is answered exactly like an unknown `runId`
(`-32602`), so the method is not an existence oracle.

For a principal-owned run the owner is persisted to `<runId>/owner`
(`CheckpointStore.WriteOwner`), so after a restart `reconstructRun` hands the run
back only to that same principal — a different caller naming the `runId` gets
`-32602`. A session-hash owner is *not* persisted (each process mints fresh
session ids), so there the historical "first caller to name the `runId`
reclaims it" still applies.

`context.principal` (a `context:` block) exposes the raw verified identity of
the current leg's caller (the starter, or the resumer) to the workflow — for
audit, not authorization.

### Persistence

Async run state lives under `<runsDir>/.mhl/state/<runId>/`. `runsDir` is
`--state-dir` / `MHL_SERVE_STATE_DIR` when given (durable — a later process
`run/status`/`run/resume`s a `runId` it never started, via `reconstructRun`),
otherwise a per-process temp dir removed on shutdown. Checkpoints are only
written when the workflow declares `checkpoint { strategy: "per_step" }` — one
small JSON file (`tmp` + `rename`) per completed step, sized by the pipeline's
variable state. `run/status` on a live run stays a pure in-memory read; disk
is touched only on `run/resume` or a status poll after the registry entry is
gone.

A caller `--state-dir` also puts **protocol sessions** on shared storage:
`diskSessionStore` (`store.go`) writes one JSON file per id under
`<runsDir>/.mhl/state/sessions/`, so an `Mcp-Session-Id` minted by `initialize`
on one replica is a resolvable session on any other pointed at the same dir —
no forced re-`initialize`, and a `run/start` on pod A is visible to
`run/status` on pod B using that same session (the owner check then runs as
usual). No `--state-dir` keeps `memSessionStore` (process-local).

**External store (Phase 3a).** When the workflow directory declares one
`extension store <Name> { dir: ... }`, `mhl serve mcp --http` binds that
extension (host-side, not via the interpreter) and routes durable state
through it instead of `.mhl/state`: an `extStateStore` intercepts the Runner's
per-step checkpoints (`runtime.StateStore`, injected via
`execsvc.Request.StateStore`), `extCheckpointStore` serves the
reconstruct/owner path, and `extSessionStore` holds sessions — all as
`get`/`put`/`delete`/`list` calls on `run/<id>/…` and `session/<id>` keys.
The **run registry stays in-memory per pod**: another pod still
`reconstructRun`s a run from the shared store, but live cross-pod
cancel/progress is Phase 4. `--state-dir` is then only a scratch path for the
interpreter's own working files.

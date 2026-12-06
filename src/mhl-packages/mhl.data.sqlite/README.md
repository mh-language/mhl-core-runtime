# mhl-sql-sqlite

An **official** `data`-kind [mhl extension](https://github.com/mh-language/mhl-core-runtime/blob/main/tests_e2e/extensions/extension-protocol.md):
run **free-form data queries (DQL)** against a local SQLite file from a `.mh`
workflow and get rows back as JSON objects. The SQLite counterpart of
[`mhl-sql-postgres`](../mhl.data.postgres/), with the same methods.

This is **not** the `state` KV backend — that's
[`mhl-store-sqlite`](../mhl.state.sqlite/). Different kind (`data` vs
`state`), so both can be installed at the same time.

Unlike the other packages here it is written in **Rust** (`rusqlite` with
SQLite compiled in): no server, no system `libsqlite3`, one static binary per
platform.

```mhl
extension data Db {
    path:      "data/app.db"
    read_only: true                # default — DQL only
}

pipeline Enrich {
    step pull {
        var users = Db.query(
            "SELECT id, email, plan FROM users WHERE org = ?1 AND active = ?2",
            orgId, true)
        log(users)   # [{"id":1,"email":"…","plan":"pro"}, …]
    }
}
```

## Methods

| method | |
|---|---|
| `query(sql, ...args): [object]` | run a SELECT; each row an object keyed by column name, in column order |
| `queryRow(sql, ...args): object` | the first row, or `null` |
| `queryValue(sql, ...args): any` | first column of the first row, or `null` |
| `exec(sql, ...args): number` | one DML/DDL statement, returns affected rows |
| `execScript(sql): number` | a **multi-statement** DDL/DML script in **one transaction** (all-or-nothing); no bind params |

The **first argument is the SQL**; the rest bind to its parameters. A value is
never interpolated into the SQL text. Numbered parameters — `?1`, `$1`, `:1`,
`@1` — pick that argument and may repeat or appear out of order, so a query
written for `mhl-sql-postgres` (`$1, $2`) runs unchanged; a plain `?` takes
the next position. The argument count must match the highest parameter used.

`exec` / `execScript` **error unless `read_only: false`** — that switch turns
this into a read-write capability (DML *and* DDL) and lets the file (and its
parent directories) be created on first use. With `read_only: true` the file
must already exist.

## Properties

| property | default | |
|---|---|---|
| `path` | — | database file; required |
| `read_only` | `true` | see above |
| `max_rows` | `10000` | a `query` returning more rows errors; `0` = default |
| `busy_timeout_ms` | `5000` | wait on a locked database before `SQLITE_BUSY` |
| `statement_timeout_ms` | `0` (off) | abort a statement running longer than this |
| `log` | — | JSON-lines wire trace (SQL head + arg count, never values) |

`PRAGMA foreign_keys = ON` is set on every connection.

Every declaration has its own connection, opened with its own properties: two declarations
with different paths write to different files, and a read-only one keeps refusing writes even
when another declaration writes the same file. Properties are read on every call, so a `path`
computed by an expression opens the new file on the call that computes it. The process keeps
at most 32 connections open and closes the least recently used one to make room.

## Types

| SQLite | JSON |
|---|---|
| `NULL` | `null` |
| `INTEGER` / `REAL` | number (`NaN`/`±Inf` → `null`) |
| `TEXT` | string — parsed into a nested value when the column is declared `JSON` |
| `BLOB` | base64 string |

Arguments bind the other way: booleans as `0`/`1`, arrays and objects as JSON
text (ready for SQLite's `json_*` functions).

### Deploying DDL

```mhl
extension data Migrate {
    path:      "data/app.db"
    read_only: false                # required for exec / execScript
}

pipeline Setup {
    step schema {
        Migrate.execScript("
            CREATE TABLE IF NOT EXISTS audit (
                id     INTEGER PRIMARY KEY,
                at     TEXT NOT NULL DEFAULT (datetime('now')),
                actor  TEXT NOT NULL,
                action TEXT NOT NULL
            );
            CREATE INDEX IF NOT EXISTS audit_at_idx ON audit (at);
        ")
    }
}
```

If any statement fails, the whole script rolls back. `VACUUM` cannot run in a
transaction; send it through `exec`.

## "DQL only" — enforced in depth

1. `read_only: true` (default) opens the file with **`SQLITE_OPEN_READ_ONLY`**
   (attached databases inherit it) and sets **`PRAGMA query_only`**, so SQLite
   rejects any write — `INSERT … RETURNING` through `query` included.
2. Each call prepares **exactly one statement**; a `;`-stacked second
   statement is an error.
3. Parameters are **always bound**, never concatenated.

Reinforce with `max_rows` and `statement_timeout_ms`.

## Build

Needs the Rust toolchain pinned in `rust-toolchain.toml` (rustup installs it,
with every release target, on first use).

```sh
make build test vet     # host binary in bin/, cargo test, fmt + clippy
make smoke              # end-to-end through a local mhl
make release            # all six platforms — needs: pip install cargo-zigbuild
```

`make release` cross-compiles with [cargo-zigbuild](https://github.com/rust-cross/cargo-zigbuild):
zig acts as the C compiler for SQLite's amalgamation on every target. Linux
binaries link musl statically; Windows arm64 uses the `gnullvm` ABI. Binaries
keep the runtime's `<goos>-<goarch>` naming.

## Versioning

The package version lives in `extension.mh` and `Cargo.toml` (the binary
reports it through `CARGO_PKG_VERSION`); CI rejects disagreement.

## Layout

| File | |
|---|---|
| `src/main.rs` | JSON-RPC loop and dispatch (calls handled in order; one connection per distinct set of declaration properties) |
| `src/sql.rs` | connection, `query`/`queryRow`/`queryValue`/`exec`/`execScript`, parameter binding, row→JSON |
| `smoke.sh` | end-to-end through `mhl`: DDL + writes, then read-only reads and a rejected write |

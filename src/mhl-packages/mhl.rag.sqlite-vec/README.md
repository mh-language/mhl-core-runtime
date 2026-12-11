# mhl-rag-sqlite-vec

An **official** `rag`-kind [mhl extension](https://github.com/mh-language/mhl-core-runtime/blob/main/tests_e2e/extensions/extension-protocol.md):
a vector store for **retrieval-augmented generation** in a local SQLite file,
searched with [sqlite-vec](https://github.com/asg017/sqlite-vec). A workflow
keeps text chunks with their embeddings and metadata, then asks for the `k`
nearest to a query embedding, optionally filtered by metadata.

It is written in **Rust** (`rusqlite` with SQLite compiled in, and sqlite-vec
v0.1.9 linked statically): no server, no system `libsqlite3`, no network, one
static binary per platform.

The package **stores and searches embeddings; it does not compute them**. The
workflow does, with whatever embedding model it uses (see
[Embeddings](#embeddings)), so the same store works with any model and any
dimension.

```mhl
extension rag Docs {
    path:       "data/docs.db"
    dimensions: 768                     // the embedding model's
    filterable: { source: "text" }      // metadata a search can filter on
}

pipeline Ingest {
    input file: string

    step index {
        var chunks = fs.read(file).split("\n\n").filter((c) -> !c.trim().is_empty())
        var vectors = Embed.texts(chunks)
        var items = []
        for (var c in chunks.enumerate()) {
            items.append({
                id: "${file}#${c.index}",
                embedding: vectors[c.index],
                text: c.value,
                metadata: { source: file }
            })
        }
        var stale = Docs.deleteWhere({ source: file })   // re-ingesting replaces the file's chunks
        var n = Docs.upsertMany(items)
        log("indexed ${n} chunks of ${file}")
    }
}

agent Answer {
    engine: "cli/claude-code"
    command: "claude"
    args: ["-p", "${prompt}"]
}

pipeline Ask {
    input question: string

    step answer {
        var hits = Docs.search(Embed.texts([question])[0], k: 4)
        var context = hits.map((h) -> h.text).join("\n---\n")
        var reply = Answer.run(prompt: "Answer from this context only:\n${context}\n\nQuestion: ${question}")
        log(reply)
    }
}
```

## Methods

| method | |
|---|---|
| `upsert(id, embedding, text?, metadata?): bool` | insert the chunk, or replace the one with this `id`; `true` when the id was new |
| `upsertMany(items): number` | upsert every `{id, embedding, text?, metadata?}` in **one transaction** (all or nothing); returns how many ids were new |
| `search(embedding, k?, filter?, max_distance?): [object]` | the `k` (default 5, at most 4096) chunks nearest to `embedding` that pass `filter`, nearest first: `[{id, distance, text, metadata}]` |
| `get(id): object` | `{id, text, metadata, embedding}`, or `null` |
| `delete(id): bool` | delete one chunk; `false` when there was none |
| `deleteWhere(filter): number` | delete every chunk the filter matches; the filter is required |
| `count(filter?): number` | how many chunks pass the filter (all without one) |
| `info(): object` | `{collection, dimensions, metric, filterable, count, read_only, sqlite_vec}` |

Every argument may be passed by position or by name —
`Docs.search(q, 4)` and `Docs.search(q, k: 4)` are the same call — and a `null`
counts as absent. An unknown argument is an error.

`id` is a string you choose (`"handbook.md#3"`); `text` is any string, returned
as is; `metadata` is any JSON object, returned as is. An `embedding` must hold
exactly `dimensions` finite numbers (stored as float32); with the `cosine`
metric it must not be all zeros.

`max_distance` drops the chunks farther than it, so fewer than `k` may come
back: the way to say "nothing relevant" instead of always handing the `k`
nearest to the model.

## Filters

A filter applies to the **filterable** metadata keys only, and it applies
**before** the `k` nearest are picked (sqlite-vec metadata columns), so a
filtered search still returns `k` chunks whenever `k` match.

```mhl
Docs.search(q, filter: { source: "handbook.md" })                    // equality
Docs.search(q, filter: { source: ["handbook.md", "faq.md"] })        // one of
Docs.search(q, filter: { year: { gte: 2024, lt: 2026 }, draft: false })
```

| operator | |
|---|---|
| `eq` `ne` | equal, not equal (a bare value is `eq`) |
| `gt` `gte` `lt` `lte` | ranges, on `text` (lexical), `integer` and `float` |
| `in` | one of a non-empty list (a bare list is `in`); not on `boolean` |

Keys are ANDed. A `boolean` column takes only `eq`/`ne`. A `$` prefix
(`$gte`) is accepted too. Filtering on a key that is not filterable is an
error naming the columns the collection has.

## Properties

| property | default | |
|---|---|---|
| `path` | — | the SQLite file; required. Created on first use (with its directories) unless `read_only` |
| `collection` | `"chunks"` | the collection (a `vec0` table) in that file; several can share one file |
| `dimensions` | — | embedding length, 1–8192; required to **create** the collection |
| `metric` | `"cosine"` | `cosine`, `l2` or `l1` |
| `filterable` | `{}` | metadata keys a filter can use, with their types: `text`, `integer`, `float`, `boolean` (or mhl's `string`, `number`, `bool`); at most 16 |
| `read_only` | `false` | open the file read-only (plus `PRAGMA query_only`): `search`, `get`, `count`, `info` only |
| `busy_timeout_ms` | `5000` | wait on a database another process has locked |
| `log` | — | JSON-lines wire trace: operation, row count, duration — never ids, text or vectors |

### A collection's shape is fixed

`dimensions`, `metric` and `filterable` are fixed when the collection is
created: sqlite-vec builds the table from them. They are recorded in a
`mhl_rag_collections` table in the same file, so:

- a later declaration may **leave them out** and adopts the recorded shape —
  a query-side declaration needs only `path` (and `collection`);
- a declaration that **contradicts** one fails, naming both values. To change
  the shape, write to a new collection (or file) and re-ingest.

Because sqlite-vec metadata columns cannot hold `NULL`, **every chunk must
carry every filterable key**, with a value of the column's type; a chunk
without one is refused (`metadata.year: required …`). Keep `filterable` to
the keys you filter on; anything else goes in `metadata` freely.

### Distances

`distance` is the metric's: for `cosine`, `1 − cosine similarity` (0 =
same direction, 1 = orthogonal, 2 = opposite); for `l2` the Euclidean
distance; for `l1` the Manhattan distance. Smaller is nearer.

## Embeddings

Compute them in the workflow, with the same model for ingestion and queries.
A `tool` keeps that in one place; this one asks a local
[Ollama](https://ollama.com) (`nomic-embed-text`, 768 dimensions):

```mhl
tool Embed {
    /// One embedding per text, in order.
    texts(input: string[]): any {
        var r = http.post("http://localhost:11434/api/embed",
            body: { model: "nomic-embed-text", input: input },
            raise_for_status: true)
        return r.json.embeddings
    }
}
```

The model packages `mhl.model.openai` and `mhl.model.google` (0.2.0 and later)
embed without a tool: a declaration that names an `embedding_model` has an
`embed` method, one vector for a string, one per text for an array.

```mhl
extension model Embedder from "mhl.model.google" {
    api_key: env("GEMINI_API_KEY")
    embedding_model: "gemini-embedding-001"
    embedding_dimensions: 768           // the collection's dimensions
}
```

Then `Embedder.embed(chunks, task: "document")` when ingesting, and
`Embedder.embed(question, task: "query")` when searching: Gemini embeds the two
differently, which makes retrieval better; OpenAI's models ignore `task`.
`mhl.model.openai` with `base_url: "http://localhost:11434/v1"` reaches the
same local Ollama.

## Storage

Each collection is one sqlite-vec `vec0` virtual table:

```sql
CREATE VIRTUAL TABLE chunks USING vec0(
    id text primary key,
    embedding float[768] distance_metric=cosine,
    source text,          -- one metadata column per filterable key
    +text text,           -- auxiliary: returned, not filterable
    +metadata text        -- the whole metadata object, as JSON
)
```

`search` is sqlite-vec's exact (brute-force) KNN: every search scans the
collection's vectors (the filter narrows the scan), which suits the
document sets a workflow usually carries, not a web-scale index. `upsert` updates a row in
place when the id exists (sqlite-vec 0.1.9 has no `INSERT OR REPLACE` on
`vec0`). The file is an ordinary SQLite database: `mhl.data.sqlite` can open it
too, though not the `vec0` tables (it does not load sqlite-vec).

Every declaration has its own connection, opened with its own properties, and
properties are read on every call, so a `path` computed by an expression opens
the new file on the call that computes it. The process keeps at most 32
connections open and closes the least recently used one to make room.

## Build

Needs the Rust toolchain pinned in `rust-toolchain.toml` (rustup installs it,
with every release target, on first use).

```sh
make build test vet     # host binary in bin/, cargo test, fmt + clippy
make smoke              # end-to-end through a local mhl
make release            # all six platforms — needs: pip install cargo-zigbuild
```

`make release` cross-compiles with [cargo-zigbuild](https://github.com/rust-cross/cargo-zigbuild):
zig acts as the C compiler for SQLite's amalgamation and sqlite-vec's source on
every target. Linux binaries link musl statically; Windows arm64 uses the
`gnullvm` ABI. Binaries keep the runtime's `<goos>-<goarch>` naming.

## Versioning

The package version lives in `extension.mh` and `Cargo.toml` (the binary
reports it through `CARGO_PKG_VERSION`); CI rejects disagreement. The
sqlite-vec version is pinned in `Cargo.toml` and reported by `info()`.

## Layout

| File | |
|---|---|
| `src/main.rs` | JSON-RPC loop, dispatch and argument reading (calls handled in order; one connection per distinct set of declaration properties) |
| `src/store.rs` | collections (create, record and check the shape), chunks, filters, `search`/`get`/`delete`/`count` |
| `src/tests.rs` | unit tests, end to end through the wire format |
| `smoke.sh` | end-to-end through `mhl`: ingest, filtered searches and reads read-only, refused writes |

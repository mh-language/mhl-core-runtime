# mhl-packages

Official external extensions for [`mhl`](https://github.com/mh-language/mhl-core-runtime),
the Meta-Harness Language runtime. They live in the mhl monorepo under `src/mhl-packages`,
next to the runtime (`src/mhl-runtime`), the VS Code extension (`src/mhl-vscode`) and mhl
studio (`src/mhl-studio`), and are released on their own `packages-vX.Y.Z` tags.

| Package id | Kind | Archive / binary | Language | Backend |
| --- | --- | --- | --- | --- |
| [mhl.a2a](mhl.a2a/) | a2a | `mhl-a2a` | Go | Agent2Agent (A2A) 0.2.x client; the only one: the runtime has none built in |
| [mhl.data.postgres](mhl.data.postgres/) | data | `mhl-sql-postgres` | Go | PostgreSQL data queries (DQL, read-only by default) |
| [mhl.data.redis](mhl.data.redis/) | data | `mhl-cache-redis` | Go | Redis cache with TTL |
| [mhl.data.sqlite](mhl.data.sqlite/) | data | `mhl-sql-sqlite` | Rust | SQLite data queries (DQL, read-only by default) |
| [mhl.mail.smtp](mhl.mail.smtp/) | mail | `mhl-mail-smtp` | Go | Sends e-mail through an SMTP server (STARTTLS or implicit TLS, `AUTH PLAIN`/`LOGIN`), with attachments; every recipient must match the declaration's `allowed_recipients` |
| [mhl.mcp](mhl.mcp/) | mcp | `mhl-mcp` | Go | Model Context Protocol client (stdio, HTTP; 2026-07-28 and the 2025 handshake); the only one: the runtime has none built in |
| [mhl.model.anthropic](mhl.model.anthropic/) | model | `mhl-model-anthropic` | Go | Claude through the Claude API, as an agent's engine (`engine: Claude`): runs the tool-use loop over the agent's `tools:`, each tool run by the runtime |
| [mhl.model.google](mhl.model.google/) | model | `mhl-model-google` | Go | Gemini through the Gemini API, as an agent's engine (`engine: Gemini`): runs the function-calling loop over the agent's `tools:`, each tool run by the runtime; `embed` returns a text's embedding |
| [mhl.model.openai](mhl.model.openai/) | model | `mhl-model-openai` | Go | OpenAI models through the Responses API, as an agent's engine (`engine: GPT`): runs the function-calling loop over the agent's `tools:`, each tool run by the runtime; `embed` returns a text's embedding |
| [mhl.otel](mhl.otel/) | telemetry | `mhl-otel` | Go | OpenTelemetry: sends the spans of mhl runs over OTLP (http/protobuf, grpc); bound by `MHL_TELEMETRY=mhl.otel`, configured by `OTEL_*` |
| [mhl.rag.sqlite-vec](mhl.rag.sqlite-vec/) | rag | `mhl-rag-sqlite-vec` | Rust | Vector store for retrieval-augmented generation on SQLite + [sqlite-vec](https://github.com/asg017/sqlite-vec): chunks with embeddings and metadata, KNN search filtered by metadata; the workflow computes the embeddings |
| [mhl.state.postgres](mhl.state.postgres/) | state | `mhl-store-postgres` | Go | PostgreSQL durable runtime state |
| [mhl.state.redis](mhl.state.redis/) | state | `mhl-store-redis` | Go | Redis durable runtime state |
| [mhl.state.sqlite](mhl.state.sqlite/) | state | `mhl-store-sqlite` | Go | Local SQLite durable runtime state |

The package id (also its directory) is what `extension.mh` and the lock file
name; the kind is what a workflow declares (`extension data Db { … }`); the
archive name is the release asset (`<name>.tar.gz`) and the binary stem.
The protocol clients (`mhl.a2a`, `mhl.mcp`) keep the id the runtime's removed built-ins had,
`mhl.<kind>`, so a workflow written `from "mhl.mcp"` for those still resolves. The runtime
ranks a locked package above a bundled one; its official list maps the `mcp` and `a2a`
kinds to these ids, which is what its "install" hint and lint warning name.

Each package keeps its own Go module or Cargo crate and dependencies. The `EXTENSIONS` variable
in [Makefile](Makefile) is the authoritative distribution list. Every package has the same
layout: its code under `src/`, and at its root only what describes, builds or tests it.

```text
mhl.<kind>.<backend>/
├── src/                  # code and unit tests: main.go + *.go (Go) or main.rs + *.rs (Rust)
├── extension.mh          # manifest: id, version, api_version, executable, declarations
├── README.md             # packaged with extension.mh into every archive
├── Makefile              # name / build / test / vet / dist / release (+ up / down)
├── go.mod, go.sum        # Go; or Cargo.toml, Cargo.lock, rust-toolchain.toml, rustfmt.toml
├── docker-compose.yml    # only if the package needs a service (+ its seed data, e.g. initdb/)
└── smoke.sh              # end-to-end check through the runtime
```

The version a binary reports on the wire is read from `src/main.go` (`extVersion`) or
`Cargo.toml` (`version`), and must equal `extension.mh`'s (`package_release.py check-versions`).
The
[extension protocol](../../docs/site/Docs-Extensions.dc.html)
(manifest schema, JSON-RPC wire contract, permissions, lock files) is documented with the
language; this directory only implements adapters against it.

## Release policy

Bundles are tagged `packages-vX.Y.Z` (with optional SemVer prerelease/build
suffixes), independent of the language's `vX.Y.Z`, the VS Code extension's
`extensions-vX.Y.Z` and the studio's `studio-vX.Y.Z` tags in the same repository. A bundle
contains every package in the Makefile's `EXTENSIONS`; its version does **not** replace each package's version. When a
package changes, update both its `extension.mh` version and `extVersion` in `src/main.go` (for a
Rust package, `version` in `Cargo.toml`). `release.sh` and CI reject disagreement
(`package_release.py check-versions`).

Each release contains one `<package>.tar.gz` per package, `SHA256SUMS`, and
`release.json`. The JSON records package versions, API versions, hashes, target
platforms, Go and Rust toolchains, and the exact source commit and runtime version tested
against. That runtime is the newest released one (`v*`, stable before beta), not the runtime
source in this repository: compatibility is established with a version users can install. The
release does not imply compatibility with every older runtime speaking the same API version.

The archives include Linux, macOS, and Windows binaries for amd64 and arm64,
with CGO disabled for Go packages; the Rust packages are cross-compiled with
[cargo-zigbuild](https://github.com/rust-cross/cargo-zigbuild) (static musl on
Linux). macOS Intel remains available for existing consumers even
though current runtime releases publish macOS ARM64 only. CI cross-compiles all
six targets and exercises the Linux amd64 binaries of the packages that need no
service; the service packages run against real services only locally
(`make integration`). Cross-compilation alone does not establish native execution
coverage elsewhere.

Releases are published with `--latest=false`, so the repository's "Latest" release stays the
language's. Prerelease tags also set GitHub's prerelease flag. Existing releases are never
overwritten by the workflow; corrections require a new tag.

## Build and test locally

Run from this directory with Go (the version in the module files), Rust
via rustup (pinned by each crate's `rust-toolchain.toml`), `cargo-zigbuild`
for `make release` (`pip install cargo-zigbuild`), Python 3, and Docker
Compose for service integration. You'll need an `mhl` binary — a
[released one](https://github.com/mh-language/mhl-core-runtime/releases), as CI uses, or
`src/mhl-runtime/dist/mhl` from `make build` there:

```sh
make vet test release
python3 -m unittest discover -s scripts -p 'test_*.py'
python3 scripts/package_release.py prepare --runtime /path/to/mhl
make verify-release
```

`make release` creates archives and their checksums. `prepare` additionally
records bundle metadata and regenerates checksums to include `release.json`.
Without `--tag`, the bundle is a local `snapshot`. Build outputs are ignored by
Git and are not release inputs; CI always compiles the selected commit.

### Service integration (Docker, local only)

CI runs no Docker, so a container image or registry change never blocks a merge or
a release. Run the integration
yourself before releasing, after building the bundle as above:

```sh
make integration MHL=/path/to/mhl
```

It starts every service package's `docker-compose.yml`, runs the live-database
tests (`MHL_PG_TEST_DSN`, `MHL_SQL_PG_TEST_DSN`, `MHL_REDIS_TEST_ADDR`), recreates the
volumes so the smoke sees a pristine `initdb/seed.sql`, then runs `make smoke-release`,
and always removes the containers and volumes, even after a failure.

`make smoke-release` serves the archives on an ephemeral loopback HTTP port and runs each
package's smoke script with an archive URL plus SHA-256. It checks installation,
host binary selection, `extension doctor`, and operations through the runtime.
To work on one service package, use its own `make up` / `make down` (or `make smoke`).
The SQLite packages (and `mhl.rag.sqlite-vec`) need no service; run one alone with:

```sh
python3 scripts/package_release.py smoke --runtime /path/to/mhl --extension mhl-store-sqlite
```

`make smoke-hermetic MHL=…` runs just those (and `mhl.a2a` and `mhl.mcp`, whose remote
agents and servers are fakes on 127.0.0.1), which is what CI does. `mhl.mcp`'s smoke also runs
the repo's `sample/features/mcp/stdio_mock_server_*.mh`.

A smoke script exits 77 when the runtime cannot load its package at all: `mhl.a2a` or `mhl.mcp` on a
runtime older than the extension precedence that lets a package replace a built-in (v2.3.0
and before). `package_release.py smoke` prints a skip for a `snapshot` bundle, so CI on
`main` stays green, but fails a `packages-v*` release, whose `release.json` claims the tested
runtime runs every package. Release the runtime first.

## Publish a bundle

The step-by-step for all of the repository's products is
[`docs/RELEASING.md`](../../docs/RELEASING.md). For the packages:

```sh
./release.sh --bump 1.0.0       # CHANGELOG.md: "## Unreleased" → "## 1.0.0 — <today>"
git commit -am "chore(release): packages 1.0.0" && git push
./release.sh 1.0.0 --dry-run    # optional: the checks only
./release.sh 1.0.0              # pushes packages-v1.0.0
```

`release.sh` refuses unless the tree is clean and in sync with `origin/main`, CHANGELOG.md has
the version's section and the tag is new; it runs the release-tooling tests,
`check-versions` and `make vet test`, then pushes the tag. It does not run Docker: run
`make integration` first.

[Packages release](../../.github/workflows/packages-release.yml) resolves the tag to a commit
and calls the same [Packages](../../.github/workflows/packages.yml) workflow used for pushes and
PRs, which downloads the latest `mhl` runtime release to test against. It runs package tests
and vet, cross-compiles, validates archive contents and complete checksums, and smoke-tests
the service-free packages with the packaged binaries. Only validated artifacts from that
workflow run reach the publishing job; the release notes are the version's CHANGELOG.md
section plus the package table from `release.json`.

Manual dispatch accepts an **existing** tag, for example to retry a failed build
before publication. It cannot publish a branch or replace a release.

## Install

Every package installs by id: the runtime lists one `packages-v*` release, and `install`
downloads that release's archive and checks its sha256. A project that declares
`extension mcp` or `extension a2a` needs `mhl.mcp` or `mhl.a2a`, since the runtime has no
client of its own; one that declares `extension data Db from "mhl.data.sqlite"` installs the
id its `from` names. `mhl extension install` with no argument lists the ids your runtime has
(a runtime from before the eight were listed has only `mhl.a2a` and `mhl.mcp`).

```sh
mhl extension install mhl.mcp
mhl extension install mhl.state.postgres
```

The `mhl.*` ids are reserved for these packages. A runtime that enforces the reservation takes
an `mhl.*` package from a URL only as the archive its official list pins. A build of your own,
such as `dist/release/<name>.tar.gz` or a release your runtime does not list, needs
`--allow-unofficial` after the source. A package directory installs with a warning. The lock
marks either as `"unofficial": true`. Each `smoke.sh` passes the flag, and a runtime from
before the reservation ignores it.

For a package your runtime does not list, or another version, choose an extension bundle from the repository's
[`packages-v*` releases](https://github.com/mh-language/mhl-core-runtime/releases?q=packages-v&expanded=true),
copy the package hash from that release's `SHA256SUMS`, and run, replacing
`<bundle-tag>` and `<sha256>`:

```sh
mhl extension install 'https://github.com/mh-language/mhl-core-runtime/releases/download/<bundle-tag>/mhl-store-postgres.tar.gz#sha256=<sha256>' --allow-unofficial
mhl extension doctor
```

The runtime selects and vendors only the host binary. Installing a source-only
Git subdirectory does not build it; use release assets for prebuilt installation.

Bundles `v1.0.0-beta.1` to `v1.0.0-beta.3` were published in `mh-language/mhl-packages`,
where these packages lived between leaving and rejoining the monorepo. That repository is
gone, and their URLs with it. A project whose lock file pins one of them must reinstall the
package from a `packages-v*` release, as above. The rebuilt archive has a different hash, so
the lock file changes. Older bundles were published on this repository's `extensions-vX.Y.Z`
tags, a prefix that now belongs to the VS Code extension.

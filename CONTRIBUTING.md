# Contributing to MHL

Thank you for helping improve the Meta-Harness Language (MHL). Contributions of all sizes are
welcome, including bug reports, feature proposals, documentation improvements, examples, tests,
editor support, and runtime changes.

## Before you start

- Search the existing issues and pull requests before opening a new one.
- For bugs, include a minimal `.mh` example, the behavior you observed, the behavior you expected,
  your operating system, and the output of `mhl version` when available.
- For new language features or changes to existing syntax, open an issue before starting a large
  implementation. Describe the use case, proposed syntax and semantics, alternatives, and any
  compatibility concerns.
- Keep each contribution focused on one problem. Small, self-contained pull requests are easier to
  review and merge.

## Repository layout

- `src/mhl-runtime/` contains the Go implementation of the CLI, parser, interpreter, runtime, LSP,
  and built-in features.
- `sample/` contains executable `.mh` examples under `syntax/` and `features/`. These double as the
  documentation-facing functional test suite (`make functional-test`).
- `tests_e2e/cloud/` contains scenarios that are not `go test`: it exercises `mhl serve mcp`
  across a pod fleet (and `tests_e2e/cloud/k8s/` under a real cluster). Its
  `tests_mcp_pods/` subdirectory has a `run-all.sh` regression runner.
- `src/mhl-vscode/` contains the VS Code extension.
- `src/mhl-studio/` contains mhl studio, the optional desktop IDE (Tauri + React). It is released
  on its own `studio-v*` tags and is not part of the language's release gate.
- `src/mhl-packages/` contains the official extension packages (`mhl.state.*`, `mhl.data.*`),
  one Go module or Cargo crate each. They are released as one bundle on
  `packages-v*` tags, outside the language's release gate. Their CI
  (`.github/workflows/packages.yml`) runs no Docker: run `make integration` there locally for
  the live-database tests and the service packages' smoke.
- `docs/` contains the public site under `docs/site/` (tour, concepts, examples, reference, guides),
  plus design notes (`docs/MHL-*.md`).
- `skills/` contains agent skills that teach models to write `.mh`; check their examples with
  `MHL=src/mhl-runtime/dist/mhl skills/check.sh`.

Each product has its own `release.sh` next to it and its own tag: `src/mhl-runtime/release.sh`
(`vX.Y.Z`), `src/mhl-vscode/release.sh` (`extensions-vX.Y.Z`), `src/mhl-studio/release.sh`
(`studio-vX.Y.Z`) and `src/mhl-packages/release.sh` (`packages-vX.Y.Z`); `docs/RELEASING.md`
has the step-by-step. The installers (`install.sh`, `install.ps1`, `uninstall.*`) stay at the
repository root: their `raw.githubusercontent.com/.../main/...` URLs are published.

A language release turns `CHANGELOG.md`'s `## Unreleased` into the version's section first:
`src/mhl-runtime/release.sh --bump vX.Y.Z`, review, commit and push, then
`src/mhl-runtime/release.sh vX.Y.Z`, which refuses a tag without a `## X.Y.Z` section.

The runtime is divided into four main areas under `src/mhl-runtime/internal/`:

- `lang/` defines the grammar, AST, parser, and static analysis.
- `engine/` evaluates programs and manages pipeline execution.
- `features/` implements capabilities such as agents, memory, MCP, native operations, and traffic
  handling.
- `cli/` handles command-line arguments and dispatches commands to the other packages.

Dependencies should continue to flow from `cli` to `engine`, and from `engine` to `lang` and
`features`. Feature packages must not depend on the interpreter or CLI.

## Development setup

The runtime requires Go 1.25 or later. Clone your fork, then build and test it from the runtime
directory:

```sh
git clone https://github.com/<your-user>/mhl-core-runtime.git
cd mhl-core-runtime/src/mhl-runtime
make build
make test
```

`make build` creates the runtime binary at `src/mhl-runtime/dist/mhl` and copies a binary to
`sample/mhl` for functional tests.

To work on the VS Code extension, install a current Node.js release and run:

```sh
cd src/mhl-vscode
npm install
npm run compile
```

Open `src/mhl-vscode/` in VS Code and press `F5` to launch an Extension Development Host. The extension
uses `mhl lsp`, so build the runtime first and ensure that the `mhl` binary is on your `PATH`, or set
`mhl.serverPath` in VS Code.

## Making changes

Create a branch with a short, descriptive name:

```sh
git switch -c feat/datetime-support
```

Follow these guidelines while implementing your change:

- Use idiomatic Go and run `gofmt` on every changed Go file.
- Keep packages focused and preserve the dependency boundaries described above.
- Add tests beside the code they cover. Table-driven tests are preferred when several parser or
  runtime cases share the same structure.
- Add regression coverage for bug fixes.
- Use descriptive, versioned fixture names when adding files under `src/mhl-runtime/test/fixtures/`.
- Update executable examples when syntax or behavior changes.
- Do not commit generated binaries, credentials, tokens, resolved secrets, local state, or editor
  settings.
- Use environment-backed credential references such as `env("KEY")` in examples. Logs,
  diagnostics, and checkpoints must not expose resolved credentials.

### Language change checklist

A language change may affect more than the parser. Check each of the following areas and update all
that apply:

- grammar, lexer, and AST types in `internal/lang/`;
- evaluation and runtime behavior in `internal/engine/`;
- feature implementation in `internal/features/`;
- lint diagnostics and LSP completion or symbols;
- focused unit and regression tests;
- executable examples under `sample/`;
- the language reference under `docs/site/`;
- VS Code syntax highlighting, when new syntax or keywords are introduced.

Clearly document error behavior, serialization rules, and backward-compatibility implications for
new syntax or runtime values.

## Testing and verification

Run focused tests while developing. For example:

```sh
cd src/mhl-runtime
go test ./internal/lang/parser
go test -run TestName ./...
```

Before opening a pull request, run the same runtime checks used by CI:

```sh
cd src/mhl-runtime
go vet ./...
make build
make test
make functional-test
```

CI (`.github/workflows/ci.yml`) runs exactly those four, in that order, and only on changes under
`src/mhl-runtime/`. Changes to the `tests_e2e/` scenario suites or `docs/` are not CI-gated: run
the affected `tests_e2e/**/run-all.sh` yourself, and report the result in the pull request.

For VS Code extension changes, also run:

```sh
cd src/mhl-vscode
npm run compile
```

Manually verify user-facing editor changes in an Extension Development Host and include screenshots
in the pull request when the visual behavior changes.

## Versioning releases with SemVer

MHL releases follow [Semantic Versioning 2.0.0](https://semver.org/) using the
`MAJOR.MINOR.PATCH` format. Runtime Git tags add a leading `v`, so version `1.4.2` is tagged
`v1.4.2`. Choose the next version from the user-visible compatibility of all changes since the
previous release:

- increment `PATCH` for backward-compatible bug fixes, documentation corrections included in a
  release, and internal changes that do not add or break public behavior: `1.4.2` → `1.4.3`;
- increment `MINOR` for backward-compatible language, CLI, LSP, or runtime functionality, resetting
  patch to zero: `1.4.3` → `1.5.0`;
- increment `MAJOR` for an incompatible public change, resetting minor and patch to zero:
  `1.5.0` → `2.0.0`.

Versions below `1.0.0` denote initial development. Breaking changes are allowed there, but they
must still be called out clearly; increment the minor version for a breaking change to the public
surface (`0.4.3` → `0.5.0`) and the patch version only for compatible fixes (`0.5.0` → `0.5.1`).
Release `1.0.0` when the public language and runtime contract is considered stable.

Use a SemVer pre-release suffix for beta builds. Start at `-beta.1`, increment the numeric
identifier for each replacement candidate, and remove the suffix only when promoting the exact
target line to stable:

```text
1.5.0
  → 1.6.0-beta.1  first beta of the next compatible feature release
  → 1.6.0-beta.2  fixes or refinements found during beta testing
  → 1.6.0-beta.3  another beta candidate, if needed
  → 1.6.0         stable release

1.6.0
  → 2.0.0-beta.1  first beta containing breaking changes
  → 2.0.0-beta.2
  → 2.0.0
```

A beta has lower precedence than its corresponding stable version, so
`1.6.0-beta.2 < 1.6.0`. Do not create `1.6.0-beta.1` after `1.6.0` has already been released;
start a beta for a later version instead, such as `1.6.1-beta.1` or `1.7.0-beta.1`. Published
versions and tags are immutable: never move or reuse a release tag. If a beta needs correction,
publish the next beta number.

Examples of runtime tags are `v1.6.0-beta.1`, `v1.6.0-beta.2`, and `v1.6.0`. The official
extension packages (`src/mhl-packages/`) are versioned and released independently, on
`packages-vX.Y.Z` tags such as `packages-v1.0.0`.

## Commit messages

Use Conventional Commits and keep commits focused. Common examples include:

```text
feat(parser): add datetime literal support
fix(runtime): preserve timezone offsets
test(lint): cover invalid datetime values
docs(reference): document datetime operations
```

Use an imperative, concise subject line. If a change is incompatible, explain the migration path in
the commit body and mark the breaking change according to the Conventional Commits format.

## Pull requests

In your pull request:

- explain the problem and the chosen solution;
- link the relevant issue or specification;
- describe syntax, behavior, and compatibility changes;
- list the verification commands you ran and their results;
- include or update tests and documentation;
- include screenshots for visible VS Code or documentation changes;
- call out follow-up work that is intentionally outside the pull request's scope.

Before requesting review, make sure the branch contains no unrelated changes and that all required
checks pass. Review feedback is part of the collaboration process; keep discussions focused on the
code and update the pull request as needed.

## License

By contributing to this repository, you agree that your contributions will be licensed under the
[MIT License](LICENSE.md).

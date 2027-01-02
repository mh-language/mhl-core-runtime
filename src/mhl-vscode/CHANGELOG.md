# Changelog

## 0.27.7

### Changed

- Bundles the mhl runtime v3.19.0.

## 0.27.6

### Changed

- Bundles the mhl runtime v3.18.0.

## 0.27.5

### Changed

- Bundles the mhl runtime v3.17.1.

## 0.27.4

### Changed

- Bundles the mhl runtime v3.17.0.

### Security

- Updates the bundled `minimatch` to 11.0.31, which fixes a moderate denial-of-service advisory (GHSA-p9q2-3w37-w9wr).

## 0.27.3

### Changed

- Bundles the mhl runtime v3.16.0.

## 0.27.2

### Changed

- Bundles the mhl runtime v3.15.0.

## 0.27.1

### Changed

- Bundles the mhl runtime v3.14.0.

## 0.27.0

### Changed

- Bundles the mhl runtime v3.11.0.

## 0.26.0

### Changed

- Bundles the mhl runtime v3.8.0.

### Security

- Bundles **semver 7.8.6**, pulled in by `vscode-languageclient`. It fixes GHSA-rfgr-cjwv-66j6,
  a regular-expression denial of service when parsing a version range. The extension only
  parses VS Code's own version against a fixed range, never text from documents.

## 0.25.0

### Changed

- Bundles the mhl runtime v3.7.2.

## 0.24.0

### Added

- Highlights `limits` declarations and the `limits <Policy>` header clause.

### Changed

- Bundles the mhl runtime v3.7.0.

## 0.23.0

### Added

- Highlights `eval`, the declaration `mhl eval` runs.

### Changed

- Bundles the mhl runtime v3.4.0.

## 0.22.0

### Changed

- Bundles the mhl runtime v3.3.1.

## 0.21.0

### Changed

- Bundles the mhl runtime v3.3.0. The editor then reports, as an error, a property that an
  installed extension does not declare, and knows `env("KEY", sensitive: false)`.

## 0.20.0

### Changed

- Bundles the mhl runtime v3.2.0. The editor then knows `uuid.is_valid`. It also warns when a
  declaration's `from` names an official package that is not installed, such as
  `from "mhl.data.sqlite"`, and names the `mhl extension install` command that fixes it.

## 0.19.0

### Changed

- Bundles the mhl runtime v3.1.0. The editor then knows the new agent properties `env`,
  `env_remove` and `env_clear`, and the new `zone:`, `on_timeout:` and `sensitive:` arguments.

## 0.18.0

### Changed

- Bundles the mhl runtime v3.0.0. It has no MCP or A2A client of its own, so the editor warns
  on an `extension mcp` or `extension a2a` declaration until the project runs
  `mhl extension install mhl.mcp` (or `mhl.a2a`). Completion for those kinds then comes from
  the installed package.

## 0.17.0

### Added

- Highlights `sensitive` on an `extensible` property (`headers: object sensitive
  ["Authorization"]`), a manifest rule added in mhl runtime v2.4.0. A variable named
  `sensitive` stays plain. mhl studio uses the same grammar.

### Changed

- Bundles the mhl runtime v2.4.0.
- The extension's source moved to `src/mhl-vscode/` in the repository, matching
  `src/mhl-runtime/` and `src/mhl-studio/`; the `repository.directory` field and the README's
  development instructions point there.

## 0.16.0

### Changed

- Bundles the mhl runtime v2.3.0.

### Security

- Bundles **minimatch 11.0.10**, pulled in by `vscode-languageclient`. It fixes
  GHSA-cf2h-pxjq-68xw, GHSA-c859-jr93-m5j4 and GHSA-hqmv-qgp3-jx75: quadratic compile time
  for long wildcard patterns, an `escape()` that matched more or less than its input, and
  a pattern cache that could exhaust memory. The patterns it matches come from the extension
  and from `mhl lsp`, not from documents. The `minimatch` override now starts at `^11.0.8`,
  so a fresh install cannot resolve an affected version.

## 0.15.0

### Changed

- Bundles the mhl runtime v2.2.0.

## 0.14.0

### Changed

- Bundles the mhl runtime v2.1.0.

## 0.13.0

### Added

- `on` in a workflow's `on step_end(step) { ... }` lifecycle hook is highlighted as a
  keyword. Its completion and diagnostics come from the bundled runtime (`mhlRuntime`)
  once it includes it.

## 0.12.0

### Added

- `concurrency` in `spawn xs concurrency 2 = ...` and `collect` in `wait xs collect` are
  highlighted as keywords. Their completion and diagnostics come from the bundled runtime
  (`mhlRuntime`) once it includes them.

## 0.11.0

### Added

- `base.` in `base.name`, the base fragment's state of a `partial` workflow, is highlighted
  as a keyword, including `base.{f} = ...` destructuring. It is contextual: a variable
  named `base` stays a name.
- `self.` and `base.` are highlighted inside a `"${...}"` interpolation too, as outside
  strings. Its completion,
  hover and go-to-definition come from the bundled runtime (`mhlRuntime`) once it includes
  `base.`.

## 0.10.0

### Added

- `.mhl` files open as mhl too — highlighting, diagnostics, completion and navigation —
  as an alias of `.mh`. Cross-file navigation into a `.mhl` sibling needs a bundled
  runtime (`mhlRuntime`) that includes the alias.

## 0.9.0

### Added

- Syntax highlighting for a fragment's stage — `partial workflow Story stage Build {`:
  `stage` as a declaration keyword and the stage's name as a label, like a `goto` target.
  Only in that form — `stage` used as a name (`input stage`, `step.stage`) stays a plain
  identifier.

## 0.8.0

### Added

- The extension bundles the `mhl` CLI (v1.11.1) on `linux-x64`, `linux-arm64`,
  `alpine-x64`, `alpine-arm64`, `darwin-x64`, `darwin-arm64`, `win32-x64` and
  `win32-arm64`, so diagnostics, completion and navigation work without installing
  it. It is also appended to `PATH` in integrated terminals. Other platforms get a
  universal package that uses `mhl` on `PATH`, as before.

### Changed

- `mhl.serverPath` defaults to empty, meaning the bundled CLI, else `mhl` on `PATH`.
  Set it to `mhl` to keep using an installed CLI instead of the bundled one.

### Fixed

- `entry` is highlighted as a keyword in a workflow's starting route
  (`entry route Choose(model: AgentModel) { ... }`), not only before `step`.

## 0.7.2

### Added

- Highlighting for the `merge` keyword, which ends a `parallel` group with an explicit
  join (`merge (branches) { ... }`), new in mhl v1.11.0.

Completion, diagnostics and running a `merge` block come from `mhl lsp` and the
runtime, so they need mhl v1.11.0 or later rather than this extension version.

### Changed

- The extension's source moved to `src/vscode-mhl/` in the repository; the
  `repository.directory` field and the README's development instructions point there.

## 0.7.1

### Added

- Highlighting for the `...` spread operator in array literals
  (`["--model", model, ...extra]`), new in mhl v1.9.0.

Signature help and completion for agent `input`s, and the diagnostics for spread
and inputs, come from `mhl lsp`, so they need mhl v1.9.0 or later rather than this
extension version.

## 0.7.0

First release on the Visual Studio Marketplace.

### Added

- Limited support for Restricted Mode: the language server keeps working, but an
  untrusted workspace can no longer choose which `mhl` binary runs.
- The server restarts automatically when a folder is trusted.
- An **Install mhl** button on the error shown when the language server can't start.

### Fixed

- **MHL: Restart Language Server** now works after a failed start, so installing
  `mhl` no longer requires reloading the window.

### Changed

- The startup error and the README now explain how to install the `mhl` CLI instead
  of how to build it from source.

## 0.6.9 and earlier

Published on the Open VSX Registry only. See the
[repository history](https://github.com/mh-language/mhl-core-runtime/commits/main/vscode-mhl).

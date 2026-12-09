<p align="center">
  <img src="docs/site/assets/mhl-logo.png" alt="mhl logo" width="160">
</p>

# Meta-Harness Language (mhl)

**mhl** is a declarative language for describing AI agent pipelines: agents, tools, memory, MCP servers, prompts, and the pipelines that wire them together. **[Run your first MHL workflow](https://mh-language.github.io/mhl-core-runtime/tour.html)**.

## Install

The install scripts download the `mhl` binary and, if VS Code is installed, the `mhl-language`
extension, both from the latest [GitHub Release](https://github.com/mh-language/mhl-core-runtime/releases).
The [download page](https://mh-language.github.io/mhl-core-runtime/download.html) picks the right
file for your system: mhl studio, the CLI and the VS Code extension.

**macOS / Linux:**

```bash
curl -fsSL https://raw.githubusercontent.com/mh-language/mhl-core-runtime/main/install.sh | sh
```

**Windows (PowerShell):**

```powershell
irm https://raw.githubusercontent.com/mh-language/mhl-core-runtime/main/install.ps1 | iex
```

This installs `mhl` to `~/.mhl/bin` (`%LOCALAPPDATA%\mhl\bin` on Windows) and adds it to your
PATH. Supported platforms today: `linux-amd64`, `linux-arm64`, `darwin-arm64` (Apple Silicon),
`windows-amd64`, `windows-arm64`. Intel Mac (`darwin-amd64`) has no published binary.

### Install a specific version (alpha / beta)

By default the scripts install the newest **stable** release and skip prereleases. To install a
specific tag — an alpha or beta included, such as `1.5.0-alpha.5` — set `MHL_VERSION` (with or
without the leading `v`):

```bash
curl -fsSL https://raw.githubusercontent.com/mh-language/mhl-core-runtime/main/install.sh | MHL_VERSION=1.10.1 sh
```

```powershell
$env:MHL_VERSION = "1.10.1"
irm https://raw.githubusercontent.com/mh-language/mhl-core-runtime/main/install.ps1 | iex
```

On macOS/Linux the variable must be set on the `sh` side of the pipe, as above. Run the installer
again without `MHL_VERSION` to go back to the latest stable release. `MHL_INSTALL_DIR` changes
where the binary is placed.

### Uninstall

The uninstall scripts remove the runtime, the installer-managed PATH entry, and the MHL VS Code
extension. They preserve user-wide extensions and project-local `.mhl` state by default.

**macOS / Linux:**

```bash
curl -fsSL https://raw.githubusercontent.com/mh-language/mhl-core-runtime/main/uninstall.sh | sh
```

**Windows (PowerShell):**

```powershell
irm https://raw.githubusercontent.com/mh-language/mhl-core-runtime/main/uninstall.ps1 | iex
```

For a full user-wide cleanup on macOS/Linux, run:

```bash
curl -fsSL https://raw.githubusercontent.com/mh-language/mhl-core-runtime/main/uninstall.sh | sh -s -- --purge
```

On Windows, download the PowerShell script and run `./uninstall.ps1 -Purge`. Purge removes
`~/.mhl` (and `%LOCALAPPDATA%\mhl` on Windows), including user-wide extensions; it never removes
project-local `.mhl` directories. Pass `--keep-vscode` / `-KeepVSCode` to keep the editor extension.

### Manual install

Download a binary and/or the `.vsix` directly from the
[Releases page](https://github.com/mh-language/mhl-core-runtime/releases), or build from source:

```bash
# runtime
(cd src/mhl-runtime && make build)   # outputs dist/mhl
# without make:
(cd src/mhl-runtime && ./build.sh build)

# VS Code extension
cd src/mhl-vscode && npm install && npx @vscode/vsce package   # outputs mhl-language-<version>.vsix
```

Then install the `.vsix` in VS Code via **Extensions → ⋯ → Install from VSIX...**, or run
`src/mhl-vscode/install.sh`, which builds and installs it in one step.

## Documentation

The v1.4 language profile is in release-candidate stabilization.

Take the **[language tour](https://mh-language.github.io/mhl-core-runtime/tour.html)**, read the **[concepts](https://mh-language.github.io/mhl-core-runtime/concepts.html)**, or open the **[full language reference](https://mh-language.github.io/mhl-core-runtime/Docs-Reference.dc.html)**.


## Examples

`sample/` has worked, self-verifying `.mh` examples for every language
feature — run any of them directly with `mhl test <file>`:

- [`sample/syntax/`](sample/syntax/README.md) — the expression and statement language itself
  (arithmetic, arrays, objects, strings, conditionals, loops)
- [`sample/features/`](sample/features/README.md) — the higher-level declarations a pipeline
  is built from (`agent`, `memory`, `prompt`) and how a `pipeline` wires them together

## Repository layout

- [`src/mhl-runtime/`](src/mhl-runtime) — the Go implementation of the `mhl` CLI (parser,
  interpreter, runtime, LSP)
- [`src/mhl-vscode/`](src/mhl-vscode) — the VS Code extension (syntax highlighting, diagnostics,
  completion), a thin wrapper around `mhl lsp`
- [`src/mhl-studio/`](src/mhl-studio) — mhl studio, the optional desktop IDE: a workflow diagram
  kept in sync with the `.mh` code, with live runs
- [`src/mhl-packages/`](src/mhl-packages) — the official extension packages (state and data
  backends), installed with `mhl extension install`
- [`docs/site/`](docs/site) — the public site (tour, concepts, examples, guides and the canonical
  language reference), deployed to GitHub Pages
- [`skills/`](skills) — agent skills that teach models to write `.mh`
- [`sample/`](sample) — worked `.mh` examples, doubling as the docs-facing test suite
- [`tests_e2e/cloud/`](tests_e2e/cloud) — scenarios that aren't `go test`, exercising
  `mhl serve mcp` across a pod fleet

## Official extensions

The official external extensions used by MHL (`mhl-cache-redis`, `mhl-sql-postgres`,
`mhl-sql-sqlite`, `mhl-store-postgres`, `mhl-store-redis`, `mhl-store-sqlite`) live in [`src/mhl-packages/`](src/mhl-packages). They are released as one
bundle on this repository's
[`packages-vX.Y.Z` releases](https://github.com/mh-language/mhl-core-runtime/releases?q=packages-v&expanded=true),
independent of the language. Their CI is not part of the language's release gate and runs no
Docker: the service-backed integration is a local `make integration`. See
[its README](src/mhl-packages/README.md) for building, releasing and `mhl extension install`
usage.

`mhl.a2a` and `mhl.mcp` are the A2A and MCP clients. The runtime has no client of its own, so
a project that declares `extension mcp` or `extension a2a` installs the package once:
`mhl extension install mhl.mcp` installs the version this runtime lists, checked by sha256. The bundles once published in `mh-language/mhl-packages` are gone with that
repository: reinstall from a `packages-v*` release.

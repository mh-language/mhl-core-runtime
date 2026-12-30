<p align="center">
  <img src="docs/site/assets/mhl-logo.png" alt="mhl logo" width="160">
</p>

# Meta-Harness Language (mhl)

**mhl** is a declarative language for describing AI agent pipelines: agents, tools, memory, MCP servers, prompts, and the pipelines that wire them together. **[Run your first MHL workflow](https://mh-language.github.io/mhl-core-runtime/tour.html)**, or **[deploy workflows with Docker or Kubernetes](#deploy-with-the-container-image)**.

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

## Deploy with the container image

`ghcr.io/mh-language/mhl` serves a directory of `.mh` workflows to AI clients, as MCP tools
(port 8711) or A2A skills (port 8710). It runs on linux/amd64 and linux/arm64, unprivileged.

| Tag | Content |
| --- | --- |
| `X.Y.Z` | The runtime of that release, from 3.17.0 on. Use it in production, not `latest`. |
| `X.Y.Z-full` | The runtime and every official extension package. |
| `X.Y`, `X`, `latest` | The newest stable release each one covers; also with `-full`. |

Put your workflows in `./workflows`. To try it, save this as `workflows/hello.mh`:

```text
/// Greet someone.
workflow Hello {
    input name: string = "world"
    var greeting = ""
    step Greet {
        greeting = "hello, ${name}"
    }
}
```

Clients send a token of your choice as `Authorization: Bearer <token>`:

```bash
export MHL_SERVE_TOKEN=$(openssl rand -hex 32)
```

### Docker

```bash
# MCP, at http://127.0.0.1:8711/mcp
docker run --rm -p 127.0.0.1:8711:8711 -e MHL_SERVE_TOKEN \
  -v "$PWD/workflows:/workflows:ro" \
  ghcr.io/mh-language/mhl:3.17.1

# A2A, at http://127.0.0.1:8710/
docker run --rm -p 127.0.0.1:8710:8710 -e MHL_SERVE_TOKEN \
  -e MHL_SERVE_PUBLIC_URL=http://127.0.0.1:8710/ \
  -v "$PWD/workflows:/workflows:ro" \
  ghcr.io/mh-language/mhl:3.17.1 serve a2a --addr 0.0.0.0:8710 /workflows
```

### Kubernetes

The workflows go in a ConfigMap and the token in a Secret.
[`kubernetes.yaml`](deploy/container/kubernetes.yaml) runs MCP and A2A, each with its own
Deployment and Service:

```bash
kubectl create configmap mhl-workflows --from-file=workflows/ --dry-run=client -o yaml | kubectl apply -f -
kubectl create secret generic mhl --from-literal=token="$MHL_SERVE_TOKEN"
kubectl apply -f https://raw.githubusercontent.com/mh-language/mhl-core-runtime/main/deploy/container/kubernetes.yaml
kubectl rollout status deployment/mhl-mcp
```

Inside the cluster the servers are `http://mhl-mcp:8711/mcp` and `http://mhl-a2a:8710/`. To
reach MCP from your machine, run `kubectl port-forward service/mhl-mcp 8711:8711`.

After changing a workflow, run the first command again, then
`kubectl rollout restart deployment/mhl-mcp deployment/mhl-a2a`: the server reads the files when
it starts.

### Check that it works

```bash
curl -sS http://127.0.0.1:8711/mcp \
  -H "Authorization: Bearer $MHL_SERVE_TOKEN" -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{
    "name":"Hello","arguments":{"name":"container"},
    "_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",
             "io.modelcontextprotocol/clientCapabilities":{}}}}'
```

### Configure

| Setting | Use |
| --- | --- |
| `MHL_SERVE_TOKEN` | The token clients must send. |
| `MHL_SERVE_PUBLIC_URL` | A2A only: the address its Agent Card gives to clients. |
| `MHL_SERVE_DRAIN_TIMEOUT` | How long running work may take to finish on shutdown, e.g. `30s`. Unset, it is stopped at once. On Kubernetes, keep the pod's `terminationGracePeriodSeconds` above it. |
| any variable your workflows read with `env("NAME")` | Pass it with `-e`, or from a Secret. |
| `/workflows` | The served `.mh` files, read-only. |
| `/state` | MCP sessions and run checkpoints. Mount a volume to keep them across restarts. |
| `/work` | The working directory, where relative paths land. |

The image holds no agent CLI (`claude`, `codex`): to add one, build your own image `FROM` it.
The [container README](deploy/container/README.md) shows how, along with a Docker Compose recipe
that limits the network. The
[serving guide](https://mh-language.github.io/mhl-core-runtime/Docs-Servers.dc.html) covers
clients, authentication and replicas.

## More ways to install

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
- [`src/mhl-packages/`](src/mhl-packages) — the official extension packages (protocol
  clients, model engines, state and data backends), installed with `mhl extension install`
- [`docs/site/`](docs/site) — the public site (tour, concepts, examples, guides and the canonical
  language reference), deployed to GitHub Pages
- [`deploy/container/`](deploy/container) — the container image's Dockerfile, and a Docker
  Compose recipe that also limits the network
- [`skills/`](skills) — agent skills that teach models to write `.mh`
- [`sample/`](sample) — worked `.mh` examples, doubling as the docs-facing test suite
- [`tests_e2e/cloud/`](tests_e2e/cloud) — scenarios that aren't `go test`, exercising
  `mhl serve mcp` across a pod fleet

## Official extensions

The runtime reaches protocols, models, databases and mail through separate packages: MCP and
A2A clients, model engines (Anthropic, Google, OpenAI), PostgreSQL, Redis and SQLite, vector
search, OpenTelemetry and SMTP. Install one by its id:

```bash
mhl extension install mhl.mcp
```

This installs the version the runtime lists, checked by sha256. The packages live in
[`src/mhl-packages/`](src/mhl-packages) and are released together on this repository's
[`packages-vX.Y.Z` releases](https://github.com/mh-language/mhl-core-runtime/releases?q=packages-v&expanded=true),
independently of the language. [Their README](src/mhl-packages/README.md) lists every package
and covers building and releasing them.

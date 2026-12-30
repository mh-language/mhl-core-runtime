# mhl serve in a container

A Docker Compose recipe that runs `mhl serve mcp --http` without privileges,
with one writable work volume, and with network access limited to an
allowlist of hosts.

It isolates the server as a whole. Everything a served workflow runs (agents,
`cmd.exec`, extensions) shares the container's limits. It does not isolate
one call from another.

To isolate one call, an agent or `cmd.exec` takes `sandbox: { image: ... }`, a
container of its own per call. That needs Docker or Podman beside mhl, which this
recipe does not have. Do not mount the Docker socket into it for that: the socket
controls the host's Docker, which is root on the host.

## Published image

Since 3.17.0, each release of the language publishes this
directory's [Dockerfile](Dockerfile) for linux/amd64 and linux/arm64:

| Tag | Content |
| --- | --- |
| `ghcr.io/mh-language/mhl:X.Y.Z` | The runtime. |
| `ghcr.io/mh-language/mhl:X.Y.Z-full` | The runtime and every official extension package. |

`X.Y`, `X` and `latest` (with `-full` too) follow the newest stable release. A
release can be rebuilt on a patched Debian base, which replaces its tag: pin a
digest where that matters. The image holds no agent CLI; add one as shown
[below](#add-agents-and-extensions). Check where an image came from with:

```sh
gh attestation verify oci://ghcr.io/mh-language/mhl:X.Y.Z --repo mh-language/mhl-core-runtime
```

It serves MCP on 8711 by default, and A2A on 8710 with another command:

```sh
docker run --rm -p 127.0.0.1:8711:8711 -e MHL_SERVE_TOKEN -v "$PWD/workflows:/workflows:ro" \
  ghcr.io/mh-language/mhl:X.Y.Z
docker run --rm -p 127.0.0.1:8710:8710 -e MHL_SERVE_TOKEN -v "$PWD/workflows:/workflows:ro" \
  -e MHL_SERVE_PUBLIC_URL=http://127.0.0.1:8710/ \
  ghcr.io/mh-language/mhl:X.Y.Z serve a2a --addr 0.0.0.0:8710 /workflows
```

To ship workflows inside an image of your own:

```dockerfile
FROM ghcr.io/mh-language/mhl:X.Y.Z-full
COPY workflows/ /workflows/
```

The compose recipe below builds its own image, and adds the network limits.

## Start

```sh
cp .env.example .env
# set MHL_SERVE_TOKEN in .env, e.g. to the output of: openssl rand -hex 32
docker compose up -d --build
```

This serves the `.mh` files in [workflows/](workflows/) on
`127.0.0.1:8711`. Point `MHL_WORKFLOWS` in `.env` at your own directory.

```sh
set -a; . ./.env; set +a
curl -fsS http://127.0.0.1:8711/mcp \
  -H "Authorization: Bearer $MHL_SERVE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{
    "name":"Hello","arguments":{"name":"container"},
    "_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",
             "io.modelcontextprotocol/clientCapabilities":{}}
  }}'
```

## What it enforces

| Setting | Effect |
| --- | --- |
| `user: 65532:65532` | mhl and everything it starts run as an unprivileged user. |
| `cap_drop: [ALL]`, `no-new-privileges` | No Linux capabilities, and no way to gain any through a setuid binary. |
| `read_only: true` | The image, including `/usr/local/bin/mhl`, cannot be changed. |
| `/workflows` mounted `:ro` | A workflow cannot rewrite itself or its neighbours. |
| `pids_limit`, `mem_limit`, `cpus` | A runaway agent cannot exhaust the host. Set `MHL_MEMORY` and `MHL_CPUS` in `.env`. |
| `sandbox` network, `internal: true` | No default route and no external DNS. The only exits are `egress` and `ingress`. |
| `egress` (tinyproxy) | Relays requests to the hosts in [egress-allow.txt](egress-allow.txt) and refuses the rest with 403. HTTPS is allowed to port 443 only. |
| `ingress` (socat) | Forwards the published port to mhl. Published on loopback by default (`MHL_PUBLISH`). |
| tini as PID 1 | Reaps processes that agents leave behind and passes SIGTERM to mhl, which drains in-flight runs for up to 30s. |

Docker's default seccomp profile stays on, as does its AppArmor profile on
hosts that have AppArmor.

## Files

| Path | Mount | Use |
| --- | --- | --- |
| `/workflows` | your directory, read-only | The served `.mh` files. |
| `/work` | volume `work` | The working directory. Relative paths in `memory`, `fs.*` and `cmd.exec` land here, and agents start here unless they set `cwd`. |
| `/state` | volume `state` | `--state-dir`: sessions and run checkpoints, so paused runs survive a restart. |
| `/tmp` | tmpfs, 256 MB | Scratch space. |
| `/home/mhl` | tmpfs, 64 MB | `HOME`. Configuration an agent CLI writes there is lost on restart: pass credentials through the environment. |

## Network

Every request out goes through `egress`. mhl's `http.*` ops, the `ollama/*`
engine and the official `mhl.mcp` and `mhl.a2a` packages read `HTTP_PROXY` and
`HTTPS_PROXY`, which compose.yaml sets. So do most agent CLIs. A program that
ignores them cannot connect at all.

To allow a host, add it to [egress-allow.txt](egress-allow.txt) and run
`docker compose restart egress`. Lines are host names or shell patterns:
`*.example.com` matches subdomains, not `example.com` itself. The list starts
empty, so nothing is reachable until you add the model APIs your agents call.

The proxy filters by host name. It cannot see a URL's path inside HTTPS, so
allowing a host allows all of it.

## Add agents and extensions

Set these in `.env` and run `docker compose up -d --build`:

- `MHL_APT_PACKAGES`: Debian packages, such as `git` or `nodejs npm`.
- `MHL_EXTENSIONS`: official packages such as `mhl.mcp`, or `all`, at the versions the
  runtime's official list pins. They go into the bundle next to the binary,
  where `mhl` finds them without an `.mhl` directory.

For anything else, such as an agent CLI from npm, build on the image after
the first `docker compose build`:

```dockerfile
FROM mhl-sandbox:3.3.1
USER root
RUN apt-get update \
 && apt-get install -y --no-install-recommends nodejs npm \
 && npm install -g <agent-cli> \
 && rm -rf /var/lib/apt/lists/*
USER 65532:65532
```

Build it with `docker build -t my-mhl .` and point the `mhl` service at it in
a `compose.override.yaml` (git-ignored here), which compose reads on its own:

```yaml
services:
  mhl:
    image: my-mhl
    build: !reset null
```

## Clients that start the server themselves

An MCP client that launches its servers over stdio can run the image with no
network at all. Workflows then reach nothing outside the container, model APIs
included:

```json
{
  "mcpServers": {
    "mhl-workflows": {
      "command": "docker",
      "args": ["run", "-i", "--rm", "--network", "none", "--read-only",
               "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true",
               "--tmpfs", "/tmp", "--tmpfs", "/work:uid=65532,gid=65532",
               "--tmpfs", "/home/mhl:uid=65532,gid=65532",
               "-v", "/absolute/path/to/workflows:/workflows:ro",
               "mhl-sandbox:3.3.1", "serve", "mcp", "/workflows"]
    }
  }
}
```

## Kubernetes

[kubernetes.yaml](kubernetes.yaml) deploys the published image, MCP and A2A, with the settings
below except the `NetworkPolicy`. It needs a ConfigMap with the workflows and a Secret with the
token:

```sh
kubectl create configmap mhl-workflows --from-file=workflows/ --dry-run=client -o yaml | kubectl apply -f -
kubectl create secret generic mhl --from-literal=token="$(openssl rand -hex 32)"
kubectl apply -f kubernetes.yaml
```

After changing a workflow, run the first command again, then
`kubectl rollout restart deployment/mhl-mcp deployment/mhl-a2a`.

The same settings map to a pod's `securityContext` (`runAsNonRoot`,
`readOnlyRootFilesystem`, `allowPrivilegeEscalation: false`,
`capabilities.drop: [ALL]`, `seccompProfile: RuntimeDefault`), `emptyDir`
volumes for `/tmp`, `/home/mhl` and `/work`, a volume for `/state`, and a
`NetworkPolicy` whose only egress rule is to the proxy. Set `fsGroup: 65532` so
mhl can write to the volumes. A ConfigMap of `.mh` files can be mounted at
`/workflows`. Probe `/healthz` and `/readyz`, and keep
`terminationGracePeriodSeconds` above `MHL_SERVE_DRAIN_TIMEOUT`. Run MCP and A2A
as separate Deployments, A2A with one replica: its tasks live in memory.

## Check it

```sh
./check.sh            # the release named in .env.example
./check.sh --local    # a linux build of ../../src/mhl-runtime
```

It starts a separate compose project with two stand-in hosts for the internet
and checks each row of the tables above: user, capabilities, read-only paths,
routes, DNS, the allowlist, the token, and a clean stop. It needs Docker,
curl, python3, and network access to pull images. It is not part of CI.

CI runs `./smoke.sh <image>` instead (`.github/workflows/container.yml`), on a
change to this directory and on every image before it is published: MCP and A2A
served from a ConfigMap-like mount, read-only and unprivileged, and a clean drain.

## Limits

- One container is one trust zone. Two workflows served together can read
  each other's files in `/work` and reach the same hosts.
- The permissions an extension declares in its manifest (`network`,
  `filesystem`, `subprocess`) are still not enforced. The container bounds
  what an extension can do, not the manifest.
- Running each agent call in its own container is a later step.

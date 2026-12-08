#!/usr/bin/env bash
# Checks that compose.yaml confines `mhl serve` the way README.md says: no
# root, no capabilities, a read-only root and workflow dir, writable /work and
# /state, no route out but the egress proxy, and the proxy's allowlist
# enforced. Builds and starts its own compose project (mhl-sandbox-check),
# with two stand-in hosts for the internet, and removes it on exit.
#
#   ./check.sh            # the release named in .env.example (or MHL_VERSION)
#   ./check.sh --local    # a linux build of ../../src/mhl-runtime instead
#
# Needs Docker with compose, curl and python3. Local only: CI runs no Docker.
set -euo pipefail
cd "$(dirname "$0")"

local_build=0
case "${1:-}" in
  --local) local_build=1 ;;
  "") ;;
  *) echo "usage: $0 [--local]" >&2; exit 2 ;;
esac

project=mhl-sandbox-check
work=$(mktemp -d)
failures=0

pass() { printf '  ok    %s\n' "$1"; }
fail() { printf '  FAIL  %s\n' "$1"; failures=$((failures + 1)); }
expect() { # expect <description> <want> <got>
  if [ "$2" = "$3" ]; then pass "$1"; else fail "$1 (want $2, got $3)"; fi
}

port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
token=$(python3 -c 'import secrets; print(secrets.token_hex(16))')

files=(-f compose.yaml -f test/compose.yaml)
{
  echo "MHL_VERSION=${MHL_VERSION:-$(sed -n 's/^MHL_VERSION=//p' .env.example)}"
  echo "MHL_SERVE_TOKEN=$token"
  echo "MHL_EXTENSIONS=mhl.mcp"
  echo "MHL_APT_PACKAGES=git"
  echo "MHL_WORKFLOWS=./test/workflows"
  echo "MHL_PUBLISH=127.0.0.1:$port"
} > "$work/env"

if [ "$local_build" = 1 ]; then
  arch=$(docker version --format '{{.Server.Arch}}')
  echo "building mhl for linux/$arch from ../../src/mhl-runtime"
  (cd ../../src/mhl-runtime && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" \
    go build -trimpath -ldflags "-s -w -X github.com/mh-language/mhl-core-runtime/internal/cli.Version=$(git describe --tags --match 'v[0-9]*.[0-9]*.[0-9]*' --always --dirty)" \
    -o "$work/bin/mhl" ./cmd/mhl)
  echo "MHL_LOCAL_BIN=$work/bin" >> "$work/env"
  files+=(-f test/compose.local.yaml)
fi

compose() { docker compose -p "$project" --env-file "$work/env" "${files[@]}" "$@"; }
cleanup() {
  compose down -v -t 1 >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

echo "starting $project"
compose up -d --build --quiet-pull >"$work/up.log" 2>&1 || { cat "$work/up.log"; exit 1; }

mcp() { # mcp <json> [token]
  curl -sS -o "$work/body" -w '%{http_code}' "http://127.0.0.1:$port/mcp" \
    -H 'Content-Type: application/json' -H "Authorization: Bearer ${2:-$token}" -d "$1"
}
ready=0
for _ in $(seq 1 60); do
  if [ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port/readyz" || true)" = 200 ]; then ready=1; break; fi
  sleep 1
done
[ "$ready" = 1 ] || { compose logs mhl; echo "mhl never became ready" >&2; exit 1; }

in_mhl() { compose exec -T mhl sh -c "$1"; }
echo "process ($(in_mhl 'mhl version'))"
expect "runs as uid 65532" 65532 "$(in_mhl 'id -u')"
expect "no effective capabilities" 0000000000000000 "$(in_mhl "awk '/^CapEff/ {print \$2}' /proc/self/status")"
expect "no_new_privs set" 1 "$(in_mhl "awk '/^NoNewPrivs/ {print \$2}' /proc/self/status")"
expect "tini is PID 1" tini "$(in_mhl 'cat /proc/1/comm')"
expect "the official package is bundled" 1 "$(in_mhl 'mhl extension list' | grep -c '^mhl.mcp .*bundled.*ok')"
expect "the extra Debian package is installed" yes "$(in_mhl 'git --version >/dev/null && echo yes || echo no')"

echo "filesystem"
for path in / /usr/local/bin /workflows; do
  expect "$path is read-only" refused "$(in_mhl "touch $path/.probe 2>/dev/null && echo written || echo refused")"
done
for path in /work /state /tmp /home/mhl; do
  expect "$path is writable" written "$(in_mhl "touch $path/.probe 2>/dev/null && echo written || echo refused")"
done

echo "network"
expect "no default route" 0 "$(in_mhl "awk 'NR > 1 && \$2 == \"00000000\"' /proc/net/route | wc -l")"
# Offline, this passes either way; the route check above does not.
direct=$(compose exec -T -e NO_PROXY='*' -e no_proxy='*' mhl mhl run /workflows/fetch.mh --input url=http://1.1.1.1/ 2>&1 && echo reached || echo blocked)
expect "a public address is unreachable without the proxy" blocked "$(tail -n1 <<<"$direct")"
expect "no external DNS" failed "$(in_mhl 'getent hosts example.com >/dev/null && echo resolved || echo failed')"
expect "the proxy relays an allowed host" 0 "$(compose exec -T mhl mhl run /workflows/fetch.mh --input url=http://allowed:8000/ >/dev/null 2>&1; echo $?)"

echo "served workflow, through ingress"
expect "a request without the token is refused" 401 "$(mcp '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' wrong-token)"
code=$(mcp '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"Probe","arguments":{},
  "_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}')
expect "tools/call Probe answers" 200 "$code"
field() { python3 -c 'import json,sys; r=json.load(open(sys.argv[1]))["result"]; print(json.dumps(r["structuredContent"].get(sys.argv[2])) if not r.get("isError") else "error: "+r["content"][0]["text"])' "$work/body" "$1"; }
expect "the workflow runs as uid 65532" '"65532"' "$(field uid)"
expect "the workflow cannot write the root" 1 "$(field root_write)"
expect "the workflow cannot write its own directory" 1 "$(field workflows_write)"
expect "the workflow writes under /work" true "$(field work_write)"
expect "an allowed host answers" 200 "$(field allowed)"
expect "a wildcard-allowed host answers" 200 "$(field wildcard)"
expect "any other host is refused by the proxy" 403 "$(field denied)"
expect "the write landed on the work volume" ok "$(in_mhl 'cat /work/probe/out.txt')"

echo "shutdown"
compose stop -t 30 mhl >/dev/null 2>&1
expect "SIGTERM stops mhl cleanly" 0 "$(docker inspect -f '{{.State.ExitCode}}' "$(compose ps -aq mhl)")"

if [ "$failures" -ne 0 ]; then
  echo "$failures check(s) failed"
  compose logs --no-color mhl egress | tail -40
  exit 1
fi
echo "all checks passed"

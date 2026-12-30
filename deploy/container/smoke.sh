#!/usr/bin/env bash
# Runs a built image the way a Kubernetes pod would (read-only root, no
# capabilities, workflows mounted like a ConfigMap) and checks that it serves
# MCP and A2A and drains on SIGTERM. The publishing workflow runs it on every
# image before pushing; check.sh covers compose.yaml's isolation instead.
#
#   ./smoke.sh <image> [--platform linux/arm64] [--version X.Y.Z] [--extensions N]
#
# Needs Docker, curl and python3.
set -euo pipefail

image=${1:?usage: smoke.sh <image> [--platform p] [--version v] [--extensions n]}
shift
platform=() version="" extensions=0
while [ $# -gt 0 ]; do
  case "$1" in
    --platform) platform=(--platform "$2") ;;
    --version) version=$2 ;;
    --extensions) extensions=$2 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
  shift 2
done

work=$(mktemp -d)
token=$(python3 -c 'import secrets; print(secrets.token_hex(16))')
containers=()
failures=0
cleanup() {
  [ ${#containers[@]} -eq 0 ] || docker rm -f "${containers[@]}" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
expect() { # expect <description> <want> <got>
  if [ "$2" = "$3" ]; then printf '  ok    %s\n' "$1"
  else printf '  FAIL  %s (want %s, got %s)\n' "$1" "$2" "$3"; failures=$((failures + 1)); fi
}

# The layout the kubelet writes for a ConfigMap volume.
data=..2026_01_01_00_00_00.1
mkdir -p "$work/workflows/$data"
cat > "$work/workflows/$data/smoke.mh" <<'MH'
workflow Smoke {
  input secs: string
  var uid = ""
  step Run {
    cmd.exec("sleep ${secs}")
    uid = cmd.exec("id -u").stdout.trim()
    log("smoke finished")
  }
  output: { uid: uid }
}
MH
ln -s "$data" "$work/workflows/..data"
ln -s ..data/smoke.mh "$work/workflows/smoke.mh"
chmod -R a+rX "$work"

# shellcheck disable=SC2054 # the commas are --tmpfs options
pod=(${platform[@]+"${platform[@]}"} --read-only --cap-drop ALL --security-opt no-new-privileges:true
  --tmpfs /tmp --tmpfs /work:uid=65532,gid=65532 --tmpfs /state:uid=65532,gid=65532
  --tmpfs /home/mhl:uid=65532,gid=65532 -v "$work/workflows:/workflows:ro")

serve() { # serve <container port> [docker args...] -- [mhl args...]; sets $id and $url
  local port=$1 args=(); shift
  while [ "$1" != -- ]; do args+=("$1"); shift; done; shift
  id=$(docker run -d "${pod[@]}" -p "127.0.0.1::$port" -e MHL_SERVE_TOKEN="$token" \
    -e MHL_SERVE_DRAIN_TIMEOUT=40s ${args[@]+"${args[@]}"} "$image" "$@")
  containers+=("$id")
  url="http://$(docker port "$id" "$port/tcp" | head -n1)"
  for _ in $(seq 1 60); do
    [ "$(status "$url/readyz")" = 200 ] && return
    sleep 0.5
  done
  echo "the server on port $port never became ready:" >&2
  docker logs "$id" >&2
  exit 1
}
status() { curl -s -o /dev/null -w '%{http_code}' "$1" || true; }
rpc() { # rpc <url> <json>
  curl -sS "$1" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' -d "$2"
}
json() { python3 -c 'import json,sys
v = json.load(sys.stdin)
for k in sys.argv[1].split("."): v = v[int(k) if k.isdigit() else k]
print(v)' "$1" 2>/dev/null || echo "no $1"; }
stop() { # stop <id>: SIGTERM, then the exit code
  docker stop -t 60 "$1" >/dev/null
  docker inspect -f '{{.State.ExitCode}}' "$1"
}

echo "$image ${platform[*]-}"
if [ -n "$version" ]; then
  expect "version" "mhl $version" "$(docker run --rm "${pod[@]}" "$image" version)"
fi
if [ "$extensions" -gt 0 ]; then
  list=$(docker run --rm "${pod[@]}" "$image" extension list)
  expect "bundled packages that verify" "$extensions" "$(grep -c 'bundled.*ok' <<<"$list" || true)"
fi

echo "MCP (the image's default command)"
serve 8711 --
expect "/healthz" 200 "$(status "$url/healthz")"
expect "no token is refused" 401 "$(curl -s -o /dev/null -w '%{http_code}' "$url/mcp" -d '{}')"
meta='"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}'
expect "tools/call runs unprivileged" 65532 "$(rpc "$url/mcp" \
  '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"Smoke","arguments":{"secs":"0"},'"$meta"'}}' | json result.structuredContent.uid)"
rpc "$url/mcp" '{"jsonrpc":"2.0","id":2,"method":"run/start","params":{"name":"Smoke","arguments":{"secs":"3"},'"$meta"'}}' >/dev/null
expect "SIGTERM exits cleanly" 0 "$(stop "$id")"
expect "the running workflow finished first" 2 "$(docker logs "$id" 2>&1 | grep -c '^smoke finished' || true)"

echo "A2A"
serve 8710 -e MHL_SERVE_PUBLIC_URL=https://agents.example.com/ -- serve a2a --addr 0.0.0.0:8710 /workflows
expect "/healthz" 200 "$(status "$url/healthz")"
expect "no token is refused" 401 "$(curl -s -o /dev/null -w '%{http_code}' "$url/" -d '{}')"
expect "the Agent Card's url" https://agents.example.com/ "$(curl -s "$url/.well-known/agent-card.json" | json url)"
send() { printf '{"jsonrpc":"2.0","id":1,"method":"message/send","params":{"configuration":{"blocking":%s},"message":{"metadata":{"skill":"Smoke","input":{"secs":"%s"}}}}}' "$1" "$2"; }
expect "message/send runs unprivileged" 65532 "$(rpc "$url/" "$(send true 0)" | json result.artifacts.0.parts.1.data.uid)"
rpc "$url/" "$(send false 3)" >/dev/null
expect "SIGTERM exits cleanly" 0 "$(stop "$id")"
expect "the running task finished first" 2 "$(docker logs "$id" 2>&1 | grep -c 'smoke finished' || true)"

if [ "$failures" -ne 0 ]; then
  echo "$failures check(s) failed"
  for c in "${containers[@]}"; do docker logs "$c" 2>&1 | tail -20; done
  exit 1
fi
echo "all checks passed"

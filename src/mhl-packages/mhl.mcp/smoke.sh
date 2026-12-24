#!/usr/bin/env bash
# smoke.sh — end-to-end check for the mhl.mcp extension.
#
#   make smoke          # builds bin/ and runs this
#   ./smoke.sh          # assumes `make build` already ran
#
# Hermetic: every MCP server is a fake (sh or python3, 127.0.0.1 only). Covers
# what the runtime's built-in client is tested for:
#   - the repo's sample/features/mcp/stdio_mock_server_*.mh, run with `mhl test`
#     in a project that locks this package;
#   - `command: "npx"` with no other configuration: the command is found on
#     PATH, the server inherits mhl's environment and working directory, and
#     its parent process is the package, not the runtime;
#   - protocol "auto" over stdio and http: stateless 2026-07-28 first, the
#     2025-11-25 handshake when the server rejects it;
#   - notifications sent before every stdio response, env: (redacted) and
#     timeout: on a stdio server;
#   - over http: an env() credential, a literal Authorization header redacted
#     from output, x-mcp-header arguments mirrored into Mcp-Param-* headers,
#     an input_required result rejected, and the package's User-Agent on every
#     request (the built-in sends Go's default).
# Override the runtime with: MHL=/path/to/mhl. EXTENSION_SOURCE can select a
# release archive URL (including #sha256=...). MCP_SAMPLES overrides where the
# stdio_mock_server_*.mh samples are read from.
#
# Exit 77 means "skipped": the runtime predates the extension precedence that
# lets a package replace a built-in (mhl.mcp is the built-in's id), so it cannot
# load this package at all. package_release.py accepts that for a snapshot and
# refuses it for a packages-v* release.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/.." && pwd)"
SAMPLES="${MCP_SAMPLES:-$ROOT/../../sample/features/mcp}"

MHL="${MHL:-}"
if [[ -z "$MHL" ]]; then
  for cand in "$ROOT/.dist/mhl" "$(command -v mhl 2>/dev/null || true)"; do
    [[ -x "$cand" ]] && MHL="$cand" && break
  done
fi
[[ -x "$MHL" ]] || { echo "no mhl binary found — install mhl or set MHL=" >&2; exit 1; }
MHL="$(cd "$(dirname "$MHL")" && pwd)/$(basename "$MHL")" # the runs below cd into the project
probe="$("$MHL" extension bundle 2>&1 || true)" # a usage error, on a runtime that has it
if [[ "$probe" != *"usage: mhl extension bundle"* ]]; then
  echo "SKIP mhl.mcp: $("$MHL" version) cannot replace its built-in mcp client (no bundled-extension precedence); needs a newer runtime"
  exit 77
fi
if [[ -z "${EXTENSION_SOURCE:-}" ]]; then
  [[ -x "$HERE/bin/mhl-mcp" ]] || { echo "bin/mhl-mcp missing — run: make build" >&2; exit 1; }
fi
EXTENSION_SOURCE="${EXTENSION_SOURCE:-$HERE}"
command -v python3 >/dev/null || { echo "python3 is needed for the fake MCP servers" >&2; exit 1; }
compgen -G "$SAMPLES/stdio_mock_server_*.mh" >/dev/null || { echo "no stdio_mock_server_*.mh in $SAMPLES — set MCP_SAMPLES=" >&2; exit 1; }

PROJ="$(mktemp -d "${TMPDIR:-/tmp}/mhl-mcp-smoke.XXXXXX")"
PROJ="$(cd "$PROJ" && pwd -P)" # what the servers' getcwd() reports (macOS: /private/var/...)
SERVER_PID=
cleanup() { [[ -n "$SERVER_PID" ]] && kill "$SERVER_PID" 2>/dev/null || true; rm -rf "$PROJ"; }
trap cleanup EXIT

# The fake `npx`: a stdio MCP server on PATH. tools/call answers who started
# it (parent process), what it inherited (MHL_SMOKE_MARKER, cwd) and how it was
# called (argv, whether params carried the stateless _meta). With --legacy it
# rejects the stateless form with -32602, as a handshake-only server does, and
# answers initialize.
mkdir -p "$PROJ/fakebin" "$PROJ/samples"
cat > "$PROJ/fakebin/server.py" <<'PY'
import json, os, subprocess, sys

legacy = "--legacy" in sys.argv
handshake = False
parent = subprocess.run(["ps", "-o", "comm=", "-p", str(os.getppid())],
                        capture_output=True, text=True).stdout.strip()

def reply(msg_id, result=None, error=None):
    # Notifications may precede any response.
    print(json.dumps({"jsonrpc": "2.0", "method": "notifications/message",
                      "params": {"level": "info", "data": "working"}}), flush=True)
    msg = {"jsonrpc": "2.0", "id": msg_id}
    msg["error" if error else "result"] = error or result
    sys.stdout.write(json.dumps(msg) + "\n")
    sys.stdout.flush()

for line in sys.stdin:
    req = json.loads(line)
    if "id" not in req:
        continue  # notifications/initialized
    method, params = req["method"], req.get("params") or {}
    stateless = "_meta" in params
    if legacy and stateless:
        reply(req["id"], error={"code": -32602, "message": "unexpected params._meta"})
    elif method == "initialize":
        handshake = True
        reply(req["id"], {"protocolVersion": params["protocolVersion"], "capabilities": {},
                          "serverInfo": {"name": "smoke-npx", "version": "1.0"}})
    elif method == "tools/list":
        reply(req["id"], {"tools": [{"name": "whoami", "inputSchema": {"type": "object"}}]})
    elif method == "server/discover":
        reply(req["id"], {"supportedVersions": ["2026-07-28"], "serverInfo": {"name": "smoke-npx"}})
    else:
        reply(req["id"], {"parent": parent, "marker": os.environ.get("MHL_SMOKE_MARKER", ""),
                          "token": os.environ.get("MHL_SMOKE_TOKEN", ""),
                          "cwd": os.getcwd(), "argv": sys.argv[1:],
                          "stateless": stateless, "handshake": handshake})
PY
printf '#!/bin/sh\nexec python3 -I "$(dirname "$0")/server.py" "$@"\n' > "$PROJ/fakebin/npx"
chmod +x "$PROJ/fakebin/npx"

# The fake HTTP server. /mcp speaks the stateless 2026-07-28 form; /legacy
# answers 400 to it and takes the initialize handshake instead (session
# "sess-1"). Every request is appended to requests.jsonl for the assertions.
cat > "$PROJ/fake_http.py" <<'PY'
import http.server, json, os, sys, threading

log_path, port_path = sys.argv[1], sys.argv[2]
lock = threading.Lock()
TOOLS = {"tools": [{"name": "forecast", "inputSchema": {"type": "object", "properties": {
    "region": {"type": "string", "x-mcp-header": "Region"}}}}]}

class Server(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def send(self, status, body=None, headers=()):
        data = json.dumps(body).encode() if body is not None else b""
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        for k, v in headers:
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        req = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        method, params = req["method"], req.get("params") or {}
        h = self.headers
        with lock, open(log_path, "a") as f:
            f.write(json.dumps({"path": self.path, "method": method, "meta": "_meta" in params,
                                "user_agent": h.get("User-Agent"), "authorization": h.get("Authorization"),
                                "protocol_version": h.get("MCP-Protocol-Version"),
                                "param_region": h.get("Mcp-Param-Region"),
                                "session": h.get("Mcp-Session-Id")}) + "\n")
        ok = lambda result, headers=(): self.send(200, {"jsonrpc": "2.0", "id": req.get("id"), "result": result}, headers)
        args = params.get("arguments") or {}
        if self.path == "/legacy":
            if "_meta" in params:
                return self.send(400, {"error": "this server speaks the initialize handshake"})
            if method == "initialize":
                return ok({"protocolVersion": "2025-11-25", "capabilities": {},
                           "serverInfo": {"name": "smoke-legacy"}}, [("Mcp-Session-Id", "sess-1")])
            if h.get("Mcp-Session-Id") != "sess-1":
                return self.send(400, {"error": "no session"})
            if method == "notifications/initialized":
                return self.send(202)
            if method == "tools/list":
                return ok(TOOLS)
            return ok({"forecast": "rainy in " + str(args.get("region"))})
        if method == "tools/list":
            return ok(TOOLS)
        if method == "server/discover":
            return ok({"supportedVersions": ["2026-07-28"], "serverInfo": {"name": "smoke-http"}})
        if params.get("name") == "book_flight":
            return ok({"resultType": "input_required", "inputRequests": []})
        return ok({"forecast": "sunny in " + str(args.get("region"))})

server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Server)
with open(port_path + ".tmp", "w") as f:
    f.write(str(server.server_address[1]))
os.replace(port_path + ".tmp", port_path)
server.serve_forever()
PY

REQS="$PROJ/requests.jsonl"
python3 -I "$PROJ/fake_http.py" "$REQS" "$PROJ/port" &
SERVER_PID=$!
disown "$SERVER_PID" # no "Terminated" job notice when cleanup kills it
for _ in $(seq 1 50); do [[ -s "$PROJ/port" ]] && break; sleep 0.1; done
[[ -s "$PROJ/port" ]] || { echo "the fake MCP HTTP server did not start" >&2; exit 1; }
URL="http://127.0.0.1:$(cat "$PROJ/port")"

cp "$SAMPLES"/stdio_mock_server_*.mh "$PROJ/samples/"

cat > "$PROJ/main.mh" <<EOF
extension mcp Npx {
    transport: "stdio"
    command: "npx"
    args: ["-y", "@smoke/server"]
}

extension mcp LegacyNpx {
    transport: "stdio"
    command: "npx"
    args: ["-y", "@smoke/server", "--legacy"]
    env: { "MHL_SMOKE_TOKEN": "literal-env-123456" }
    timeout: 1m
}

extension mcp Weather {
    transport: "http"
    url: "$URL/mcp"
    headers: {
        "Authorization": "Bearer " + env("MCP_TOKEN")
    }
}

extension mcp Old {
    transport: "http"
    url: "$URL/legacy"
    headers: {
        "authorization": "Bearer literal-tok-123456"
    }
}

pipeline MCPRoundTrip {
    step npx {
        var r = Npx.call("whoami")
        log("parent: \${r.parent}")
        log("marker: \${r.marker}")
        log("cwd: \${r.cwd}")
        log("argv: \${json.stringify(r.argv)}")
        log("stateless: \${r.stateless}")
        log("tools: \${json.stringify(Npx.list_tools())}")
        log("server: \${Npx.discover().serverInfo.name}")
    }
    step legacy_stdio {
        var r = LegacyNpx.call("whoami", {})
        log("legacy stdio handshake: \${r.handshake}, stateless: \${r.stateless}")
        log("env token: \${r.token}, length \${r.token.size()}")
    }
    step http {
        var w = Weather.call("forecast", { region: "us-west1" })
        log("forecast: \${w.forecast}")
        log("http server: \${Weather.discover().serverInfo.name}")
    }
    step legacy_http {
        var o = Old.call(tool: "forecast", arguments: { region: "eu" })
        log("legacy http: \${o.forecast}")
        log("sent Bearer literal-tok-123456 via Old")
    }
}
EOF

cat > "$PROJ/input.mh" <<EOF
extension mcp Weather {
    transport: "http"
    url: "$URL/mcp"
}

pipeline NeedsInput {
    step book {
        var r = Weather.call("book_flight", {})
        log(json.stringify(r))
    }
}
EOF

echo "==> project: $PROJ"
echo "==> mhl:     $MHL"
# The package under test is not the archive the runtime's official list pins:
# a runtime that reserves the mhl.* ids takes a URL only with --allow-unofficial
# (a directory with a warning), and an older one ignores the flag after the source.
( cd "$PROJ" && "$MHL" extension install "$EXTENSION_SOURCE" --allow-unofficial )
( cd "$PROJ" && "$MHL" extension doctor )
LIST="$PROJ/list.out"
( cd "$PROJ" && "$MHL" extension list ) | tee "$LIST"

echo "--- sample/features/mcp/stdio_mock_server_*.mh ---"
samples_status=0
( cd "$PROJ" && "$MHL" test samples ) || samples_status=$?

OUT="$PROJ/run.out"
if ! ( cd "$PROJ" && PATH="$PROJ/fakebin:$PATH" MHL_SMOKE_MARKER=inherited-123 MCP_TOKEN=sk-test-1 "$MHL" run main.mh ) >"$OUT" 2>&1; then
  echo "--- mhl run failed ---"; cat "$OUT"
  echo "--- $REQS ---"; cat "$REQS" 2>/dev/null || true
  exit 1
fi
INPUT_OUT="$PROJ/input.out"
input_status=0
( cd "$PROJ" && "$MHL" run input.mh ) >"$INPUT_OUT" 2>&1 || input_status=$?

echo "--- run output ---"; cat "$OUT"
echo "--- input_required run (must fail) ---"; cat "$INPUT_OUT"
echo "--- requests seen by the fake HTTP server ---"; cat "$REQS"

fails=()
grep -Eq '^mhl\.mcp[[:space:]].*project' "$LIST" || fails+=("extension list does not show mhl.mcp from the project lock")
[[ $samples_status -eq 0 ]] || fails+=("the stdio_mock_server samples failed")
# The server's parent is whoever exec'd it: the package's binary, not mhl.
grep -q '^parent: .*mhl-mcp' "$OUT" || fails+=("the stdio server was not started by the mhl.mcp package")
for want in "marker: inherited-123" "cwd: $PROJ" 'argv: ["-y","@smoke/server"]' "stateless: true" \
            '"name":"whoami"' "server: smoke-npx" "legacy stdio handshake: true, stateless: false" \
            "env token: [REDACTED], length 18" \
            "forecast: sunny in us-west1" "http server: smoke-http" "legacy http: rainy in eu" \
            "sent [REDACTED] via Old"; do
  grep -qF "$want" "$OUT" || fails+=("output is missing \"$want\"")
done
grep -q 'literal-env-123456' "$OUT" && fails+=("a literal env: value leaked into the output")
grep -q 'literal-tok-123456' "$OUT" && fails+=("the literal Authorization value leaked into the output")
# The built-in sends Go's default User-Agent; only the package names itself.
[[ $(grep -c '"user_agent": "mhl-mcp/' "$REQS") -eq $(wc -l <"$REQS") ]] \
  || fails+=("some HTTP requests did not come from the mhl.mcp package (User-Agent)")
grep -q '"path": "/mcp", "method": "tools/call", "meta": true, "user_agent": "mhl-mcp/[^"]*", "authorization": "Bearer sk-test-1", "protocol_version": "2026-07-28", "param_region": "us-west1"' "$REQS" \
  || fails+=("the stateless tools/call lacks the env() credential, the 2026-07-28 header or Mcp-Param-Region")
grep -q '"path": "/legacy", "method": "initialize", "meta": false' "$REQS" || fails+=("auto did not fall back to the handshake over http")
grep -q '"path": "/legacy", "method": "tools/call", "meta": false, .*"authorization": "Bearer literal-tok-123456", "protocol_version": "2025-11-25", .*"session": "sess-1"' "$REQS" \
  || fails+=("the handshake tools/call lacks the literal header, the negotiated revision or the session")
[[ $input_status -ne 0 ]] || fails+=("an input_required result did not fail the run")
grep -qF "Weather.call: server requires additional input (elicitation/sampling) to complete this call; mhl's MCP client does not support Multi Round-Trip Requests" "$INPUT_OUT" \
  || fails+=("the input_required error does not read as the built-in's")

if [[ ${#fails[@]} -eq 0 ]]; then
  echo "PASS — stdio samples, npx on PATH, auto fallback, header redaction, x-mcp-header and input_required through the mhl.mcp package"
else
  printf 'FAIL:\n'; printf '  - %s\n' "${fails[@]}"
  exit 1
fi

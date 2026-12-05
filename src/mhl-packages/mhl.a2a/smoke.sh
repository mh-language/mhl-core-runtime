#!/usr/bin/env bash
# smoke.sh — end-to-end check for the mhl.a2a extension.
#
#   make smoke          # builds bin/ and runs this
#   ./smoke.sh          # assumes `make build` already ran
#
# Hermetic: the remote agent is a fake A2A server (python3, 127.0.0.1 only).
# Covers what the runtime's built-in client is tested for (internal/cli/
# a2a_test.go) — send polling a task to completion with an env() credential,
# agent_card, a literal Authorization header redacted from output, an
# input-required task rejected — and that the locked package, not the
# built-in, served the calls. Override the runtime with: MHL=/path/to/mhl
# EXTENSION_SOURCE can select a release archive URL (including #sha256=...).
#
# Exit 77 means "skipped": the runtime predates the extension precedence that
# lets a package replace a built-in (mhl.a2a is the built-in's id), so it cannot
# load this package at all. package_release.py accepts that for a snapshot and
# refuses it for a packages-v* release.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/.." && pwd)"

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
  echo "SKIP mhl.a2a: $("$MHL" version) cannot replace its built-in a2a client (no bundled-extension precedence); needs a newer runtime"
  exit 77
fi
if [[ -z "${EXTENSION_SOURCE:-}" ]]; then
  [[ -x "$HERE/bin/mhl-a2a" ]] || { echo "bin/mhl-a2a missing — run: make build" >&2; exit 1; }
fi
EXTENSION_SOURCE="${EXTENSION_SOURCE:-$HERE}"
command -v python3 >/dev/null || { echo "python3 is needed for the fake A2A agent" >&2; exit 1; }

PROJ="$(mktemp -d "${TMPDIR:-/tmp}/mhl-a2a-smoke.XXXXXX")"
AGENT_PID=
cleanup() { [[ -n "$AGENT_PID" ]] && kill "$AGENT_PID" 2>/dev/null || true; rm -rf "$PROJ"; }
trap cleanup EXIT

# The fake agent. /a2a: message/send returns a working task, the second
# tasks/get completes it. /input: the task stops in input-required. GET
# /.well-known/agent-card.json: the card. Every request is appended to
# requests.jsonl (method, path, Authorization, User-Agent) for the assertions
# below.
cat > "$PROJ/agent.py" <<'PY'
import http.server, json, sys, threading

log_path, port_path = sys.argv[1], sys.argv[2]
lock = threading.Lock()
gets = {}

class Agent(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def record(self, method):
        with lock, open(log_path, "a") as f:
            f.write(json.dumps({"method": method, "path": self.path,
                                "authorization": self.headers.get("Authorization"),
                                "user_agent": self.headers.get("User-Agent")}) + "\n")

    def reply(self, body):
        data = json.dumps(body).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        self.record("GET")
        if self.path != "/.well-known/agent-card.json":
            self.send_error(404)
            return
        self.reply({"name": "Translator", "description": "translates text"})

    def do_POST(self):
        req = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        method = req["method"]
        self.record(method)
        task = {"kind": "task", "id": "task-1", "status": {"state": "working"}}
        if self.path == "/input":
            task["status"]["state"] = "input-required"
        elif method == "tasks/get":
            with lock:
                gets[self.path] = gets.get(self.path, 0) + 1
                done = gets[self.path] >= 2
            if done:
                task["status"]["state"] = "completed"
                task["artifacts"] = [{"parts": [{"kind": "text", "text": "bonjour le monde"}]}]
        self.reply({"jsonrpc": "2.0", "id": req["id"], "result": task})

server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Agent)
with open(port_path + ".tmp", "w") as f:
    f.write(str(server.server_address[1]))
import os; os.replace(port_path + ".tmp", port_path)
server.serve_forever()
PY

REQS="$PROJ/requests.jsonl"
python3 "$PROJ/agent.py" "$REQS" "$PROJ/port" &
AGENT_PID=$!
disown "$AGENT_PID" # no "Terminated" job notice when cleanup kills it
for _ in $(seq 1 50); do [[ -s "$PROJ/port" ]] && break; sleep 0.1; done
[[ -s "$PROJ/port" ]] || { echo "the fake A2A agent did not start" >&2; exit 1; }
URL="http://127.0.0.1:$(cat "$PROJ/port")"

cat > "$PROJ/main.mh" <<EOF
extension a2a Translator {
    url: "$URL/a2a"
    headers: {
        "Authorization": "Bearer " + env("A2A_TOKEN")
    }
    poll_interval: 5ms
    poll_timeout: 2s
}

extension a2a Card {
    url: "$URL"
    headers: {
        "authorization": "Bearer literal-tok-123456"
    }
}

pipeline A2ARoundTrip {
    step send {
        var r = Translator.send("Traduza 'hello world' para francês")
        log("kind: \${r.kind}")
        log("state: \${r.state}")
        log("text: \${r.text}")
        log("task_id: \${r.task_id}")
    }
    step card {
        var card = Translator.agent_card()
        log("name: \${card.name}")
        log("description: \${card.description}")
    }
    step redacted {
        var c = Card.agent_card()
        log("sent Bearer literal-tok-123456 to \${c.name}")
    }
}
EOF

cat > "$PROJ/input.mh" <<EOF
extension a2a Helper {
    url: "$URL/input"
}

pipeline NeedsInput {
    step ask {
        var r = Helper.send("do the thing")
        log(r.text)
    }
}
EOF

echo "==> project: $PROJ"
echo "==> mhl:     $MHL"
( cd "$PROJ" && "$MHL" extension install "$EXTENSION_SOURCE" )
( cd "$PROJ" && "$MHL" extension doctor )
LIST="$PROJ/list.out"
( cd "$PROJ" && "$MHL" extension list ) | tee "$LIST"

OUT="$PROJ/run.out"
if ! ( cd "$PROJ" && A2A_TOKEN=sk-test-1 "$MHL" run main.mh ) >"$OUT" 2>&1; then
  echo "--- mhl run failed ---"; cat "$OUT"
  echo "--- $REQS ---"; cat "$REQS" 2>/dev/null || true
  exit 1
fi
INPUT_OUT="$PROJ/input.out"
input_status=0
( cd "$PROJ" && "$MHL" run input.mh ) >"$INPUT_OUT" 2>&1 || input_status=$?

echo "--- run output ---"; cat "$OUT"
echo "--- input-required run (must fail) ---"; cat "$INPUT_OUT"
echo "--- requests seen by the fake agent ---"; cat "$REQS"

fails=()
grep -Eq '^mhl\.a2a[[:space:]].*project' "$LIST"  || fails+=("extension list does not show mhl.a2a from the project lock")
# The built-in sends Go's default User-Agent; only the package names itself.
grep -q '"user_agent": "mhl-a2a/' "$REQS" || fails+=("the requests did not come from the mhl.a2a package (User-Agent)")
grep -q '"user_agent": "Go-http-client' "$REQS" && fails+=("some requests came from the runtime's built-in client")
for want in "kind: task" "state: completed" "text: bonjour le monde" "task_id: task-1" \
            "name: Translator" "description: translates text" "sent [REDACTED] to Translator"; do
  grep -qF "$want" "$OUT" || fails+=("output is missing \"$want\"")
done
grep -q 'literal-tok-123456' "$OUT" && fails+=("the literal Authorization value leaked into the output")
grep -q '"method": "message/send", "path": "/a2a", "authorization": "Bearer sk-test-1",' "$REQS" \
  || fails+=("message/send did not reach /a2a with the env() credential")
[[ $(grep -c '"method": "tasks/get", "path": "/a2a"' "$REQS") -ge 2 ]] || fails+=("send did not poll tasks/get to completion")
grep -q '"method": "GET", "path": "/.well-known/agent-card.json"' "$REQS" || fails+=("agent_card did not GET the well-known path")
grep -q '"authorization": "Bearer literal-tok-123456"' "$REQS" || fails+=("the literal header was not sent to the agent")
[[ $input_status -ne 0 ]] || fails+=("a task in input-required did not fail the run")
grep -q 'Helper.send: remote agent is waiting on additional input (task state "input-required")' "$INPUT_OUT" \
  || fails+=("the input-required error does not read as the built-in's")

if [[ ${#fails[@]} -eq 0 ]]; then
  echo "PASS — send/poll, agent_card, header redaction and input-required through the mhl.a2a package"
else
  printf 'FAIL:\n'; printf '  - %s\n' "${fails[@]}"
  exit 1
fi

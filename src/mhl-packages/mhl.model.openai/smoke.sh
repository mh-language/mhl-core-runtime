#!/usr/bin/env bash
# smoke.sh — end-to-end check for the mhl-model-openai extension.
#
#   make smoke          # builds bin/ and runs this
#   ./smoke.sh          # assumes `make build` already ran
#
# Runs a workflow whose agent has this package as its engine and a tool,
# against a fake Responses API (python3, no key, no network): the model asks
# for the tool, the runtime runs it, and the reply carries its result. Then a
# step calls GPT.embed itself, against the fake's /embeddings.
# Override the runtime with: MHL=/path/to/mhl. EXTENSION_SOURCE can select a
# release archive URL (including #sha256=...).
#
# Exit 77 means "skipped": the runtime predates `engine: Name` (a model
# extension as an agent's engine), so it cannot load this package at all.
# package_release.py accepts that for a snapshot and refuses it for a
# packages-v* release.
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
if [[ -z "${EXTENSION_SOURCE:-}" ]]; then
  [[ -x "$HERE/bin/mhl-model-openai" ]] || { echo "bin/mhl-model-openai missing — run: make build" >&2; exit 1; }
fi
EXTENSION_SOURCE="${EXTENSION_SOURCE:-$HERE}"

PROJ="$(mktemp -d "${TMPDIR:-/tmp}/mhl-model-openai-smoke.XXXXXX")"
API_PID=
cleanup() {
  if [[ -n "$API_PID" ]]; then kill "$API_PID" 2>/dev/null || true; wait "$API_PID" 2>/dev/null || true; fi
  rm -rf "$PROJ"
}
trap cleanup EXIT

# A runtime that knows model engines says the engine is not a declared one.
cat > "$PROJ/probe.mh" <<'MH'
agent A { engine: Nope }
workflow P { step S { log(A.run(prompt: "x")) } }
MH
probe="$(cd "$PROJ" && "$MHL" run probe.mh 2>&1 || true)"
if [[ "$probe" != *"not a declared extension"* ]]; then
  echo "SKIP mhl.model.openai: $("$MHL" version) has no model engines (engine: Name); needs a newer runtime"
  exit 77
fi
rm "$PROJ/probe.mh"

cat > "$PROJ/main.mh" <<'MH'
extension model GPT from "mhl.model.openai" {
    api_key: env("SMOKE_API_KEY")
    model: "gpt-smoke"
    embedding_model: "embed-smoke"
    base_url: env("SMOKE_BASE_URL", sensitive: false)
}

tool Notes {
    /// Reads a note of the project.
    read(name: string): string -> fs.read(name)
}

agent Reader {
    engine: GPT
    tools: [Notes.read]
}

workflow Smoke {
    step Ask { log("reply=" + Reader.run(prompt: "What does notes.txt say?")) }
    step Embed {
        const one = GPT.embed("hello world")
        const many = GPT.embed(["a", "bb"], task: "query")
        log("embed one=${one} count=${many.size()} second=${many[1]}")
    }
}
MH
printf 'the build is green' > "$PROJ/notes.txt"

# The fake Responses API: the first request gets a function_call for
# Notes-read, the next one (carrying its output, chained to resp_1) an answer
# quoting the result. /embeddings answers [length of the text, 0.5] for each
# input, listed last first (the order is the index's).
cat > "$PROJ/api.py" <<'PY'
import http.server, json, os, sys
out = sys.argv[1]
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))))
        with open(os.path.join(out, "requests.log"), "a") as f:
            f.write(json.dumps({"path": self.path, "auth": self.headers.get("Authorization"), "body": body}) + "\n")
        if self.path.endswith("/embeddings"):
            data = [{"object": "embedding", "index": i, "embedding": [len(t), 0.5]} for i, t in enumerate(body["input"])]
            return self.reply({"object": "list", "data": data[::-1], "model": body["model"],
                               "usage": {"prompt_tokens": 3, "total_tokens": 3}})
        items = body["input"] if isinstance(body["input"], list) else []
        outputs = [i for i in items if i.get("type") == "function_call_output"]
        if outputs:
            rid = "resp_2"
            output = [{"type": "message", "id": "msg_1", "role": "assistant", "status": "completed",
                       "content": [{"type": "output_text", "text": "the note says: " + outputs[0]["output"], "annotations": []}]}]
        else:
            rid = "resp_1"
            output = [{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "Notes-read",
                       "arguments": json.dumps({"name": "notes.txt"}), "status": "completed"}]
        reply = {"id": rid, "object": "response", "created_at": 1, "model": body["model"], "status": "completed",
                 "output": output, "error": None, "incomplete_details": None,
                 "usage": {"input_tokens": 12, "input_tokens_details": {"cached_tokens": 0},
                           "output_tokens": 7, "output_tokens_details": {"reasoning_tokens": 0}, "total_tokens": 19}}
        self.reply(reply)
    def reply(self, reply):
        data = json.dumps(reply).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)
    def log_message(self, *a):
        pass
srv = http.server.HTTPServer(("127.0.0.1", 0), H)
with open(os.path.join(out, "port"), "w") as f:
    f.write(str(srv.server_port))
srv.serve_forever()
PY
python3 "$PROJ/api.py" "$PROJ" & API_PID=$!
for _ in $(seq 1 50); do [[ -s "$PROJ/port" ]] && break; sleep 0.1; done
[[ -s "$PROJ/port" ]] || { echo "the fake API did not start" >&2; exit 1; }
PORT="$(cat "$PROJ/port")"

echo "==> project: $PROJ"
echo "==> mhl:     $MHL"
( cd "$PROJ" && "$MHL" extension install "$EXTENSION_SOURCE" --allow-unofficial )
( cd "$PROJ" && "$MHL" extension doctor )
( cd "$PROJ" && "$MHL" lint . )

OUT="$PROJ/run.out"
if ! ( cd "$PROJ" && SMOKE_API_KEY=sk-smoke-0123456789 SMOKE_BASE_URL="http://127.0.0.1:$PORT" \
       "$MHL" run main.mh ) >"$OUT" 2>&1; then
  echo "--- mhl run failed ---"; cat "$OUT"; exit 1
fi
echo "--- run output ---"; cat "$OUT"

fails=()
grep -q 'reply=the note says: the build is green' "$OUT" || fails+=("the reply does not carry the tool's result")
[[ "$(grep -c '"path": "/responses"' "$PROJ/requests.log")" -eq 2 ]] \
  || fails+=("want 2 requests to /responses under base_url (function_call, then the answer)")
grep -q '"auth": "Bearer sk-smoke-0123456789"' "$PROJ/requests.log" || fails+=("the declaration's api_key was not sent")
grep -q '"model": "gpt-smoke"' "$PROJ/requests.log" || fails+=("the declaration's model was not sent")
grep -q '"name": "Notes-read"' "$PROJ/requests.log" && grep -q '"description": "Reads a note of the project."' "$PROJ/requests.log" \
  || fails+=("the tool was not offered with its /// doc as its description")
grep -q '"previous_response_id": "resp_1"' "$PROJ/requests.log" || fails+=("the second request is not chained to the first response")
grep -q 'embed one=\[11,0.5\] count=2 second=\[2,0.5\]' "$OUT" || fails+=("GPT.embed did not return the vectors in input's order")
[[ "$(grep -c '"path": "/embeddings"' "$PROJ/requests.log")" -eq 2 ]] || fails+=("want 2 requests to /embeddings (one per embed call)")
grep '"path": "/embeddings"' "$PROJ/requests.log" | grep '"model": "embed-smoke"' | grep -q '"input": \["hello world"\]' \
  || fails+=("embed did not send embedding_model and the text")
grep -q 'sk-smoke-0123456789' "$OUT" && fails+=("the api_key reached the run's output")

if [[ ${#fails[@]} -eq 0 ]]; then
  echo "PASS — an agent with engine: GPT called a tool, and GPT.embed embedded, through mhl.model.openai"
else
  printf 'FAIL:\n'; printf '  - %s\n' "${fails[@]}"
  echo "--- requests ---"; cat "$PROJ/requests.log" 2>/dev/null || true
  exit 1
fi

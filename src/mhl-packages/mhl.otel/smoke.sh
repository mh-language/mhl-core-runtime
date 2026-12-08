#!/usr/bin/env bash
# smoke.sh — end-to-end check for the mhl-otel extension.
#
#   make smoke          # builds bin/ and runs this
#   ./smoke.sh          # assumes `make build` already ran
#
# Runs a workflow with MHL_TELEMETRY=mhl.otel against a fake OTLP/HTTP
# collector (python3, no service needed) and checks the spans arrived. Override
# the runtime with: MHL=/path/to/mhl. EXTENSION_SOURCE can select a release
# archive URL (including #sha256=...).
#
# Exit 77 means "skipped": the runtime predates MHL_TELEMETRY and the
# `telemetry` kind, so it cannot load this package at all. package_release.py
# accepts that for a snapshot and refuses it for a packages-v* release.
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
  [[ -x "$HERE/bin/mhl-otel" ]] || { echo "bin/mhl-otel missing — run: make build" >&2; exit 1; }
fi
EXTENSION_SOURCE="${EXTENSION_SOURCE:-$HERE}"

PROJ="$(mktemp -d "${TMPDIR:-/tmp}/mhl-otel-smoke.XXXXXX")"
COLLECTOR_PID=
cleanup() {
  if [[ -n "$COLLECTOR_PID" ]]; then kill "$COLLECTOR_PID" 2>/dev/null || true; wait "$COLLECTOR_PID" 2>/dev/null || true; fi
  rm -rf "$PROJ"
}
trap cleanup EXIT

cat > "$PROJ/main.mh" <<'MH'
workflow Smoke {
    step Hello {
        log("traceparent=" + cmd.exec(["sh", "-c", "printf '%s' \"$TRACEPARENT\""]).stdout)
        goto Bye
    }
    step Bye { log("done") }
}
MH

# A runtime that knows MHL_TELEMETRY names it when the extension is missing.
probe="$(cd "$PROJ" && MHL_TELEMETRY=no.such.telemetry "$MHL" run main.mh 2>&1 || true)"
if [[ "$probe" != *"MHL_TELEMETRY"* ]]; then
  echo "SKIP mhl.otel: $("$MHL" version) has no MHL_TELEMETRY / telemetry kind; needs a newer runtime"
  exit 77
fi

# The fake collector: records each POST's path, content type and body.
mkdir -p "$PROJ/bodies"
cat > "$PROJ/collector.py" <<'PY'
import http.server, os, sys
out = sys.argv[1]
class H(http.server.BaseHTTPRequestHandler):
    n = 0
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        H.n += 1
        with open(os.path.join(out, "bodies", f"{H.n}.bin"), "wb") as f:
            f.write(body)
        with open(os.path.join(out, "requests.log"), "a") as f:
            f.write(f"{self.path} {self.headers.get('Content-Type')}\n")
        self.send_response(200)
        self.send_header("Content-Type", "application/x-protobuf")
        self.send_header("Content-Length", "0")
        self.end_headers()
    def log_message(self, *a):
        pass
srv = http.server.HTTPServer(("127.0.0.1", 0), H)
with open(os.path.join(out, "port"), "w") as f:
    f.write(str(srv.server_port))
srv.serve_forever()
PY
python3 "$PROJ/collector.py" "$PROJ" & COLLECTOR_PID=$!
for _ in $(seq 1 50); do [[ -s "$PROJ/port" ]] && break; sleep 0.1; done
[[ -s "$PROJ/port" ]] || { echo "the fake collector did not start" >&2; exit 1; }
PORT="$(cat "$PROJ/port")"

echo "==> project: $PROJ"
echo "==> mhl:     $MHL"
( cd "$PROJ" && "$MHL" extension install "$EXTENSION_SOURCE" --allow-unofficial )
( cd "$PROJ" && "$MHL" extension doctor )

OUT="$PROJ/run.out"
if ! ( cd "$PROJ" && MHL_TELEMETRY=mhl.otel \
       OTEL_EXPORTER_OTLP_ENDPOINT="http://127.0.0.1:$PORT" \
       OTEL_SERVICE_NAME=mhl-otel-smoke \
       TRACEPARENT=00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01 \
       "$MHL" run main.mh ) >"$OUT" 2>&1; then
  echo "--- mhl run failed ---"; cat "$OUT"; exit 1
fi
echo "--- run output ---"; cat "$OUT"
echo "--- requests ---"; cat "$PROJ/requests.log" 2>/dev/null || true

fails=()
grep -q '^/v1/traces application/x-protobuf$' "$PROJ/requests.log" 2>/dev/null || fails+=("no OTLP/HTTP protobuf request reached /v1/traces")
bodies() { cat "$PROJ"/bodies/*.bin 2>/dev/null; }
for want in "mhl.run Smoke" "mhl.step Hello" "mhl.step Bye" "mhl.op cmd.exec" "mhl-otel-smoke"; do
  bodies | LC_ALL=C grep -aq "$want" || fails+=("no \"$want\" in what the collector received")
done
grep -q 'traceparent=00-4bf92f3577b34da6a3ce929d0e0e4736-[0-9a-f]\{16\}-01' "$OUT" \
  || fails+=("cmd.exec did not get a TRACEPARENT in the caller's trace")
grep -q 'traceparent=00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01' "$OUT" \
  && fails+=("cmd.exec got the caller's own span, not the op's")

if [[ ${#fails[@]} -eq 0 ]]; then
  echo "PASS — spans of the run reached the OTLP collector through mhl.otel"
else
  printf 'FAIL:\n'; printf '  - %s\n' "${fails[@]}"
  exit 1
fi

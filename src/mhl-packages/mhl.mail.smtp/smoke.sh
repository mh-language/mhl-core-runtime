#!/usr/bin/env bash
# smoke.sh — end-to-end check for the mhl-mail-smtp extension.
#
#   make smoke          # builds bin/ and runs this
#   ./smoke.sh          # assumes `make build` already ran
#
# Runs a workflow that verifies the connection, sends a message with an
# attachment and is refused a recipient outside allowed_recipients, against a
# fake SMTP server on this machine (python3, no TLS, no network).
# Override the runtime with: MHL=/path/to/mhl. EXTENSION_SOURCE can select a
# release archive URL (including #sha256=...).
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
  [[ -x "$HERE/bin/mhl-mail-smtp" ]] || { echo "bin/mhl-mail-smtp missing — run: make build" >&2; exit 1; }
fi
EXTENSION_SOURCE="${EXTENSION_SOURCE:-$HERE}"

PROJ="$(mktemp -d "${TMPDIR:-/tmp}/mhl-mail-smtp-smoke.XXXXXX")"
SMTP_PID=
cleanup() {
  if [[ -n "$SMTP_PID" ]]; then kill "$SMTP_PID" 2>/dev/null || true; wait "$SMTP_PID" 2>/dev/null || true; fi
  rm -rf "$PROJ"
}
trap cleanup EXIT

cat > "$PROJ/main.mh" <<'MH'
extension mail Notify from "mhl.mail.smtp" {
    host: "127.0.0.1"
    port: env("SMOKE_SMTP_PORT", sensitive: false)
    tls: "none"
    username: "bot"
    password: env("SMOKE_SMTP_PASSWORD")
    from: "Builds <builds@example.com>"
    allowed_recipients: ["*@example.com"]
    timeout: 10s
}

workflow Smoke {
    step Check {
        var v = Notify.verify()
        log("verify=${v.ok} tls=${v.tls} auth=${v.auth}")
    }
    step Send {
        var r = Notify.send(
            to: ["Ana <ana@example.com>"],
            subject: "Relatório — build 42",
            text: "Tudo verde.",
            html: "<p>Tudo <b>verde</b>.</p>",
            bcc: ["audit@example.com"],
            attachments: ["report.csv"],
            message_id: "smoke-42"
        )
        log("id=${r.message_id}")
        log("recipients=${r.recipients}")
        log("response=${r.response}")
    }
    step Refused {
        try {
            Notify.send(to: ["someone@elsewhere.org"], subject: "x", text: "y")
            log("refused=no")
        } catch (e) {
            log("refused=yes")
        }
    }
}
MH
printf 'job,status\nbuild,ok\n' > "$PROJ/report.csv"

# The fake server: EHLO with AUTH PLAIN, one login, every message appended to
# messages.jsonl as {from, to, data}.
cat > "$PROJ/smtp.py" <<'PY'
import base64, json, os, socketserver, sys
out = sys.argv[1]
class H(socketserver.StreamRequestHandler):
    def say(self, line):
        self.wfile.write((line + "\r\n").encode())
    def handle(self):
        self.say("220 fake ESMTP")
        sender, rcpts = "", []
        while True:
            raw = self.rfile.readline()
            if not raw:
                return
            line = raw.decode("utf-8", "replace").rstrip("\r\n")
            verb = line.split(" ")[0].upper()
            if verb == "EHLO":
                self.say("250-fake"); self.say("250 AUTH PLAIN")
            elif verb == "AUTH":
                creds = base64.b64decode(line.split(" ")[2]).split(b"\0")
                with open(os.path.join(out, "logins.log"), "a") as f:
                    f.write(creds[1].decode() + " " + creds[2].decode() + "\n")
                self.say("235 ok" if creds[2] == b"smoke-pw-0123456789" else "535 bad credentials")
            elif verb == "MAIL":
                sender, rcpts = line[line.index("<") + 1:line.index(">")], []
                self.say("250 ok")
            elif verb == "RCPT":
                rcpts.append(line[line.index("<") + 1:line.index(">")])
                self.say("250 ok")
            elif verb == "DATA":
                self.say("354 go ahead")
                data = []
                while True:
                    l = self.rfile.readline().decode("utf-8", "replace")
                    if l in (".\r\n", ""):
                        break
                    data.append(l[1:] if l.startswith(".") else l)
                with open(os.path.join(out, "messages.jsonl"), "a") as f:
                    f.write(json.dumps({"from": sender, "to": rcpts, "data": "".join(data)}) + "\n")
                self.say("250 2.0.0 queued as SMOKE1")
            elif verb == "QUIT":
                self.say("221 bye")
                return
            else:
                self.say("250 ok")
class S(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True
srv = S(("127.0.0.1", 0), H)
with open(os.path.join(out, "port"), "w") as f:
    f.write(str(srv.server_address[1]))
srv.serve_forever()
PY
python3 "$PROJ/smtp.py" "$PROJ" & SMTP_PID=$!
for _ in $(seq 1 50); do [[ -s "$PROJ/port" ]] && break; sleep 0.1; done
[[ -s "$PROJ/port" ]] || { echo "the fake SMTP server did not start" >&2; exit 1; }
PORT="$(cat "$PROJ/port")"

echo "==> project: $PROJ"
echo "==> mhl:     $MHL"
# The package under test is not the archive the runtime's official list pins:
# a runtime that reserves the mhl.* ids takes a URL only with --allow-unofficial
# (a directory with a warning), and an older one ignores the flag after the source.
( cd "$PROJ" && "$MHL" extension install "$EXTENSION_SOURCE" --allow-unofficial )
( cd "$PROJ" && "$MHL" extension doctor )
( cd "$PROJ" && "$MHL" lint . )

OUT="$PROJ/run.out"
if ! ( cd "$PROJ" && SMOKE_SMTP_PORT="$PORT" SMOKE_SMTP_PASSWORD=smoke-pw-0123456789 \
       "$MHL" run main.mh ) >"$OUT" 2>&1; then
  echo "--- mhl run failed ---"; cat "$OUT"; exit 1
fi
echo "--- run output ---"; cat "$OUT"

MSGS="$PROJ/messages.jsonl"
fails=()
grep -q 'verify=true tls=none auth=PLAIN' "$OUT"       || fails+=("verify() did not log in")
grep -q 'id=<smoke-42@example.com>' "$OUT"             || fails+=("send() did not return the Message-ID")
grep -q 'recipients=\["ana@example.com","audit@example.com"\]' "$OUT" || fails+=("send() did not return both recipients")
grep -q 'response=250 2.0.0 queued as SMOKE1' "$OUT"   || fails+=("send() did not return the server's reply")
grep -q 'refused=yes' "$OUT"                           || fails+=("a recipient outside allowed_recipients was not refused")
grep -q 'smoke-pw-0123456789' "$OUT"                   && fails+=("the password reached the run's output")
[[ -f "$MSGS" && "$(wc -l < "$MSGS")" -eq 1 ]]         || fails+=("want exactly 1 message on the server")
if [[ -f "$MSGS" ]]; then
  grep -q '"from": "builds@example.com", "to": \["ana@example.com", "audit@example.com"\]' "$MSGS" \
    || fails+=("the envelope is not builds@ -> ana@, audit@")
  grep -q 'Message-ID: <smoke-42@example.com>' "$MSGS" || fails+=("the message has no Message-ID header")
  grep -q 'multipart/mixed' "$MSGS"                    || fails+=("the message is not multipart/mixed")
  grep -q 'filename=report.csv' "$MSGS"                || fails+=("the attachment is missing")
  grep -q 'am9iLHN0YXR1cwpidWlsZCxvawo=' "$MSGS"       || fails+=("the attachment's content is wrong")
  grep -qi 'audit@example.com' <(python3 -c 'import json,sys; print(json.loads(open(sys.argv[1]).readline())["data"])' "$MSGS") \
    && fails+=("the message names its bcc recipient")
fi
grep -qx 'bot smoke-pw-0123456789' "$PROJ/logins.log" 2>/dev/null || fails+=("the declaration's login was not sent")

if [[ ${#fails[@]} -eq 0 ]]; then
  echo "PASS — verify + a message with an attachment through mhl.mail.smtp, and a refused recipient"
else
  printf 'FAIL:\n'; printf '  - %s\n' "${fails[@]}"
  echo "--- messages ---"; cat "$MSGS" 2>/dev/null || true
  exit 1
fi

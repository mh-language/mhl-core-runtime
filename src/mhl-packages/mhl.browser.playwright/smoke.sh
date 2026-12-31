#!/usr/bin/env bash
# smoke.sh — end-to-end check for the mhl-browser-playwright extension, with a
# real browser. It needs Node 20+, Chrome and python3, and npx downloads the
# pinned Playwright MCP server the first time. The login opens a window: on a
# Linux without a display, as CI's, it runs on a virtual one (xvfb-run).
#
#   make smoke          # builds bin/ and runs this
#   ./smoke.sh          # assumes `make build` already ran
#
# Against pages served on this machine it checks that the page outlives a step,
# that a login made once is used by later commands through a proxy with a password
# (a window opens for a few seconds), that sessions are apart, that a redirect, a resource and WebRTC can't reach a
# host outside allowed_hosts, and that no process or file is left behind.
# Override the runtime with MHL=/path/to/mhl. EXTENSION_SOURCE can select a
# release archive URL (including #sha256=...).
set -euo pipefail

if [[ "$(uname -s)" == Linux && -z "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]]; then
  command -v xvfb-run >/dev/null || { echo "no display, and no xvfb-run to make one — install xvfb" >&2; exit 1; }
  exec xvfb-run -a bash "${BASH_SOURCE[0]}" "$@"
fi

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MHL="${MHL:-$(command -v mhl 2>/dev/null || true)}"
[[ -x "$MHL" ]] || { echo "no mhl binary found — install mhl or set MHL=" >&2; exit 1; }
MHL="$(cd "$(dirname "$MHL")" && pwd)/$(basename "$MHL")"
if [[ -z "${EXTENSION_SOURCE:-}" ]]; then
  [[ -x "$HERE/bin/mhl-browser-playwright" ]] || { echo "bin/mhl-browser-playwright missing — run: make build" >&2; exit 1; }
fi
EXTENSION_SOURCE="${EXTENSION_SOURCE:-$HERE}"

PROJ="$(mktemp -d "${TMPDIR:-/tmp}/mhl-browser-smoke.XXXXXX")"
mkdir "$PROJ/tmp" # the extension's TMPDIR, to see what it leaves
WEB_PID=
cleanup() {
  if [[ -n "$WEB_PID" ]]; then kill "$WEB_PID" 2>/dev/null || true; wait "$WEB_PID" 2>/dev/null || true; fi
  rm -rf "$PROJ"
}
trap cleanup EXIT

# The site is 127.0.0.1 (allowed); the same server as "localhost" is the host
# that is not. Requests are logged as "<host> <path>", UDP packets as "udp".
cat > "$PROJ/web.py" <<'PY'
import http.server, os, socket, sys, threading
out = sys.argv[1]
def note(line):
    with open(os.path.join(out, "requests.log"), "a") as f:
        f.write(line + "\n")
udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
udp.bind(("127.0.0.1", 0))
def listen():
    while True:
        udp.recvfrom(2048)
        note("udp")
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_GET(self):
        host = self.headers["Host"].split(":")[0]
        note(host + " " + self.path)
        other = "http://localhost:%d" % port
        if self.path == "/redirect":
            self.send_response(302); self.send_header("Location", other + "/redirected"); self.end_headers(); return
        self.send_response(200); self.send_header("Content-Type", "text/html"); self.end_headers()
        body = "<title>Home</title><h1>Home</h1><p>cookie: <script>document.write(document.cookie || 'none')</script></p>"
        if self.path == "/form":
            body = "<title>Form</title><form onsubmit=\"document.cookie='who='+n.value;document.title='Hello '+n.value;return false\"><input id=n aria-label=Name></form><button onclick=\"document.title='Clicked'\">Go</button>"
        if self.path == "/leak":
            body = "<title>Leak</title><img src='%s/pixel'><script>var c=new RTCPeerConnection({iceServers:[{urls:'stun:127.0.0.1:%d'}]});c.createDataChannel('x');c.createOffer().then(o=>c.setLocalDescription(o));setTimeout(()=>{document.title='Leak tried'},1500)</script><p>x</p>" % (other, udp.getsockname()[1])
        self.wfile.write(body.encode())
# The network's proxy, with a password. app.test and login.test, an application
# and the SSO it trusts, are names only it knows.
app, sso = set(), set() # who is signed in at each
class Corporate(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def answer(self, body, code=200, **headers):
        self.send_response(code); self.send_header("Content-Type", "text/html")
        for k, v in headers.items(): self.send_header(k.replace("_", "-"), v)
        self.end_headers(); self.wfile.write(body.encode())
    def do_GET(self):
        if self.headers.get("Proxy-Authorization") != "Basic YW5hOnNtb2tlLXByb3h5LXB3": # ana:smoke-proxy-pw
            return self.answer("who?", 407, Proxy_Authenticate="Basic")
        cookie = self.headers.get("Cookie") or ""
        url = self.path.split("?")[0]
        note("proxy " + url)
        if url == "http://app.test/callback":
            app.add("1"); return self.answer("", 302, Location="http://app.test/home", Set_Cookie="app=1")
        if url.startswith("http://app.test/"):
            if "app=1" in cookie and "1" in app: return self.answer("<title>Portal</title><h1>Signed in as ana</h1>")
            return self.answer("", 302, Location="http://login.test/authorize")
        # A page that sends the browser on by itself, as an SSO's does. On the
        # first visit that stands for the person signing in.
        if url == "http://login.test/authorize":
            known = "sso=1" in cookie and "1" in sso
            to = "http://app.test/callback" if known else "http://login.test/signed" if not os.path.exists(os.path.join(out, "nobody")) else ""
            go = "<script>setTimeout(()=>location='%s',1500)</script>" % to if to else ""
            return self.answer("<title>Sign in</title><input aria-label=Password>" + go)
        if url == "http://login.test/signed":
            sso.add("1"); return self.answer("", 302, Location="http://app.test/callback", Set_Cookie="sso=1")
        self.answer("", 404)
corp = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Corporate)
threading.Thread(target=corp.serve_forever, daemon=True).start()
with open(os.path.join(out, "corp"), "w") as f: f.write(str(corp.server_address[1]))
def forget():
    import time
    while True:
        time.sleep(0.1)
        for name, who in (("forget-app", app), ("forget-sso", sso)):
            if os.path.exists(os.path.join(out, name)): who.clear(); os.remove(os.path.join(out, name))
threading.Thread(target=forget, daemon=True).start()
srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), H)
port = srv.server_address[1]
threading.Thread(target=listen, daemon=True).start()
with open(os.path.join(out, "port"), "w") as f: f.write(str(port))
srv.serve_forever()
PY
python3 "$PROJ/web.py" "$PROJ" & WEB_PID=$!
for _ in $(seq 1 50); do [[ -s "$PROJ/port" ]] && break; sleep 0.1; done
[[ -s "$PROJ/port" ]] || { echo "the web server did not start" >&2; exit 1; }

cat > "$PROJ/main.mh" <<'MH'
extension browser Chrome from "mhl.browser.playwright" {
    allowed_hosts: ["127.0.0.1"]
    timeout: 120s
}

tool Page {
    site(): string {
        return "http://127.0.0.1:" + env("SMOKE_PORT", sensitive: false)
    }

    /// The ref of the first element of the page whose line has the text.
    ref(name: string): string {
        var line = Chrome.snapshot().split("\n").filter((l) -> l.contains(name) && l.contains("[ref="))[0]
        return line.split("[ref=")[1].split("]")[0]
    }
}

workflow Smoke {
    step Open {
        Chrome.open(Page.site() + "/form")
    }
    step Act {
        log("submit=" + Chrome.type(Page.ref("Name"), "ana", submit: true))
        log("click=" + Chrome.click(Page.ref("Go")))
        log("shot=" + Chrome.screenshot("page.png", full_page: true))
    }
    step Sessions {
        Chrome.open(Page.site() + "/home")
        log("same=" + Chrome.snapshot())
        var other = Chrome with { session: "other" }
        other.open(Page.site() + "/home")
        log("other=" + other.snapshot())
        log("closed=${other.close()}")
    }
    step Blocked {
        try {
            Chrome.open(Page.site() + "/redirect")
        } catch (e) {
            log("redirect_error=${e}")
        }
        Chrome.open(Page.site() + "/leak")
        cmd.exec(["sleep", "3"])
        log("leak=" + Chrome.snapshot())
    }
}
MH

cat > "$PROJ/sso.mh" <<'MH'
extension browser Portal from "mhl.browser.playwright" {
    allowed_hosts: ["app.test", "login.test"]
    storage_state: ".auth/portal.json"
    login_pages: ["login.test"]
    timeout: 120s
}

workflow Login {
    step SignIn {
        log("saved=" + Portal.login("http://app.test/home", "http://app.test/home", wait: 60s))
    }
}

workflow Use {
    step Read {
        Portal.open("http://app.test/home")
        log("page=" + Portal.snapshot())
    }
}
MH

echo "==> project: $PROJ"
echo "==> mhl:     $MHL"
( cd "$PROJ" && "$MHL" extension install "$EXTENSION_SOURCE" --allow-unofficial && "$MHL" extension doctor && "$MHL" lint . )

OUT="$PROJ/run.out"
if ! ( cd "$PROJ" && TMPDIR="$PROJ/tmp" SMOKE_PORT="$(cat "$PROJ/port")" "$MHL" run main.mh ) >"$OUT" 2>&1; then
  echo "--- mhl run failed ---"; cat "$OUT"; exit 1
fi
echo "--- run output ---"; cat "$OUT"

# Each a command of its own: the login outlives the one that made it. The window
# of the first is a real one, and closes by itself.
sso() {
  ( cd "$PROJ" && TMPDIR="$PROJ/tmp" HTTP_PROXY="http://ana:smoke-proxy-pw@127.0.0.1:$(cat "$PROJ/corp")" \
    "$MHL" run sso.mh --workflow "$1" ) >"$PROJ/$2.out" 2>&1 || true
  echo "--- $2 ---"; cat "$PROJ/$2.out"
}
forget() { touch "$PROJ/forget-$1"; while [[ -e "$PROJ/forget-$1" ]]; do sleep 0.1; done; }
sso Use nologin
sso Login login
sso Use saved
forget app
sso Use renewed
forget app; forget sso; touch "$PROJ/nobody"
sso Use expired
echo "--- requests ---"; cat "$PROJ/requests.log"

fails=()
has() { grep -qF -- "$1" "$OUT" || fails+=("$2"); }
has 'Page Title: Hello ana' "type with submit did not reach the page"
has 'Page Title: Clicked'   "click did not reach the page"
has 'cookie: who=ana'       "the session lost its cookie"
has 'cookie: none'          "another session saw the cookie, or did not open"
has 'closed=true'           "close() did not close the other session"
has 'refused, not in allowed_hosts: localhost' "a redirect to another host did not fail open()"
has 'Page Title: Leak tried' "the leak page did not run"
[[ "$(head -c 4 "$PROJ/page.png" | tail -c 3)" == "PNG" ]] || fails+=("screenshot() wrote no PNG")
in_run() { grep -qF -- "$2" "$PROJ/$1.out" || fails+=("$3"); }
in_run nologin 'there is no saved login at'  "open without a saved login did not say so"
in_run login   'saved=.auth/portal.json'     "login() did not save the login"
in_run saved   'Signed in as ana'            "the saved login was not used"
in_run renewed 'Signed in as ana'            "an SSO that renews the login by itself was not waited for"
in_run expired 'login expired: the browser was sent to sign in at login.test' "an expired login was not reported"
grep -q 'Password' "$PROJ/expired.out"       && fails+=("the login page was shown")
grep -q 'smoke-proxy-pw' "$PROJ"/*.out       && fails+=("the proxy's password reached the output")
[[ "$(ls -l "$PROJ/.auth/portal.json" 2>/dev/null)" == -rw-------* ]] || fails+=("the saved login is not private")
grep -q '^localhost ' "$PROJ/requests.log" && fails+=("a host outside allowed_hosts was reached")
grep -q '^udp' "$PROJ/requests.log"        && fails+=("WebRTC went around the proxy")
[[ -z "$(ls "$PROJ/tmp" | grep '^mhl-browser-' || true)" ]] || fails+=("a session's directory was left behind")
# Its processes carry the session's directory in their command line.
sleep 1
LEFT="$(ps -axo pid=,command= | grep -F "$PROJ/tmp/" | grep -v grep || true)"
[[ -z "$LEFT" ]] || fails+=("processes left running: $LEFT")

if [[ ${#fails[@]} -eq 0 ]]; then
  echo "PASS — page kept between steps, SSO login saved and used through a proxy, sessions apart, other hosts blocked, nothing left behind"
else
  printf 'FAIL:\n'; printf '  - %s\n' "${fails[@]}"
  exit 1
fi

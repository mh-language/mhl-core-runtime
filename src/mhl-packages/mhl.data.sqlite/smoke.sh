#!/usr/bin/env bash
# smoke.sh — end-to-end check for the mhl-sql-sqlite extension.
#
#   make smoke          # builds bin/ and runs this
#   ./smoke.sh          # assumes `make build` already ran
#
# No external service needed — SQLite is a local file. Override the runtime
# with:  MHL=/path/to/mhl ./smoke.sh
# EXTENSION_SOURCE can select a release archive URL (including #sha256=...).
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/.." && pwd)"

MHL="${MHL:-}"
if [[ -z "$MHL" ]]; then
  for cand in "$ROOT/.dist/mhl" "$(command -v mhl 2>/dev/null || true)"; do
    [[ -x "$cand" ]] && MHL="$cand" && break
  done
fi
[[ -x "$MHL" ]] || { echo "no mhl binary found — install mhl-core-runtime or set MHL=" >&2; exit 1; }
if [[ -z "${EXTENSION_SOURCE:-}" ]]; then
  [[ -x "$HERE/bin/mhl-sql-sqlite" ]] || { echo "bin/mhl-sql-sqlite missing — run: make build" >&2; exit 1; }
fi
EXTENSION_SOURCE="${EXTENSION_SOURCE:-$HERE}"

PROJ="$(mktemp -d "${TMPDIR:-/tmp}/mhl-sql-sqlite-smoke.XXXXXX")"
PROBE="$PROJ/wire.jsonl"
DB="$PROJ/data/demo.db"
trap 'rm -rf "$PROJ"' EXIT

# 1. read_only: false — the file and data/ are created; DDL + DML go through.
cat > "$PROJ/setup.mh" <<EOF
extension data Migrate {
    path: "$DB"
    read_only: false
    log: "$PROBE"
}

pipeline Setup {
    step schema {
        var n = Migrate.execScript("CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT NOT NULL, org TEXT, score REAL, active INTEGER, tags JSON); INSERT INTO people (name, org, score, active, tags) VALUES ('Ana', 'acme', 91.5, 1, json_array('lead', 'eu')), ('Bia', 'acme', 70, 1, json_array()), ('Caio', 'zeta', 55, 0, json_array('ops'));")
        log("script=\${n}")
    }
    step row {
        var m = Migrate.exec("INSERT INTO people (name, org, score, active) VALUES (\$1, \$2, \$3, \$4)", "Duda", "zeta", 80, true)
        log("exec=\${m}")
    }
}
EOF

# 2. read_only (default) — reads, with \$N and ?N parameters.
cat > "$PROJ/main.mh" <<EOF
extension data Db {
    path: "$DB"
    log: "$PROBE"
}

pipeline Q {
    step rows {
        var acme = Db.query("SELECT name, org, score, tags FROM people WHERE org = \$1 ORDER BY name", "acme")
        log(acme)
    }
    step one {
        var top = Db.queryRow("SELECT name, score FROM people ORDER BY score DESC LIMIT 1")
        log(top)
    }
    step none {
        var nobody = Db.queryRow("SELECT name FROM people WHERE org = ?1", "nope")
        log(nobody)
    }
    step scalar {
        var n = Db.queryValue("SELECT count(*) FROM people WHERE active = ?1", true)
        log(n)
    }
}
EOF

# 3. A write through query() under read_only must fail inside SQLite.
cat > "$PROJ/write.mh" <<EOF
extension data Db {
    path: "$DB"
}
pipeline W {
    step nope {
        var r = Db.query("INSERT INTO people (name) VALUES ('mallory') RETURNING id")
        log(r)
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

diagnose() {
  echo "--- smoke diagnostics ---" >&2
  for output in "$PROJ"/*.out "$PROBE"; do
    if [[ -f "$output" ]]; then
      echo "--- $output ---" >&2
      cat "$output" >&2 || true
    fi
  done
}

run() {  # run <file.mh> <out>
  if ! ( cd "$PROJ" && "$MHL" run "$1" ) >"$2" 2>&1; then
    echo "--- mhl run $1 failed ---" >&2
    diagnose
    exit 1
  fi
}

SOUT="$PROJ/setup.out"; run setup.mh "$SOUT"
echo "--- setup ---"; cat "$SOUT"
OUT="$PROJ/run.out"; run main.mh "$OUT"
echo "--- reads ---"; cat "$OUT"

WOUT="$PROJ/write.out"
set +e
( cd "$PROJ" && "$MHL" run write.mh ) >"$WOUT" 2>&1
wrc=$?
set -e
echo "--- write attempt (rc=$wrc) ---"; cat "$WOUT"
echo "--- wire trace ($PROBE) ---"; cat "$PROBE" 2>/dev/null || true

fails=()
[[ -f "$DB" ]]                         || fails+=("the database file (and its parent dir) was never created")
grep -q 'script=3'                     "$SOUT" || fails+=("execScript did not report 3 affected rows")
grep -q 'exec=1'                       "$SOUT" || fails+=("exec did not report 1 affected row")
grep -q '"name":"Ana"'                 "$OUT" || fails+=("query did not return the Ana row as an object")
grep -q '"score":91.5'                 "$OUT" || fails+=("REAL score not rendered")
grep -q '\["lead","eu"\]'              "$OUT" || fails+=("JSON tags not rendered as a nested array")
grep -qx 'null'                        "$OUT" || fails+=("queryRow with no match did not print null")
grep -qx '3'                           "$OUT" || fails+=("queryValue(count active) != 3")
[[ "$wrc" -ne 0 ]]                            || fails+=("write via query() unexpectedly succeeded under read_only")
grep -qiE 'readonly|read-only'         "$WOUT" || fails+=("write rejection was not a read-only error")
grep -q '"ev":"init"'                  "$PROBE" || fails+=("extension never initialised")
grep -q '"op":"execScript"'            "$PROBE" || fails+=("no execScript recorded in the wire trace")

if [[ ${#fails[@]} -eq 0 ]]; then
  echo "PASS — DDL/DML round-trip, DQL reads (objects, REAL, JSON, \$1/?1); write rejected as read-only"
else
  printf 'FAIL:\n'; printf '  - %s\n' "${fails[@]}"
  diagnose
  exit 1
fi

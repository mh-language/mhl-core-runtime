#!/usr/bin/env bash
# smoke.sh — end-to-end check for the mhl-rag-sqlite-vec extension.
#
#   make smoke          # builds bin/ and runs this
#   ./smoke.sh          # assumes `make build` already ran
#
# No external service needed — the store is a local SQLite file, and the
# embeddings are literal 4-d vectors (no embedding model). Override the
# runtime with:  MHL=/path/to/mhl ./smoke.sh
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
  [[ -x "$HERE/bin/mhl-rag-sqlite-vec" ]] || { echo "bin/mhl-rag-sqlite-vec missing — run: make build" >&2; exit 1; }
fi
EXTENSION_SOURCE="${EXTENSION_SOURCE:-$HERE}"

PROJ="$(mktemp -d "${TMPDIR:-/tmp}/mhl-rag-sqlite-vec-smoke.XXXXXX")"
PROBE="$PROJ/wire.jsonl"
DB="$PROJ/data/rag.db"
trap 'rm -rf "$PROJ"' EXIT

# 1. Ingest — the file, data/ and the collection are created on first use.
cat > "$PROJ/ingest.mh" <<EOF
extension rag Docs {
    path: "$DB"
    dimensions: 4
    filterable: { source: "text", year: "integer" }
    log: "$PROBE"
}

pipeline Ingest {
    step batch {
        var n = Docs.upsertMany([
            { id: "handbook#0", embedding: [1, 0, 0, 0], text: "Vacation requests go through the portal.", metadata: { source: "handbook.md", year: 2024 } },
            { id: "handbook#1", embedding: [0.9, 0.1, 0, 0], text: "Expenses are reimbursed monthly.", metadata: { source: "handbook.md", year: 2025 } },
            { id: "faq#0", embedding: [0.8, 0.2, 0, 0], text: "The office opens at 9.", metadata: { source: "faq.md", year: 2025, tags: ["office"] } },
            { id: "old#0", embedding: [0, 0, 1, 0], text: "Deprecated policy.", metadata: { source: "old.md", year: 2019 } }
        ])
        log("batch=\${n}")
    }
    step one {
        var isNew = Docs.upsert("faq#1", [0, 1, 0, 0], "Parking is free.", { source: "faq.md", year: 2026 })
        var replaced = Docs.upsert(id: "faq#1", embedding: [0, 1, 0, 0], text: "Parking is free on weekends.", metadata: { source: "faq.md", year: 2026 })
        log("upsert=\${isNew} replace=\${replaced}")
    }
    step prune {
        var gone = Docs.deleteWhere({ year: { lt: 2020 } })
        log("pruned=\${gone}")
    }
}
EOF

# 2. Query — read_only, and no shape: the recorded one is adopted.
cat > "$PROJ/query.mh" <<EOF
extension rag Docs {
    path: "$DB"
    read_only: true
    log: "$PROBE"
}

pipeline Ask {
    step nearest {
        var hits = Docs.search([1, 0, 0, 0], 2)
        log(hits.map((h) -> h.id))
        log(hits[0])
    }
    step filtered {
        var faq = Docs.search([1, 0, 0, 0], k: 1, filter: { source: "faq.md" })
        log("faq=\${faq[0].id}")
        var recent = Docs.search([1, 0, 0, 0], k: 10, filter: { year: { gte: 2025 }, source: ["handbook.md", "faq.md"] })
        log(recent.map((h) -> h.id))
    }
    step close {
        // cosine distances from [1,0,0,0]: handbook#0 0, handbook#1 ~0.006,
        // faq#0 ~0.03, faq#1 1 — so 0.1 keeps three.
        var near = Docs.search([1, 0, 0, 0], k: 10, max_distance: 0.1)
        log("near=\${near.size()}")
    }
    step reads {
        var c = Docs.get("faq#1")
        log("get=\${c.text}")
        var none = Docs.get("nope")
        log("missing=\${none}")
        var all = Docs.count()
        var faqs = Docs.count({ source: "faq.md" })
        log("count=\${all} faqs=\${faqs}")
        log(Docs.info())
    }
}
EOF

# 3. A write through a read_only declaration must fail.
cat > "$PROJ/write.mh" <<EOF
extension rag Docs {
    path: "$DB"
    read_only: true
}
pipeline W {
    step nope {
        var gone = Docs.delete("handbook#0")
    }
}
EOF

# 4. An embedding of the wrong length must fail, naming the dimensions.
cat > "$PROJ/dims.mh" <<EOF
extension rag Docs {
    path: "$DB"
}
pipeline D {
    step nope {
        var hits = Docs.search([1, 0, 0])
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

fail_run() {  # fail_run <file.mh> <out> — must exit non-zero
  set +e
  ( cd "$PROJ" && "$MHL" run "$1" ) >"$2" 2>&1
  local rc=$?
  set -e
  echo "--- $1 (rc=$rc, must fail) ---"; cat "$2"
  return $(( rc == 0 ))
}

IOUT="$PROJ/ingest.out"; run ingest.mh "$IOUT"
echo "--- ingest ---"; cat "$IOUT"
QOUT="$PROJ/query.out"; run query.mh "$QOUT"
echo "--- query ---"; cat "$QOUT"
WOUT="$PROJ/write.out"; wfailed=0; fail_run write.mh "$WOUT" && wfailed=1
DOUT="$PROJ/dims.out"; dfailed=0; fail_run dims.mh "$DOUT" && dfailed=1
echo "--- wire trace ($PROBE) ---"; cat "$PROBE" 2>/dev/null || true

fails=()
[[ -f "$DB" ]]                                     || fails+=("the database file (and its parent dir) was never created")
grep -q 'batch=4'                          "$IOUT" || fails+=("upsertMany did not report 4 new ids")
grep -q 'upsert=true replace=false'        "$IOUT" || fails+=("upsert did not report new, then replaced")
grep -q 'pruned=1'                         "$IOUT" || fails+=("deleteWhere(year < 2020) did not delete 1 chunk")
grep -q '\["handbook#0","handbook#1"\]'    "$QOUT" || fails+=("search did not return the two nearest, nearest first")
grep -q '"text":"Vacation requests go through the portal."' "$QOUT" || fails+=("a hit did not carry its text")
grep -q '"metadata":{"source":"handbook.md","year":2024}'   "$QOUT" || fails+=("a hit did not carry its metadata object")
grep -q 'faq=faq#0'                        "$QOUT" || fails+=("the source filter did not pick the nearest faq chunk")
grep -q '\["handbook#1","faq#0","faq#1"\]' "$QOUT" || fails+=("year >= 2025 + source in [...] did not filter before ranking")
grep -q 'near=3'                           "$QOUT" || fails+=("max_distance did not drop the farther chunks")
grep -q 'get=Parking is free on weekends.' "$QOUT" || fails+=("get did not return the replaced text")
grep -q 'missing=null'                     "$QOUT" || fails+=("get of a missing id was not null")
grep -q 'count=4 faqs=2'                   "$QOUT" || fails+=("count (all, filtered) != 4, 2")
grep -q '"dimensions":4'                   "$QOUT" || fails+=("info did not report the adopted dimensions")
grep -q '"sqlite_vec":"v0.1.9"'            "$QOUT" || fails+=("info did not report the linked sqlite-vec version")
[[ "$wfailed" -eq 1 ]]                             || fails+=("a delete through read_only unexpectedly succeeded")
grep -q 'read_only: true'                  "$WOUT" || fails+=("the read-only refusal did not say why")
[[ "$dfailed" -eq 1 ]]                             || fails+=("a 3-d query against a 4-d collection unexpectedly succeeded")
grep -q 'expected 4 numbers'               "$DOUT" || fails+=("the dimension error did not name the dimensions")
grep -q '"ev":"init"'                      "$PROBE" || fails+=("extension never initialised")
grep -q '"op":"upsertMany"'                "$PROBE" || fails+=("no upsertMany recorded in the wire trace")
grep -q 'Vacation'                         "$PROBE" && fails+=("the wire trace leaked chunk text")

if [[ ${#fails[@]} -eq 0 ]]; then
  echo "PASS — ingest (batch, upsert/replace, deleteWhere), KNN search (filters, k, max_distance), get/count/info read-only; read-only write and wrong dimensions rejected"
else
  printf 'FAIL:\n'; printf '  - %s\n' "${fails[@]}"
  diagnose
  exit 1
fi

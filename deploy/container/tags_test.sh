#!/usr/bin/env bash
# Checks tags.sh.
set -euo pipefail
cd "$(dirname "$0")"

released=$'v2.9.1\nv3.9.0\nv3.10.0\nv3.10.1\nv3.11.0-beta.1\nstudio-v9.0.0\nv10.0'
failures=0
expect() { # expect <version> <tags>
  got=$(./tags.sh "$1" <<<"$released" | paste -sd' ' -)
  if [ "$got" != "$2" ]; then echo "FAIL $1: want [$2], got [$got]"; failures=1; fi
}
expect 3.10.1 "3.10.1 3.10 3 latest"
expect v3.10.1 "3.10.1 3.10 3 latest"
expect 3.10.0 "3.10.0"
expect 3.9.0 "3.9.0 3.9"
expect 2.9.1 "2.9.1 2.9 2"
expect 3.11.0 "3.11.0 3.11 3 latest"
expect 3.11.0-beta.1 "3.11.0-beta.1"
if ./tags.sh main </dev/null 2>/dev/null; then echo "FAIL main: accepted"; failures=1; fi
[ "$failures" = 0 ] && echo "tags.sh ok"
exit "$failures"

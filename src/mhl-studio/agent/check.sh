#!/bin/sh
# Lints and tests the studio's chat agent with the vendored runtime, no model:
#   agent/check.sh [path/to/mhl]
set -eu
here=$(cd "$(dirname "$0")" && pwd)
mhl=${1:-$(ls "$here"/../src-tauri/binaries/mhl-* | head -1)}
repo=$(mktemp -d)
trap 'rm -rf "$repo"' EXIT
"$mhl" lint "$here"
MHL_STUDIO_CLAUDE="$here/fake-claude.sh" CHAT_TEST_REPO="$repo" CHAT_TEST_MHL="$mhl" "$mhl" test "$here/chat.mh"

#!/usr/bin/env bash
# Prints the image tags release X.Y.Z publishes, one per line, given every
# release tag of the repository on stdin:
#
#   git tag -l 'v*' | ./tags.sh 3.17.0      # 3.17.0 3.17 3 latest
#
# A floating tag (3.17, 3, latest) goes only to the newest stable release it
# covers, so rebuilding an old one never moves it back. A prerelease gets its
# exact tag alone.
set -euo pipefail

version=${1#v}
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || { echo "not a release version: $1" >&2; exit 2; }
stable=$(sed -nE 's/^v([0-9]+\.[0-9]+\.[0-9]+)$/\1/p')

echo "$version"
[[ $version == *-* ]] && exit 0

newest() { # newest <prefix>: is $version the newest stable release under it?
  [ "$(printf '%s\n' "$stable" "$version" | awk -v p="$1" 'index($0, p) == 1 && $0 != ""' | sort -V | tail -n1)" = "$version" ]
}
minor=${version%.*}
major=${minor%.*}
if newest "$minor."; then echo "$minor"; fi
if newest "$major."; then echo "$major"; fi
if newest ""; then echo latest; fi

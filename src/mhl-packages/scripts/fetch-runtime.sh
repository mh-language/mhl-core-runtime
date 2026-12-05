#!/usr/bin/env bash
# Download the latest released mhl runtime (linux/amd64) into .dist/mhl, the
# runtime a bundle is tested with and that release.json records.
#
# The monorepo's releases also carry studio-v* and packages-v* tags, which hold
# no runtime binary, so only v* tags count. Like install.sh: the newest stable
# runtime release, or the newest beta when no stable one exists. A released
# runtime, not src/mhl-runtime: release.json's compatibility claim has to name a
# version users can install. Needs GH_TOKEN.
set -euo pipefail

repo=mh-language/mhl-core-runtime
mkdir -p .dist
tag=$(gh release list --repo "$repo" --exclude-drafts --limit 100 \
  --json tagName,isPrerelease \
  -q '[.[] | select(.tagName | test("^v[0-9]"))] | (map(select(.isPrerelease | not)) + .)[0].tagName // empty')
[ -n "$tag" ] || { echo "fetch-runtime: no v* runtime release in $repo" >&2; exit 1; }
gh release download "$tag" --repo "$repo" \
  --pattern 'mhl-*-linux-amd64.tar.gz' --dir .dist --clobber
tar -xzf .dist/mhl-*-linux-amd64.tar.gz -C .dist mhl
chmod +x .dist/mhl
.dist/mhl version

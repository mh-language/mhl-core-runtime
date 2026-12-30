#!/usr/bin/env bash
# Cuts an official-extensions release: checks what
# .github/workflows/packages-release.yml will check, runs the packages' fast
# checks, then pushes a packages-vX.Y.Z tag. The push triggers that workflow,
# which reruns packages.yml (tests, six-platform archives, release.json, the
# smoke of the packages that need no service) and publishes the bundle to a
# GitHub Release, never marked "Latest". Nothing is built for release or
# published from this machine.
#
# The bundle version is only the tag; each package keeps its own version in
# extension.mh and src/main.go / Cargo.toml, which must agree (checked here). The
# one file a release changes is CHANGELOG.md next to this script: the tag is
# refused unless it has a "## X.Y.Z" section, which becomes the release notes.
#   ./release.sh --bump 1.0.0   # "## Unreleased" becomes "## 1.0.0 — <today>"
#                               # under a fresh, empty "## Unreleased" (no commit)
# then review, commit and push, and run ./release.sh 1.0.0.
#
# Usage:
#   ./release.sh 1.0.0             # tags packages-v1.0.0 and pushes it
#   ./release.sh 1.1.0-beta.1      # prerelease (GitHub marks it as such)
#   ./release.sh 1.0.0 --dry-run   # run every check, don't tag or push
#
# Neither this script nor CI runs Docker: run `make integration` locally first
# (README.md, "Build and test locally"). The packages are versioned on their own,
# independent of the language (vX.Y.Z), the VS Code extension (extensions-vX.Y.Z)
# and mhl studio (studio-vX.Y.Z).

set -euo pipefail

REMOTE="origin"
MAIN_BRANCH="main"
TAG_PREFIX="packages-v"
WORKFLOW_URL="https://github.com/mh-language/mhl-core-runtime/actions/workflows/packages-release.yml"

info() { printf 'release: %s\n' "$1"; }
die() { printf 'release: error: %s\n' "$1" >&2; exit 1; }
need_cmd() { command -v "$1" >/dev/null 2>&1 || die "missing required command: $1"; }

version=""
bump=""
dry_run=0
while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run) dry_run=1 ;;
    --bump)
      shift
      [ $# -gt 0 ] || die "--bump needs a version, e.g. --bump 1.0.0"
      bump="$1"
      ;;
    -h|--help)
      sed -n '2,26p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    v*|"$TAG_PREFIX"*) die "pass the bare version (e.g. 1.0.0), not a tag: $1" ;;
    [0-9]*.*.*) version="$1" ;;
    *) die "unexpected argument: $1" ;;
  esac
  shift
done

need_cmd git
need_cmd python3

cd "$(dirname "${BASH_SOURCE[0]}")"
[ -f scripts/package_release.py ] && [ -f CHANGELOG.md ] \
  || die "release.sh must stay in src/mhl-packages (no scripts/package_release.py or CHANGELOG.md next to it)"

# The tag format (strict SemVer after the prefix) has one definition: package_release.py's.
check_version() {
  python3 scripts/package_release.py check-tag "$TAG_PREFIX$1" 2>/dev/null \
    || die "version must look like 1.2.3 or 1.2.3-beta.1 (got: $1)"
}

# has_section VERSION: CHANGELOG.md has a "## VERSION" heading (optionally
# "## [VERSION]", followed by " — date" or nothing).
has_section() {
  local pattern
  pattern="$(printf '%s' "$1" | sed 's/[.+]/\\&/g')"
  grep -Eq "^## \[?${pattern}\]?([[:space:]]|$)" CHANGELOG.md
}

# --- bump: turn "## Unreleased" into this version's section, then stop -------
if [ -n "$bump" ]; then
  [ -z "$version" ] || die "--bump takes the version itself; don't also pass $version"
  case "$bump" in v*|"$TAG_PREFIX"*) die "pass the bare version (e.g. 1.0.0), not a tag: $bump" ;; esac
  check_version "$bump"
  has_section "$bump" && die "CHANGELOG.md already has a \"## $bump\" section"
  grep -q '^## Unreleased[[:space:]]*$' CHANGELOG.md || die "CHANGELOG.md has no \"## Unreleased\" section"
  # Only non-blank lines between "## Unreleased" and the next "## " count.
  awk '/^## Unreleased[[:space:]]*$/ { f = 1; next } /^## / { f = 0 } f && NF { n++ } END { exit n == 0 }' \
    CHANGELOG.md || die "\"## Unreleased\" is empty; nothing to release"
  today="$(date +%Y-%m-%d)"
  awk -v heading="## $bump — $today" '
    !done && /^## Unreleased[[:space:]]*$/ { print; print ""; print heading; done = 1; next }
    { print }
  ' CHANGELOG.md > CHANGELOG.md.tmp && mv CHANGELOG.md.tmp CHANGELOG.md
  info "CHANGELOG.md: \"## Unreleased\" is now \"## $bump — $today\" (a new, empty \"## Unreleased\" is above it)"
  info "review, commit and push, then run ./release.sh $bump"
  exit 0
fi

[ -n "$version" ] || die "usage: ./release.sh X.Y.Z[-prerelease] [--dry-run] | --bump X.Y.Z"
check_version "$version"
tag="$TAG_PREFIX$version"

need_cmd make
need_cmd go
need_cmd cargo

# --- preflight: the tag must point at what is on origin/main ------------------
branch="$(git rev-parse --abbrev-ref HEAD)"
[ "$branch" = "$MAIN_BRANCH" ] || die "on branch '$branch', expected '$MAIN_BRANCH'"

[ -z "$(git status --porcelain)" ] || die "working tree is dirty; commit or stash first"

# The release workflow publishes this section as the release notes.
has_section "$version" \
  || die "CHANGELOG.md has no \"## $version\" section — run: ./release.sh --bump $version (then commit and push)"

info "fetching $REMOTE"
git fetch --quiet "$REMOTE" "$MAIN_BRANCH" --tags

[ "$(git rev-parse HEAD)" = "$(git rev-parse "$REMOTE/$MAIN_BRANCH")" ] \
  || die "local $MAIN_BRANCH is not in sync with $REMOTE/$MAIN_BRANCH (pull/push first)"

if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
  die "tag $tag already exists locally — bump the version (./release.sh --bump X.Y.Z)"
fi
if git ls-remote --exit-code --tags "$REMOTE" "refs/tags/$tag" >/dev/null 2>&1; then
  die "tag $tag already exists on $REMOTE — bump the version (./release.sh --bump X.Y.Z)"
fi

# --- the packages' fast checks (packages.yml runs them again, plus the
# six-platform archives and the hermetic smoke) ------------------------------
info "release tooling tests"
python3 -m unittest discover -s scripts -p 'test_*.py'
info "package versions (extension.mh vs src/main.go / Cargo.toml)"
python3 scripts/package_release.py check-versions
python3 scripts/third_party_notices.py --check
info "make vet test"
make vet test

[ -z "$(git status --porcelain)" ] \
  || die "the checks changed tracked files (see git status); commit the result first"

# --- tag & push ---------------------------------------------------------------
if [ "$dry_run" -eq 1 ]; then
  info "dry run: $tag would be released; not tagging or pushing"
  exit 0
fi

info "tagging $tag"
git tag -a "$tag" -m "Official extensions $version"

info "pushing $tag to $REMOTE"
git push "$REMOTE" "$tag"

info "done. watch the release build:"
info "  $WORKFLOW_URL"

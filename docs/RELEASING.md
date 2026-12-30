# Releasing

This repository ships four products. Each has its own version, tag and `release.sh`:

| Product | Tag | Script | Version lives in | Published by | Published to |
|---|---|---|---|---|---|
| Language (`mhl` CLI) | `vX.Y.Z` | `src/mhl-runtime/release.sh` | the tag only (`mhl version` reads `git describe`) | `.github/workflows/release.yml` | GitHub Release (binaries, archives, checksums, a universal VSIX for `install.sh`), then the image `ghcr.io/mh-language/mhl` (`container.yml`) |
| VS Code extension | `extensions-vX.Y.Z` | `src/mhl-vscode/release.sh` | `package.json` and `package-lock.json` (`"mhlRuntime"` pins the bundled language release) | `.github/workflows/publish-extension.yml` | VS Marketplace and Open VSX |
| mhl studio | `studio-vX.Y.Z` | `src/mhl-studio/release.sh` | `tauri.conf.json`, `package.json`, `package-lock.json`, `Cargo.toml` | `.github/workflows/studio-release.yml` | GitHub Release, never marked "Latest" (unsigned installers) |
| Official extension packages | `packages-vX.Y.Z` | `src/mhl-packages/release.sh` | the tag only (each package's own version is in its `extension.mh`, `src/main.go` / `Cargo.toml`) | `.github/workflows/packages-release.yml` | GitHub Release, never marked "Latest" (one `.tar.gz` per package, `SHA256SUMS`, `release.json`) |

No script publishes anything from your machine. Each one does four things:

1. Runs the checks CI will run.
2. Refuses to go on unless the tree is clean and in sync with `origin/main`.
3. Refuses to go on unless `CHANGELOG.md` has the version's section.
4. Pushes the tag. GitHub Actions does the rest.

Every script takes `--dry-run`, which runs the checks and stops before tagging. Every script takes `-h` for its usage.

## Order, when releasing more than one

Release them in this order:

1. **Language first.** The extension bundles a *released* language version: its script refuses an `mhlRuntime` that is not a tag on `origin`. The studio's sidecar takes its version from `git describe` over the `v*` tags, so it reports the new version only once that tag exists.
2. **Extension next**, pinned to the new language tag (`--bump X.Y.Z --runtime vA.B.C`).
3. **Studio next.**
4. **Packages last.** CI tests them against the latest *released* runtime (`v*`, stable before beta), so they see the new language version only once its release is published.

Each product can also be released alone. The language never waits for the studio or the packages: their checks are not part of the language's release gate.

## Choosing the version

Read the product's `## Unreleased` section:

- **Fixed only** → patch (`1.14.0` → `1.14.1`).
- **Added**, or a **Changed** that keeps existing programs working → minor (`1.14.0` → `1.15.0`).
- A change that breaks an existing program or a published contract → think twice.
  - Language: major. Or minor, if the "Changed" entry tells users how to keep the old behaviour, as the stage-inputs change did.
  - Studio and extension (0.x): minor.
- **Prerelease**: `v1.15.0-beta.1`. Only the language, the studio and the packages take one. The extension's version must be plain `X.Y.Z`.

To list what changed since the last release:

```sh
git tag --sort=-creatordate | head            # latest tags of all four
git log --oneline v1.14.0..HEAD               # since a language tag
git log --oneline studio-v0.7.0..HEAD -- src/mhl-studio
git log --oneline extensions-v0.10.0..HEAD -- src/mhl-vscode
git log --oneline packages-v1.0.0..HEAD -- src/mhl-packages
```

The packages' first bundle from this repository has no `packages-v*` tag to compare with: the earlier ones are `v1.0.0-beta.1` to `v1.0.0-beta.3` in `mh-language/mhl-packages`. Continue that sequence (for example `1.0.0-beta.4` or `1.0.0`), and read its `## Unreleased` section instead.

## Before any release

- [ ] On `main`, clean tree, `git pull`. Every change is committed **and pushed**: the scripts compare `HEAD` with `origin/main`.
- [ ] `## Unreleased` in the product's `CHANGELOG.md` lists everything user-visible. Its section becomes the release notes.
- [ ] Docs reflect the change. The language reference is `docs/site/`, deployed on push by `page.yml`. Once a language release is out, update the versions written by hand there: the hero eyebrow of `index.html`, the version and date in `why-mhl.html`, the pills and the *Latest* column of `ecosystem.html`, and the image tags of `Docs-Servers.dc.html` (`#image`, `#container-stdio`), the root `README.md` (which is also the package page on ghcr.io) and `deploy/container/kubernetes.yaml`, these once `actions.py image X.Y.Z` passes. Skills pass: `MHL=src/mhl-runtime/dist/mhl skills/check.sh`. The copy that `mhl init` embeds in the binary (`src/mhl-runtime/internal/scaffold/skills`) matches `skills/`. After editing a skill, run `make sync-skills` in `src/mhl-runtime` and commit the result; otherwise `make test` fails, and with it `release.sh`.
- [ ] For a language release, `make regress` in `src/mhl-runtime` passes: this tree behaves like the last `v*` release on every program of the repository, its skills and its site. A difference that is meant (an announced fix, a new message) is an `INTENDED` entry in `tools/regress/regress.py`, next to its CHANGELOG line. `release.sh` does not run it: it takes a few minutes and runs locally only.

## 1. Language — `vX.Y.Z`

```sh
cd src/mhl-runtime
./release.sh --bump v1.15.0
#   CHANGELOG.md (repo root): "## Unreleased" → "## 1.15.0 — <today>",
#   with a fresh, empty "## Unreleased" above it. Nothing else changes.
git diff ../../CHANGELOG.md               # review
git commit -am "chore(release): 1.15.0"
git push
./release.sh v1.15.0 --dry-run            # optional: the checks only
./release.sh v1.15.0
```

`./release.sh v1.15.0` refuses unless every one of these holds:

- you are on `main`;
- the tree is clean;
- `CHANGELOG.md` has `## 1.15.0`;
- local `main` equals `origin/main`;
- the tag doesn't exist yet.

Then it runs CI's checks in order: `go vet`, `make build`, `make test` and `make functional-test`. Last, it runs `make verify-release`, a cross-compile dry run that you can skip with `--no-verify-release`. When all pass, it pushes the tag.

**Watch:** https://github.com/mh-language/mhl-core-runtime/actions/workflows/release.yml

**Verify:**

```sh
gh release view v1.15.0                   # assets: archives per OS, checksums, VSIX
curl -fsSL https://raw.githubusercontent.com/mh-language/mhl-core-runtime/main/install.sh | MHL_VERSION=1.15.0 sh
mhl version                               # reports v1.15.0
docker run --rm ghcr.io/mh-language/mhl:1.15.0 version        # and 1.15.0-full
```

The workflow's last job, `image`, calls `container.yml` after the release is out. If it fails, the release stands: fix the cause on `main`, then retry on GitHub: Actions → "Container image" → "Run workflow", branch `main`, tag `v1.15.0` (or `gh workflow run container.yml -f tag=v1.15.0`). It takes the Dockerfile from `main` and the binary from the release. The same run rebuilds an old release on a patched Debian base; floating tags (`1.15`, `1`, `latest`) never move back to it. Releases up to v3.16.0 cannot be published this way: they fail its smoke.

`python3 .agent/actions.py image 1.15.0` checks both variants on both platforms without Docker or a login, so it also fails while the package is private.

The first time only: GHCR may create the package private. Make it public in the organization's package settings.

## 2. VS Code extension — `extensions-vX.Y.Z`

```sh
cd src/mhl-vscode
./release.sh --bump 0.11.0 --runtime v1.15.0
#   package.json + package-lock.json → 0.11.0, "mhlRuntime" → v1.15.0,
#   CHANGELOG.md: "## Unreleased" → "## 0.11.0" (no date, no new "## Unreleased")
git diff                                   # review
git commit -am "chore(release): extension 0.11.0"
git push
./release.sh 0.11.0 --dry-run              # optional
./release.sh 0.11.0
```

- Leave out `--runtime` to keep the bundled language version. The bump then prints the latest local `v*` tag, in case you meant to pin it.
- The script checks the following, and only then pushes the tag:
  - package.json, package-lock.json and CHANGELOG.md agree;
  - the tree is clean and in sync with `origin/main`;
  - `mhlRuntime` is a tag on `origin` (so release the language first).

  Before pushing, it packages the universal VSIX and the one for your platform with the workflow's pinned `vsce`. That needs `go`, which builds the bundled runtime.
- The workflow builds one VSIX per platform plus a universal one. It publishes to the Marketplace through Trusted Publishing (OIDC: no token). It publishes to Open VSX with the `OPEN_VSX` secret. If you rename `publish-extension.yml`, update the Marketplace's Trusted Publishing policy, which names that file.
- **After release**, add `## Unreleased` back at the top of `src/mhl-vscode/CHANGELOG.md`. The bump doesn't recreate it.

**Watch:** https://github.com/mh-language/mhl-core-runtime/actions/workflows/publish-extension.yml

**Verify:** the Marketplace and Open VSX pages show the new version. In VS Code, update the extension and open a `.mh` file: diagnostics and completion come from the bundled `bin/mhl`, the pinned language version.

## 3. mhl studio — `studio-vX.Y.Z`

```sh
cd src/mhl-studio
./release.sh --bump 0.8.0
#   tauri.conf.json, package.json, package-lock.json, Cargo.toml → 0.8.0.
#   It does NOT touch CHANGELOG.md:
```

Edit `src/mhl-studio/CHANGELOG.md` by hand. Rename `## Unreleased` to `## 0.8.0` and add a fresh, empty `## Unreleased` above it. Then:

```sh
git diff                                   # review: four version files + CHANGELOG
git commit -am "chore(release): studio 0.8.0"
git push
./release.sh 0.8.0 --dry-run               # optional
./release.sh 0.8.0
```

- The script checks that the four files agree, that `## 0.8.0` exists, that the tree is clean and in sync, and that the tag is new.
- Then it runs `npm ci`, `npm run sidecar`, `npm run typecheck` and `npm test`. If those change a tracked file, it stops: commit the result first.
- CI also runs `cargo clippy`. Run it locally to avoid a red build: `cd src-tauri && cargo clippy --all-targets -- -D warnings && cargo test`.
- The workflow reruns studio.yml's checks, then builds the macOS, Windows and Linux installers on their own runners. That takes about 15–20 minutes. Each installer embeds the language runtime built for its target.
- It creates a **draft** release and publishes it only when every installer is uploaded. It never marks the release "Latest", which stays the language's. The installers are unsigned for now.

**Watch:** https://github.com/mh-language/mhl-core-runtime/actions/workflows/studio-release.yml

**Verify:** `gh release view studio-v0.8.0`, and the download page (`docs/site/download.html`, which reads the GitHub releases API) offers it.

## 4. Official extension packages — `packages-vX.Y.Z`

The packages' CI runs no Docker, so first run the service integration locally. It needs Docker and an `mhl` binary, ideally the latest released one, which is what CI tests against:

```sh
cd src/mhl-packages
make release
python3 scripts/package_release.py prepare --runtime /path/to/mhl
make integration MHL=/path/to/mhl
#   starts every docker-compose service, runs the live-database tests and every
#   package's smoke through the runtime, then removes the containers and volumes
```

Then:

```sh
./release.sh --bump 1.0.0
#   CHANGELOG.md (src/mhl-packages): "## Unreleased" → "## 1.0.0 — <today>",
#   with a fresh, empty "## Unreleased" above it. Nothing else changes.
git diff CHANGELOG.md                      # review
git commit -am "chore(release): packages 1.0.0"
git push
./release.sh 1.0.0 --dry-run               # optional
./release.sh 1.0.0
```

- The bundle's version is only the tag. A package that changed needs its own version bumped by hand first: in `extension.mh`, and in `extVersion` in `src/main.go` (Rust: `version` in `Cargo.toml`).
- The script checks that `## 1.0.0` exists, that the tree is clean and in sync, and that the tag is new. Then it runs the release-tooling tests, `package_release.py check-versions` (each manifest agrees with its source) and `make vet test`. It needs `go`, `cargo` and `python3`.
- The workflow reruns packages.yml's checks for the tagged commit. They cover the six-platform archives, `release.json` and the smoke of the packages that need no service. It then publishes exactly those artifacts, with the version's CHANGELOG section and the package table as the release notes.
- A package that the latest released runtime cannot load fails the release. Its `smoke.sh` exits 77, which CI on `main` only reports as a skip. For example, `mhl.a2a` needs a runtime newer than v2.3.0, so release that runtime first.
- The release is never marked "Latest", which stays the language's. A prerelease version also gets GitHub's prerelease flag. The workflow refuses to replace an existing release.

**Watch:** https://github.com/mh-language/mhl-core-runtime/actions/workflows/packages-release.yml

**Verify:** `gh release view packages-v1.0.0`. It should have one `.tar.gz` per package, `SHA256SUMS` and `release.json`. Then install one package from it:

```sh
mhl extension install 'https://github.com/mh-language/mhl-core-runtime/releases/download/packages-v1.0.0/mhl-store-sqlite.tar.gz#sha256=<its SHA256SUMS entry>'
mhl extension doctor
```

### Listing a release in the runtime

`mhl extension install <id>` installs the packages the runtime lists in `src/mhl-runtime/internal/extension/official/extensions.json`: every package of one `packages-v*` release. Nothing ships them: the list only says which version `install` fetches. The runtime has no MCP or A2A client of its own, so its tests and samples run against the listed `mhl.mcp` and `mhl.a2a` (the Makefile's `OFFICIAL_TEST_IDS`). To list a new packages release:

1. In `src/mhl-runtime`, run `make official-list TAG=packages-vX.Y.Z`. It lists every package of that release, each with its archive and the `#sha256=` its `release.json` gives, after checking it against its `SHA256SUMS`; a package new in the release is added. Then it downloads the tests' packages into `dist/official-extensions`, which checks their bytes against those hashes. It refuses, and writes nothing, when the release lacks a listed package (a project installing it by id would lose it) or its files disagree. It leaves `kinds` alone: edit it by hand only when a package serves a new declaration kind that no other official package serves, since `kinds` names the one package a declaration without `from` is told to install.
2. Run `make test` and `make functional-test` in `src/mhl-runtime`. They run against the new packages. The gate downloads them too: its cache key is the list's hash.
3. Add an entry under the language's `## Unreleased`. Then the next language release lists the new version.

A project that wants a version before that installs it by URL.

## When something goes wrong

| Refusal | Fix |
|---|---|
| `working tree is dirty` | Commit or stash. |
| `local main is not in sync with origin/main` | Run `git pull` or `git push`. The tag must point at what is on GitHub. |
| `CHANGELOG.md has no "## X.Y.Z" section` | Run the product's `--bump`. For the studio, also rename the CHANGELOG heading by hand. |
| `"## Unreleased" is empty; nothing to release` | Write the CHANGELOG entries first. |
| extension: `mhlRuntime … is not a tag on origin` | Release the language first, or pin an existing tag with `--bump X.Y.Z --runtime vA.B.C`. |
| studio: `… says A but tauri.conf.json says B` | Run `./release.sh --bump <version>` again. |
| packages: `<package>: manifest version differs from binary source` | Make that package's `extension.mh` version and its `src/main.go` `extVersion` (or `Cargo.toml` `version`) agree, then commit. |
| packages workflow: `Release already exists` | That version is taken. Bump to the next one. |
| `tag … already exists` | That version is taken. Bump to the next one. |

If the workflow fails **after the tag was pushed** (when only the language's `image` job failed, keep the tag and retry the image: section 1):

- **Nothing was published yet** (the release has no assets, or the studio's is still a draft):
  1. Fix the problem on `main`.
  2. Delete the tag: `git push origin :refs/tags/<tag> && git tag -d <tag>`.
  3. Delete the draft or empty release, if one was created: `gh release delete <tag>`.
  4. Run the script again.
- **Something was published** (a Marketplace version, release assets people may have downloaded):
  - Don't reuse the version. Fix the problem and release the next patch.
  - The Marketplace never accepts the same extension version twice.

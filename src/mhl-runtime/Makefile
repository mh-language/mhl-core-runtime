SHELL := /bin/sh

MODULE := github.com/mh-language/mhl-core-runtime
CMD := ./cmd/mhl
DIST := dist
SAMPLE := ../../sample
PLAYGROUND_DIR ?= ../../docs/site/assets/playground
VERSION := $(shell git describe --tags --match 'v[0-9]*.[0-9]*.[0-9]*' --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X $(MODULE)/internal/cli.Version=$(VERSION)

.PHONY: build bundle official-extensions official-list playground test functional-test regress sandbox-test cron-test release clean verify-release redhat mac-apple-silicon linux-arm64 sync-skills

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/mhl $(CMD)
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(SAMPLE)/mhl $(CMD)

# the official packages the tests run, out of the eight this runtime lists
# (internal/extension/official: id → archive URL#sha256, what `mhl extension
# install <id>` installs), built for this host. The runtime has no MCP or A2A
# client of its own, so the tests and samples that run `extension mcp` /
# `extension a2a` need mhl.mcp / mhl.a2a: `test` and `functional-test` point
# MHL_BUNDLED_EXTENSIONS here. Only those two: a bundled mhl.state.* or
# mhl.data.* would answer every `extension state` / `extension data` the tests
# declare without `from`, three packages to a kind. Downloaded once — an
# unchanged bundle is kept (`mhl extension bundle` checks it against the list)
# — so only the first run, or a new list, needs the network; CI caches the
# directory by the list's hash (gate.yml).
OFFICIAL_LIST := internal/extension/official/extensions.json
OFFICIAL_TEST_IDS := mhl.a2a mhl.mcp
OFFICIAL_EXTENSIONS := $(abspath $(DIST)/official-extensions)
official-extensions: build
	$(DIST)/mhl extension bundle $(OFFICIAL_LIST) --out $(OFFICIAL_EXTENSIONS) $(foreach id,$(OFFICIAL_TEST_IDS),--only $(id))

# points the official list at a packages-v* release: `make official-list
# TAG=packages-vX.Y.Z` (docs/RELEASING.md, "Listing a release in the runtime").
# Every package of that release is listed with its archive URL and #sha256=,
# read from its release.json and checked against its SHA256SUMS
# (tools/official-list); a listed id the release lacks is refused, "kinds" is
# left alone, and nothing is written when anything disagrees. Then
# official-extensions downloads the tests' archives, so a hash that does not
# match the published bytes fails here rather than in the gate.
official-list:
	@test -n "$(TAG)" || { echo "usage: make official-list TAG=packages-vX.Y.Z" >&2; exit 2; }
	go run ./tools/official-list -tag "$(TAG)" -list $(OFFICIAL_LIST)
	$(MAKE) official-extensions

# every listed package next to dist/mhl, where the binary looks for bundled
# extensions (internal/extension/external BundledDir), so dist/mhl answers
# `extension mcp` / `extension a2a`, and a `from` naming any official package,
# without a project install. A local convenience, not a distribution: nothing
# ships them. Remove dist/extensions to see what a fresh install does.
bundle: build
	$(DIST)/mhl extension bundle $(OFFICIAL_LIST) --out $(DIST)/extensions

playground:
	mkdir -p "$(PLAYGROUND_DIR)"
	GOOS=js GOARCH=wasm go build -trimpath -ldflags "-s -w" -o "$(PLAYGROUND_DIR)/mhl.wasm" ./cmd/mhl-playground
	install -m 0644 "$$(go env GOROOT)/lib/wasm/wasm_exec.js" "$(PLAYGROUND_DIR)/wasm_exec.js"

# the MCP/A2A tests skip without the official packages (internal/cli
# requireKind); here they always run with them. third_party/participle (the
# patched parser library, its own module) runs its tests here too: upstream's
# and mhl_patches_test.go
test: official-extensions
	MHL_BUNDLED_EXTENSIONS=$(OFFICIAL_EXTENSIONS) go test ./...
	cd third_party/participle && go test ./...

# runs the sample/ tree (docs-facing .mh examples, migrated from the old
# test/e2e/{lang/syntax,features}) through the binary build produces above
# (with the official packages, which sample/features/{mcp,a2a} declare)
functional-test: official-extensions
	MHL_BUNDLED_EXTENSIONS=$(OFFICIAL_EXTENSIONS) $(SAMPLE)/mhl lint $(SAMPLE)
	MHL_BUNDLED_EXTENSIONS=$(OFFICIAL_EXTENSIONS) $(SAMPLE)/mhl test $(SAMPLE)/syntax
	MHL_BUNDLED_EXTENSIONS=$(OFFICIAL_EXTENSIONS) $(SAMPLE)/mhl test $(SAMPLE)/features --env-file $(SAMPLE)/features/env/sample.env
	MHL_BUNDLED_EXTENSIONS=$(OFFICIAL_EXTENSIONS) $(SAMPLE)/mhl eval $(SAMPLE)/features/evals

# compares the language of this tree with a release's (tools/regress/regress.py):
# mhl and tools/regress/probe built from both (the release from its tag, by
# git archive), fed the same programs — every .mh git knows, the skills' and the
# site's blocks, generated edge cases of every operator, value method and pure
# native op — in process (the parsed program, parse errors of broken copies,
# lint, graph, the definition digest and the runtime's projection) and through
# the CLI (run in each format, resume, dry-run, test, eval, serve mcp), with the
# parse cache off, cold and primed. A difference fails it unless an INTENDED
# entry there names it. BASE defaults to the latest v* tag; dist/regress keeps
# the release's build. Local only, like the two below: a few minutes.
regress: official-extensions
	python3 -I tools/regress/regress.py --bundled $(OFFICIAL_EXTENSIONS) $(if $(BASE),--base $(BASE))

# checks each limit of `sandbox:` against a real container runtime (docker,
# or MHL_SANDBOX_RUNTIME): local only, CI runs no Docker
sandbox-test:
	MHL_TEST_DOCKER=1 go test ./internal/cli -run TestSandboxDocker -count=1 -v

# local only, like sandbox-test: installs the real `mhl cron` scheduler (the
# user's crontab line on Linux, the launchd agent on macOS), waits for it to
# fire a job, then removes both; skips when mhl cron is already in use here
cron-test: build
	MHL_TEST_CRON=1 MHL_TEST_CRON_BIN=$(abspath $(DIST)/mhl) go test ./internal/cli -run TestCronSystem -count=1 -v

# refreshes the copy of the repo's skills/mhl-* that `mhl init` embeds into a
# new project's .mhl/skills (go:embed cannot reach outside the module);
# internal/scaffold's TestEmbeddedSkillsMatchRepo fails until this is run
SCAFFOLD_SKILLS := internal/scaffold/skills
sync-skills:
	rm -rf $(SCAFFOLD_SKILLS)
	mkdir -p $(SCAFFOLD_SKILLS)
	cp -R ../../skills/mhl-* $(SCAFFOLD_SKILLS)/
	find $(SCAFFOLD_SKILLS) -name .DS_Store -delete

# Red Hat runs the standard Linux binaries; build both supported CPU architectures.
redhat: $(DIST)/linux-amd64/mhl $(DIST)/linux-arm64/mhl

# M3, M4, and other Apple Silicon Macs use the same darwin/arm64 binary.
mac-apple-silicon: $(DIST)/darwin-arm64/mhl

release: redhat mac-apple-silicon $(DIST)/windows-amd64/mhl.exe

$(DIST):
	mkdir -p $(DIST)

$(DIST)/linux-amd64/mhl: $(shell find . -name '*.go' -type f)
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o $@ $(CMD)

$(DIST)/darwin-arm64/mhl: $(shell find . -name '*.go' -type f)
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o $@ $(CMD)

$(DIST)/windows-amd64/mhl.exe: $(shell find . -name '*.go' -type f)
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o $@ $(CMD)

# Keep the existing single-architecture target for callers that need it.
linux-arm64: $(DIST)/linux-arm64/mhl
$(DIST)/linux-arm64/mhl: $(shell find . -name '*.go' -type f)
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o $@ $(CMD)

verify-release: release
	test -s $(DIST)/linux-amd64/mhl
	test -s $(DIST)/linux-arm64/mhl
	test -s $(DIST)/darwin-arm64/mhl
	test -s $(DIST)/windows-amd64/mhl.exe
	@echo "release verified: CGO disabled for all targets"

clean:
	rm -rf $(DIST)

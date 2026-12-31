# Package every official mhl extension.
#
#   make dist     # dist/<name>/ per extension — metadata only (manifest, README, licenses), no binaries
#   make release  # dist/release/<name>.tar.gz per extension (metadata + all-platform bin/) + SHA256SUMS
#   make notices  # rewrite every THIRD_PARTY_NOTICES.md, after a dependency changes
#   make test     # each extension's tests (go test / cargo test)
#   make integration MHL=…  # Docker-backed: live databases + every package's smoke (local only)
#   make clean    # drop every extension's bin/ + dist/, and this dist/
#
# `make dist` is the lightweight tree — extension.mh, README.md
# and the licenses — for `mhl lint`, the LSP and review, not installable on its own.
# `make release` adds bin/<name>-<goos>-<goarch> for linux/amd64, linux/arm64,
# darwin/arm64, darwin/amd64, windows/amd64 and windows/arm64 (Go packages: CGO off — every
# dependency is pure Go; the Rust packages cross-compile with cargo-zigbuild) and tars
# each tree for a GitHub release. `mhl extension install`
# resolves the binary for the runtime host (the "<goos>-<goarch>" name
# convention) and vendors only that one; the lock pins its sha256:
#   mhl extension install <asset-url>/<name>.tar.gz#sha256=<hex from SHA256SUMS>

EXTENSIONS := mhl.a2a mhl.browser.playwright mhl.mail.smtp mhl.mcp mhl.model.anthropic mhl.model.google mhl.model.openai mhl.otel mhl.data.redis mhl.data.postgres mhl.data.sqlite mhl.rag.sqlite-vec mhl.state.postgres mhl.state.redis mhl.state.sqlite
.DEFAULT_GOAL := dist
DIST       := dist
DIST_OSARCH ?= linux/amd64 linux/arm64 darwin/arm64 darwin/amd64 windows/amd64 windows/arm64
export DIST_OSARCH
PYTHON ?= python3

# Packages whose tests and smoke need a docker-compose service.
SERVICES := $(foreach e,$(EXTENSIONS),$(if $(wildcard $(e)/docker-compose.yml),$(e)))

.PHONY: dist release notices test vet list platforms verify-release smoke-release smoke-hermetic \
	integration services-up services-down clean $(EXTENSIONS)

list:
	@printf '%s\n' $(EXTENSIONS)

platforms:
	@printf '%s\n' $(DIST_OSARCH)

dist: $(EXTENSIONS)

$(EXTENSIONS):
	$(MAKE) -C $@ dist
	mkdir -p $(DIST)
	name=$$($(MAKE) -s --no-print-directory -C $@ name); \
	rm -rf $(DIST)/$$name; \
	cp -R $@/dist/$$name $(DIST)/$$name; \
	echo "collected $@ -> $(DIST)/$$name"

release:
	@rm -rf $(DIST)/release && mkdir -p $(DIST)/release
	@set -e; for e in $(EXTENSIONS); do \
	  echo "== $$e =="; $(MAKE) -C $$e release; \
	  name=$$($(MAKE) -s --no-print-directory -C $$e name); \
	  cp $$e/dist/release/$$name.tar.gz $(DIST)/release/; \
	done
	@cd $(DIST)/release && { command -v sha256sum >/dev/null && sha256sum *.tar.gz || shasum -a 256 *.tar.gz; } > SHA256SUMS
	@echo "all extension release archives (+ SHA256SUMS) -> $(DIST)/release/"

notices:
	$(PYTHON) scripts/third_party_notices.py

test vet:
	@set -e; for e in $(EXTENSIONS); do echo "== $$e =="; $(MAKE) -C $$e $@; done

# MHL is the runtime the bundle is tested with: CI uses the latest released one
# (scripts/fetch-runtime.sh), which `prepare` records in release.json.
verify-release:
	$(PYTHON) scripts/package_release.py verify

smoke-release: verify-release
	$(PYTHON) scripts/package_release.py smoke --runtime "$(MHL)"

# Same, but only packages without a docker-compose service (the release gate).
smoke-hermetic: verify-release
	$(PYTHON) scripts/package_release.py smoke --runtime "$(MHL)" --hermetic

# Docker-backed integration. Local only: CI (.github/workflows/packages.yml) runs
# no Docker, so a container image or registry change never turns it red. Needs
# the bundle first (`make release` + `package_release.py prepare`).
# Starts every service, runs the live-database tests, recreates the volumes so the
# smoke sees a pristine initdb/seed.sql (the tests write to the same containers),
# installs every archive through MHL, and always tears the services down.
integration:
	@test -n "$(MHL)" || { echo "integration: set MHL=/path/to/mhl" >&2; exit 1; }
	@set -e; trap '$(MAKE) --no-print-directory services-down' EXIT; \
	$(MAKE) --no-print-directory services-up; \
	MHL_PG_TEST_DSN='postgres://mhl:mhl-secret-pw@localhost:5433/mhl_state?sslmode=disable' \
	  $(MAKE) -C mhl.state.postgres test; \
	MHL_SQL_PG_TEST_DSN='postgres://mhl:mhl-secret-pw@localhost:5434/demo?sslmode=disable' \
	  $(MAKE) -C mhl.data.postgres test; \
	MHL_REDIS_TEST_ADDR=localhost:6380 $(MAKE) -C mhl.data.redis test; \
	MHL_REDIS_TEST_ADDR=localhost:6381 $(MAKE) -C mhl.state.redis test; \
	$(MAKE) --no-print-directory services-down services-up; \
	compose=mhl.data.postgres/docker-compose.yml; \
	docker compose -f $$compose exec -T postgres pg_isready -U mhl -d demo; \
	people=$$(docker compose -f $$compose exec -T postgres psql -U mhl -d demo -Atc 'SELECT count(*) FROM people' | tr -d '\r'); \
	test "$$people" = 5 || { echo "integration: seeded demo db has $$people people, want 5" >&2; exit 1; }; \
	$(MAKE) --no-print-directory smoke-release MHL="$(MHL)"

# Each package's own `up` target, which knows how its service starts and is ready.
services-up:
	@set -e; for e in $(SERVICES); do $(MAKE) -C $$e up; done

services-down:
	@for e in $(SERVICES); do docker compose -f $$e/docker-compose.yml down --volumes; done

clean:
	@for e in $(EXTENSIONS); do $(MAKE) -C $$e clean; done
	rm -rf $(DIST)

# mhl-rag-sqlite-vec — an official `rag`-kind extension: a vector store on
# SQLite + sqlite-vec, in Rust.
CARGO ?= cargo
# Cross-compiler for `release`: zig is the C toolchain for SQLite's bundled
# amalgamation and sqlite-vec's C source on every target, so one Linux host
# builds all six.
#   pip install cargo-zigbuild    # also installs ziglang
ZIGBUILD ?= $(CARGO) zigbuild
NAME := mhl-rag-sqlite-vec
BIN  := bin/$(NAME)
DIST := dist/$(NAME)

.PHONY: name build test vet smoke dist release clean

name:
	@echo $(NAME)

build: $(BIN)

$(BIN): $(wildcard src/*.rs) Cargo.toml Cargo.lock
	$(CARGO) build --release --locked
	mkdir -p bin && cp target/release/$(NAME) $(BIN)
	@command -v codesign >/dev/null 2>&1 && codesign --force --sign - $(BIN) || true

test:
	$(CARGO) test --locked

vet:
	$(CARGO) fmt --check
	$(CARGO) clippy --locked --all-targets -- -D warnings

# End-to-end: build + install into a scratch project + run workflows that
# ingest chunks, search them (filtered and not) and read them back read-only
# — no service needed.
smoke: build
	./smoke.sh

# Metadata-only package under dist/$(NAME): extension.mh, README.md and the licenses — what
# `mhl lint`, the LSP and a reviewer read without the binary. `make release`
# adds the executables and tars it.
DIST_OSARCH ?= linux/amd64 linux/arm64 darwin/arm64 darwin/amd64 windows/amd64 windows/arm64

dist:
	rm -rf $(DIST)
	mkdir -p $(DIST)
	cp extension.mh README.md THIRD_PARTY_NOTICES.md ../../../LICENSE.md $(DIST)/
	@echo "packaged $(NAME) metadata -> $(DIST)"

# Install-ready archive: the dist metadata plus bin/$(NAME)-<goos>-<goarch>
# (the runtime's host-selection convention, Go names included) for every
# target, tarred. Linux uses musl so the binaries are static like the Go
# packages' CGO-off builds; Windows arm64 uses the gnullvm ABI zig provides.
release: dist
	@set -e; mkdir -p $(DIST)/bin; for t in $(DIST_OSARCH); do \
	  os=$${t%%/*}; arch=$${t#*/}; sfx=; \
	  case $$t in \
	    linux/amd64)   triple=x86_64-unknown-linux-musl ;; \
	    linux/arm64)   triple=aarch64-unknown-linux-musl ;; \
	    darwin/amd64)  triple=x86_64-apple-darwin ;; \
	    darwin/arm64)  triple=aarch64-apple-darwin ;; \
	    windows/amd64) triple=x86_64-pc-windows-gnu; sfx=.exe ;; \
	    windows/arm64) triple=aarch64-pc-windows-gnullvm; sfx=.exe ;; \
	    *) echo "$(NAME): no Rust target for $$t" >&2; exit 1 ;; \
	  esac; \
	  echo "  $(NAME): $$os/$$arch ($$triple)"; \
	  $(ZIGBUILD) --release --locked --target $$triple; \
	  cp target/$$triple/release/$(NAME)$$sfx $(DIST)/bin/$(NAME)-$$os-$$arch$$sfx; \
	done
	mkdir -p dist/release
	COPYFILE_DISABLE=1 tar -C dist -czf dist/release/$(NAME).tar.gz $(NAME)
	@echo "released $(NAME) ($(words $(DIST_OSARCH)) platforms) -> dist/release/$(NAME).tar.gz"

clean:
	rm -rf bin dist target

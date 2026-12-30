# mhl-mcp — the official `mcp` extension for mhl: a Model Context Protocol client.
GO   ?= go
NAME := mhl-mcp
BIN  := bin/$(NAME)
DIST := dist/$(NAME)

.PHONY: name build test vet smoke dist release clean

name:
	@echo $(NAME)

build: $(BIN)

$(BIN): $(wildcard src/*.go) go.mod
	$(GO) build -o $(BIN) ./src
	@command -v codesign >/dev/null 2>&1 && codesign --force --sign - $(BIN) || true

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

# End-to-end: build + install into a scratch project + run workflows against
# the stdio mock servers in sample/features/mcp and a fake HTTP MCP server
# (python3, no network beyond 127.0.0.1).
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
# for every target (CGO off — standard library only), tarred. This is
# what `mhl extension install` consumes — from dist/release/$(NAME).tar.gz or
# the now-populated dist/$(NAME)/ tree.
release: dist
	@set -e; mkdir -p $(DIST)/bin; for t in $(DIST_OSARCH); do \
	  os=$${t%%/*}; arch=$${t#*/}; sfx=; case $$os in windows) sfx=.exe ;; esac; \
	  echo "  $(NAME): $$os/$$arch"; \
	  CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "-s -w" -o $(DIST)/bin/$(NAME)-$$os-$$arch$$sfx ./src; \
	done
	mkdir -p dist/release
	COPYFILE_DISABLE=1 tar -C dist -czf dist/release/$(NAME).tar.gz $(NAME)
	@echo "released $(NAME) ($(words $(DIST_OSARCH)) platforms) -> dist/release/$(NAME).tar.gz"

clean:
	rm -rf bin dist

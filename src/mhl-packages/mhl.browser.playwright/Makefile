# mhl-browser-playwright — the `browser` extension for mhl: drives a browser through the Playwright MCP server.
GO   ?= go
NAME := mhl-browser-playwright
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

# End-to-end, local only: a real Chrome against pages served on this machine
# (needs Node 20+, Chrome and python3; npx downloads the server once).
smoke: build
	./smoke.sh

# Metadata-only package under dist/$(NAME): extension.mh, README.md and the licenses.
DIST_OSARCH ?= linux/amd64 linux/arm64 darwin/arm64 darwin/amd64 windows/amd64 windows/arm64

dist:
	rm -rf $(DIST)
	mkdir -p $(DIST)
	cp extension.mh README.md THIRD_PARTY_NOTICES.md ../../../LICENSE.md $(DIST)/
	@echo "packaged $(NAME) metadata -> $(DIST)"

# Install-ready archive: the dist metadata plus bin/$(NAME)-<goos>-<goarch>
# for every target (CGO off), tarred.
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

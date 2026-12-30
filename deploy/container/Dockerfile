# syntax=docker/dockerfile:1
#
# `mhl serve` in an unprivileged container. compose.yaml next to this file
# runs it with a read-only root, no capabilities and egress through an
# allowlist proxy; README.md explains each setting. The published image,
# ghcr.io/mh-language/mhl, is this file too (.github/workflows/container.yml).
#
#   docker build -t mhl-sandbox --build-arg MHL_VERSION=3.3.1 .
#
# The binary is the GitHub release's linux archive, checked against the
# release's checksums.txt. To use another binary (a source build, say),
# replace the `mhl` stage with a directory holding a linux `mhl`:
#
#   docker build -t mhl-sandbox --build-context mhl=<dir> .
#
# MHL_EXTENSIONS bundles official packages into the image, at the versions
# the runtime's official list pins:
#
#   docker build ... --build-arg MHL_EXTENSIONS="mhl.mcp mhl.a2a" .
#   docker build ... --build-arg MHL_EXTENSIONS=all .
#
# MHL_APT_PACKAGES adds Debian packages the workflows need, such as git:
#
#   docker build ... --build-arg MHL_APT_PACKAGES="git" .
#
# A source build takes its list the same way, with
# --build-context official-list=src/mhl-runtime/internal/extension/official

ARG DEBIAN=debian:trixie-slim

# ---- the mhl binary, from a release -----------------------------------------
# Only downloads, so it runs on the building machine's platform.
FROM --platform=$BUILDPLATFORM ${DEBIAN} AS fetch
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl \
 && rm -rf /var/lib/apt/lists/*

FROM fetch AS mhl
ARG MHL_VERSION
ARG TARGETARCH
RUN test -n "$MHL_VERSION" || { echo "set --build-arg MHL_VERSION=X.Y.Z" >&2; exit 1; }; \
    v="${MHL_VERSION#v}"; \
    archive="mhl-${v}-linux-${TARGETARCH}.tar.gz"; \
    base="https://github.com/mh-language/mhl-core-runtime/releases/download/v${v}"; \
    cd /tmp \
 && curl -fsSLO --retry 5 --retry-all-errors "$base/$archive" \
 && curl -fsSLO --retry 5 --retry-all-errors "$base/checksums.txt" \
 && grep " ${archive}\$" checksums.txt | sha256sum -c - \
 && tar -xzf "$archive" mhl LICENSE.md THIRD_PARTY_NOTICES.md \
 && install -m 0755 mhl /mhl \
 && install -m 0644 LICENSE.md THIRD_PARTY_NOTICES.md /

# ---- the official extension list of that release -----------------------------
# Only fetched when MHL_EXTENSIONS names a package. Each archive it lists is
# pinned by sha256, which `mhl extension bundle` checks.
FROM fetch AS official-list
ARG MHL_VERSION
ARG MHL_EXTENSIONS=""
RUN if [ -z "$MHL_EXTENSIONS" ]; then echo '{"extensions": {}}' > /extensions.json; exit 0; fi; \
    test -n "$MHL_VERSION" || { echo "set --build-arg MHL_VERSION=X.Y.Z" >&2; exit 1; }; \
    curl -fsSL --retry 5 --retry-all-errors -o /extensions.json \
      "https://raw.githubusercontent.com/mh-language/mhl-core-runtime/v${MHL_VERSION#v}/src/mhl-runtime/internal/extension/official/extensions.json"

# ---- runtime -----------------------------------------------------------------
# Debian rather than distroless or alpine: workflows shell out (cmd.exec needs
# /bin/sh), and most agent CLIs expect glibc.
FROM ${DEBIAN}
ARG MHL_APT_PACKAGES=""

# `source` links the published package to its repository.
LABEL org.opencontainers.image.title="mhl" \
      org.opencontainers.image.description="mhl serve: MHL workflows as MCP tools and A2A skills" \
      org.opencontainers.image.source="https://github.com/mh-language/mhl-core-runtime" \
      org.opencontainers.image.licenses="MIT"

RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates tini $MHL_APT_PACKAGES \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --system --gid 65532 mhl \
 && useradd --system --uid 65532 --gid 65532 --home-dir /home/mhl \
      --no-create-home --shell /usr/sbin/nologin mhl \
 && install -d -o mhl -g mhl -m 0700 /home/mhl /state /work \
 && install -d -m 0755 /workflows

COPY --from=mhl /mhl /usr/local/bin/mhl
# Wildcards: a source build's directory may hold only the binary.
COPY --from=mhl /LICENSE.m[d] /THIRD_PARTY_NOTICES.m[d] /usr/local/share/doc/mhl/

# The bundle next to the binary (../lib/mhl/extensions) is where mhl looks
# for extensions besides the project's own lock. It downloads one archive per
# package and stops at the first that fails, hence the retries.
ARG MHL_EXTENSIONS=""
RUN --mount=type=bind,from=official-list,source=/extensions.json,target=/tmp/extensions.json \
    if [ -n "$MHL_EXTENSIONS" ]; then \
      set -- ; \
      if [ "$MHL_EXTENSIONS" != all ]; then for id in $MHL_EXTENSIONS; do set -- "$@" --only "$id"; done; fi; \
      for try in 1 2 3 4 5; do \
        mhl extension bundle /tmp/extensions.json --out /usr/local/lib/mhl/extensions "$@" && exit 0; \
        echo "bundle attempt $try failed" >&2; sleep "$try"; \
      done; \
      exit 1; \
    fi

ENV HOME=/home/mhl
USER 65532:65532
WORKDIR /work
# MCP over HTTP, and A2A (`serve a2a --addr 0.0.0.0:8710 /workflows`).
EXPOSE 8711 8710

# tini is PID 1: it reaps the processes agents leave behind and forwards
# SIGTERM to mhl, which drains in-flight runs (MHL_SERVE_DRAIN_TIMEOUT).
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/mhl"]
CMD ["serve", "mcp", "--http", "--addr", "0.0.0.0:8711", "--state-dir", "/state", "/workflows"]

# syntax=docker/dockerfile:1
#
# The two doors of the sandbox network in compose.yaml: tinyproxy lets
# requests out to the hosts in egress-allow.txt, socat lets clients in to
# mhl's port. The mhl container has no other route.

ARG DEBIAN=debian:trixie-slim
FROM ${DEBIAN}
RUN apt-get update \
 && apt-get install -y --no-install-recommends tinyproxy socat \
 && rm -rf /var/lib/apt/lists/*
COPY tinyproxy.conf /etc/tinyproxy/tinyproxy.conf
USER 65534:65534

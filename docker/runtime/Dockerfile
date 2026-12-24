# syntax=docker/dockerfile:1.7
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
#
# kairon-runtime: the installer plus a self-contained FluxVM runtime tree
# (docs/guides/managed-runtime.md). Build from the repository root:
#
#   docker buildx build -f docker/runtime/Dockerfile --platform linux/amd64 -t kairon-runtime:dev .
#
# Every input that runs as root on a node is pinned: base images by digest and
# the FluxVM release tarball by SHA-256. The Ubuntu packages are whatever the
# archive serves on the day of the build; rebuild to pick up QEMU and OVMF
# security fixes.

ARG FLUXVM_VERSION=0.4.36

# Refresh both checksums together with FLUXVM_VERSION; a stale one fails the
# build.
FROM scratch AS release-amd64
ARG FLUXVM_VERSION
ADD --checksum=sha256:1719e4bb6e44ab8c3203d1023b66eb52b210569f44e7d121339cb5974835a868 https://github.com/zyvorai/zyvor-fluxvm/releases/download/v${FLUXVM_VERSION}/fluxvm-${FLUXVM_VERSION}-linux-x86_64.tar.gz /fluxvm.tar.gz
FROM scratch AS release-arm64
ARG FLUXVM_VERSION
ADD --checksum=sha256:c11c9dec98efcf106070b00677d0b9f592360f2e5423591811ae2b1369e80c0d https://github.com/zyvorai/zyvor-fluxvm/releases/download/v${FLUXVM_VERSION}/fluxvm-${FLUXVM_VERSION}-linux-aarch64.tar.gz /fluxvm.tar.gz
FROM release-${TARGETARCH} AS release

FROM ubuntu:24.04@sha256:68ee22004a9109b44973313b02ff7b1de250f1de0f5ecb628d73f579aaff33ac AS tree
ARG TARGETARCH
ENV DEBIAN_FRONTEND=noninteractive
RUN case "${TARGETARCH}" in \
      amd64) ARCH_PKGS="qemu-system-x86 ovmf" ;; \
      arm64) ARCH_PKGS="qemu-system-arm qemu-efi-aarch64" ;; \
      *) echo "unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac \
    && apt-get update \
    && apt-get upgrade -y \
    && apt-get install -y --no-install-recommends \
         ${ARCH_PKGS} ipxe-qemu qemu-utils cloud-image-utils genisoimage \
         swtpm swtpm-tools virtiofsd \
         iproute2 dnsmasq-base nftables linux-tools-generic \
         libhivex0 libsystemd0 ca-certificates util-linux kmod e2fsprogs dosfstools \
    && ln -s "$(ls /usr/lib/linux-tools/*/bpftool | head -n1)" /usr/local/bin/bpftool \
    && rm -rf /var/lib/apt/lists/* /var/cache/apt/*.bin \
    && mkdir -p /etc/ceph /lib/modules /var/lib/fluxvm /var/lib/kubelet /var/lib/kairon-node \
    && touch /etc/fluxvm.toml
COPY --from=release /fluxvm.tar.gz /tmp/fluxvm.tar.gz
RUN mkdir /tmp/fluxvm \
    && tar -xzf /tmp/fluxvm.tar.gz -C /tmp/fluxvm --strip-components=1 --no-same-owner \
    && cp -a /tmp/fluxvm/bin/. /usr/local/bin/ \
    && mkdir -p /usr/lib/fluxvm/bpf /usr/share/fluxvm \
    && cp -a /tmp/fluxvm/lib/bpf/. /usr/lib/fluxvm/bpf/ \
    && cp -a /tmp/fluxvm/share/. /tmp/fluxvm/LICENSE /usr/share/fluxvm/ \
    && rm -rf /tmp/fluxvm /tmp/fluxvm.tar.gz

FROM golang:1.27-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/kairon-runtime ./cmd/kairon-runtime
COPY internal/runtimeinstall ./internal/runtimeinstall
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/kairon-runtime ./cmd/kairon-runtime

# Debian rather than distroless: the installer enters the host's namespaces
# with nsenter.
FROM debian:12-slim@sha256:88200866dfff7ea7f5cbcb6ec7c8a701889efe6fe859fe64d6990e4b07ea4171 AS runtime
ARG FLUXVM_VERSION
COPY --from=build /out/kairon-runtime /kairon-runtime
COPY --from=tree / /payload/root/
RUN /kairon-runtime manifest --root /payload/root --fluxvm-version "${FLUXVM_VERSION}" --out /payload/manifest.json
LABEL org.opencontainers.image.source="https://github.com/zyvorai/zyvor-kairon"
ENTRYPOINT ["/kairon-runtime"]

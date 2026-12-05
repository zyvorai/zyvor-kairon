#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
#
# Installs what building and installing Kairon needs on Debian or Ubuntu, in one run:
# apt packages, plus Go, Node 22, Helm, kubectl. Tools already present and new enough are left alone.
# Downloads come from each project's official site and are checked against its published SHA-256.
set -euo pipefail

APT_PACKAGES="git curl ca-certificates openssl jq xz-utils make gcc libc6-dev python3"

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }
command -v apt-get >/dev/null || die "only Debian and Ubuntu are supported; see the README for the package list"
if [ "$(id -u)" = 0 ]; then SUDO=""; else command -v sudo >/dev/null || die "run as root or install sudo"; SUDO=sudo; fi
# shellcheck disable=SC2034  # not every tool list uses every variable
case "$(uname -m)" in
  x86_64) ARCH=amd64; NODE_ARCH=x64; RUST_ARCH=x86_64 ;;
  aarch64|arm64) ARCH=arm64; NODE_ARCH=arm64; RUST_ARCH=aarch64 ;;
  *) die "unsupported architecture $(uname -m)" ;;
esac
# shellcheck disable=SC2034
REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
fetch() { curl -fsSL --retry 3 -o "$2" "$1"; }
verify() { printf '%s  %s\n' "$1" "$2" | sha256sum -c --quiet - || die "checksum mismatch for $2"; }
# true when version $1 is at least $2
at_least() { [ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -n1)" = "$2" ]; }

say "apt packages: $APT_PACKAGES"
$SUDO apt-get update -qq
# shellcheck disable=SC2086
$SUDO env DEBIAN_FRONTEND=noninteractive apt-get install -y -qq $APT_PACKAGES >/dev/null

install_go() {
  local need have json file sum
  need="$(awk '$1=="toolchain"{sub(/^go/,"",$2); t=$2} $1=="go"{g=$2} END{print t ? t : g}' "$REPO/go.mod")"
  have="$(command -v go >/dev/null && GOTOOLCHAIN=local go env GOVERSION 2>/dev/null | sed 's/^go//' || true)"
  if [ -n "$have" ] && at_least "$have" "$need"; then say "Go $have present"; return; fi
  json="$TMP/go.json"; fetch 'https://go.dev/dl/?mode=json&include=all' "$json"
  # newest stable patch release of the minor version that go.mod asks for
  file="$(jq -r --arg m "go$(echo "$need" | cut -d. -f1,2)." --arg a "$ARCH" \
    '[.[]|select(.stable and ((.version+".")|startswith($m)))][0].files[]|select(.os=="linux" and .arch==$a and .kind=="archive")|.filename' "$json")"
  [ -n "$file" ] || die "no Go release found for $need"
  sum="$(jq -r --arg f "$file" '[.[].files[]|select(.filename==$f)][0].sha256' "$json")"
  say "installing $file to /usr/local/go"
  fetch "https://go.dev/dl/$file" "$TMP/$file"; verify "$sum" "$TMP/$file"
  $SUDO rm -rf /usr/local/go
  $SUDO tar -C /usr/local -xzf "$TMP/$file"
  $SUDO ln -sf /usr/local/go/bin/go /usr/local/go/bin/gofmt /usr/local/bin/
}
install_go

install_node() {
  local major=22 have sums file sum dir
  have="$(command -v node >/dev/null && node -p 'process.versions.node' 2>/dev/null || true)"
  if [ -n "$have" ] && at_least "$have" "$major.0.0" && command -v npm >/dev/null; then say "Node $have present"; return; fi
  sums="$TMP/SHASUMS256.txt"; fetch "https://nodejs.org/dist/latest-v$major.x/SHASUMS256.txt" "$sums"
  read -r sum file < <(grep -E "node-v[0-9.]+-linux-$NODE_ARCH\.tar\.xz$" "$sums")
  say "installing $file"
  fetch "https://nodejs.org/dist/latest-v$major.x/$file" "$TMP/$file"; verify "$sum" "$TMP/$file"
  dir="/usr/local/lib/nodejs/${file%.tar.xz}"
  $SUDO mkdir -p /usr/local/lib/nodejs
  $SUDO tar -C /usr/local/lib/nodejs -xJf "$TMP/$file"
  $SUDO ln -sf "$dir/bin/node" "$dir/bin/npm" "$dir/bin/npx" /usr/local/bin/
}
install_node

install_helm() {
  local v file
  if command -v helm >/dev/null; then say "Helm $(helm version --template '{{.Version}}') present"; return; fi
  fetch https://get.helm.sh/helm3-latest-version "$TMP/helm-version"; v="$(cat "$TMP/helm-version")"
  file="helm-$v-linux-$ARCH.tar.gz"
  say "installing Helm $v"
  fetch "https://get.helm.sh/$file" "$TMP/$file"; fetch "https://get.helm.sh/$file.sha256sum" "$TMP/$file.sha256sum"
  verify "$(awk '{print $1}' "$TMP/$file.sha256sum")" "$TMP/$file"
  tar -C "$TMP" -xzf "$TMP/$file"; $SUDO install -m 0755 "$TMP/linux-$ARCH/helm" /usr/local/bin/helm
}
install_helm

install_kubectl() {
  local v url
  if command -v kubectl >/dev/null; then say "kubectl present"; return; fi
  fetch https://dl.k8s.io/release/stable.txt "$TMP/k8s-version"; v="$(cat "$TMP/k8s-version")"
  url="https://dl.k8s.io/release/$v/bin/linux/$ARCH/kubectl"
  say "installing kubectl $v"
  fetch "$url" "$TMP/kubectl"; fetch "$url.sha256" "$TMP/kubectl.sha256"
  verify "$(cat "$TMP/kubectl.sha256")" "$TMP/kubectl"
  $SUDO install -m 0755 "$TMP/kubectl" /usr/local/bin/kubectl
}
install_kubectl

echo
say "done"

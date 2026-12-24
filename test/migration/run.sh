#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
#
# Runs the single-host live-migration test: two FluxVM daemons, two Kairon
# migration adapters and real QEMU/KVM guests. See README.md in this folder.
#
# Run as root on a disposable Linux x86_64 machine with /dev/kvm: it starts
# daemons that create VMs, cgroups and state under $E2E_DIR.
#
#   FLUXVM_BIN=/path/to/fluxctl  (required) FluxVM build to test
#   E2E_DIR                      scratch directory (default: mktemp)
#   E2E_HOPS                     plain migrations in the repeat case (10)
#   E2E_RUN                      go test -run pattern
set -euo pipefail

[[ "$(id -u)" == 0 ]] || { echo "run as root" >&2; exit 1; }
[[ -r /dev/kvm && -w /dev/kvm ]] || { echo "/dev/kvm is required" >&2; exit 1; }
: "${FLUXVM_BIN:?set FLUXVM_BIN to a fluxctl binary}"

repo="$(cd "$(dirname "$0")/../.." && pwd)"
dir="${E2E_DIR:-$(mktemp -d /tmp/kairon-migr.XXXXXX)}"
mkdir -p "$dir"
pids=()
cleanup() {
  local rc=$?
  if (( rc )); then
    for h in a b; do
      echo "--- fluxvm $h (last 200 lines)"; tail -n 200 "$dir/fluxvm-$h.log" || true
      for f in "$dir/$h"/state/instances/*/console.log "$dir/$h"/state/instances/*/qemu*.log; do
        [[ -f "$f" ]] && { echo "--- $f"; tail -n 20 "$f"; }
      done
    done
  fi
  for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done
  pkill -f "$dir/" 2>/dev/null || true
}
trap cleanup EXIT

# Post-copy needs userfaultfd on the destination.
sysctl -qw vm.unprivileged_userfaultfd=1 || true

(cd "$repo" && go build -o "$dir/adapter" ./cmd/kairon-migration-adapter-fluxvm)
(cd "$repo" && CGO_ENABLED=0 go build -o "$dir/initramfs/init" ./test/migration/guest)
(cd "$dir/initramfs" && find . | cpio -o -H newc --quiet | gzip) > "$dir/initrd.gz"
cp "/boot/vmlinuz-$(uname -r)" "$dir/vmlinuz"

port=17788
for h in a b; do
  mkdir -p "$dir/$h/state" "$dir/$h/run"
  cat > "$dir/$h.toml" <<CFG
listen = "127.0.0.1:$port"
state_dir = "$dir/$h/state"
run_dir = "$dir/$h/run"
# The receiver refuses a VM whose dataplane policy cannot be applied; these
# hosts have no eBPF objects installed.
[sandbox.dataplane]
mode = "legacy"
CFG
  "$FLUXVM_BIN" --config "$dir/$h.toml" serve > "$dir/fluxvm-$h.log" 2>&1 &
  pids+=($!)
  for _ in $(seq 100); do curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null 2>&1 && break; sleep 0.2; done
  curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null || { cat "$dir/fluxvm-$h.log"; exit 1; }
  port=$((port + 1))
done
qemu-system-x86_64 --version | head -n1
"$FLUXVM_BIN" --version

cd "$repo"
E2E_DIR="$dir" E2E_ADAPTER="$dir/adapter" E2E_KERNEL="$dir/vmlinuz" E2E_INITRD="$dir/initrd.gz" \
  E2E_FLUXVM_A=http://127.0.0.1:17788 E2E_STATE_A="$dir/a/state" \
  E2E_FLUXVM_B=http://127.0.0.1:17789 E2E_STATE_B="$dir/b/state" \
  go test -tags e2emigration -count=1 -v -timeout 45m ./internal/agent/ -run "${E2E_RUN:-TestLiveMigrationE2E}"

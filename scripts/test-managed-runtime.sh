#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
#
# End-to-end test of kairon-runtime on THIS machine, run exactly as its
# DaemonSet runs it: install, boot a VM, upgrade, forced rollback, remove.
# It installs a root systemd service, so it only runs on a disposable VM or CI
# runner with systemd, Docker and /dev/kvm.
#
#   KAIRON_RUNTIME_TEST_DISPOSABLE=1 sudo -E scripts/test-managed-runtime.sh IMAGE
set -euo pipefail

[[ "${KAIRON_RUNTIME_TEST_DISPOSABLE:-}" == 1 ]] || { echo "set KAIRON_RUNTIME_TEST_DISPOSABLE=1 on a machine you can throw away" >&2; exit 2; }
[[ $(id -u) == 0 ]] || { echo "run as root" >&2; exit 2; }
[[ ! -e /etc/fluxvm.toml && ! -e /etc/systemd/system/fluxvm.service ]] || { echo "FluxVM is already configured here" >&2; exit 2; }
image=${1:?usage: $0 IMAGE}
work=$(mktemp -d)
started=$(date '+%Y-%m-%d %H:%M:%S')
api=http://127.0.0.1:7788
fail() {
  echo "FAIL: $*" >&2
  journalctl -u fluxvm --no-pager -n 40 >&2 || true
  journalctl -k --no-pager | grep 'apparmor="DENIED"' | tail -n 40 >&2 || true
  exit 1
}

runtime() {
  local img=$1
  shift
  mkdir -p /var/lib/kairon /var/lib/fluxvm
  docker run --rm --privileged --pid=host --network=host --read-only \
    -v /etc:/host/etc -v /var/lib/kairon:/host/var/lib/kairon -v /var/lib/fluxvm:/host/var/lib/fluxvm "$img" "$@"
}
auth() { curl -sS -H "Authorization: Bearer $(cat /var/lib/kairon/runtime/shared/token)" -H 'Content-Type: application/json' "$@"; }
field() { python3 -I -c 'import json,sys; print(json.load(sys.stdin)[sys.argv[1]])' "$1"; }
derive() { # derive NAME SHELL: an image whose payload differs, with a fresh manifest
  local version
  version=$(docker run --rm --entrypoint cat "$image" /payload/manifest.json | field version)
  printf 'FROM %s\nRUN %s && /kairon-runtime manifest --root /payload/root --fluxvm-version %s --out /payload/manifest.json\n' \
    "$image" "$2" "$version" | docker build -q -t "kairon-runtime-test:$1" - >/dev/null
}
cleanup() {
  if [[ -n "${vm:-}" ]]; then auth -X DELETE "$api/v1/vms/$vm" >/dev/null 2>&1 || true; fi
  docker rmi kairon-runtime-test:upgrade kairon-runtime-test:broken >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

derive upgrade 'echo upgrade > /payload/root/etc/kairon-test-upgrade'
derive broken 'ln -sf /bin/false /payload/root/usr/local/bin/fluxctl'

echo "== install"
runtime "$image" install --once || fail install
[[ $(curl -s -o /dev/null -w '%{http_code}' "$api/v1/vms") == 401 ]] || fail "the API accepts anonymous requests"
[[ $(stat -c '%a %g' /var/lib/kairon/runtime/shared/token) == "640 65532" ]] || fail "token permissions"

echo "== boot a VM"
arch=$(uname -m)
curl -fsSL -o "$work/cirros.img" "https://download.cirros-cloud.net/0.6.3/cirros-0.6.3-$arch-disk.img"
case $arch in
  x86_64) sum=7d6355852aeb6dbcd191bcda7cd74f1536cfe5cbf8a10495a7283a8396e4b75b ;;
  aarch64) sum=611879b8299363fe60ff0f84982e4da08e63f476e8481170223db982959783cb ;; # needs a test shim, see the guide
esac
echo "$sum  $work/cirros.img" | sha256sum -c - >/dev/null || fail "cirros checksum"
install -m 0644 "$work/cirros.img" /var/lib/fluxvm/images/kairon-runtime-test.img
vm=$(auth -X POST "$api/v1/vms" -d '{"name":"runtime-test","backend":"qemu","image":"/var/lib/fluxvm/images/kairon-runtime-test.img","vcpus":1,"memory_mib":256,"network":{"mode":"tap","netns":true,"mac":"52:54:00:12:34:56"}}' | field id) || fail "create VM"
pid=$(auth "$api/v1/vms/$vm" | field pid)
kill -0 "$pid" || fail "VM is not running"
ns=$(auth "$api/v1/vms/$vm" | field netns)
daemon() { systemctl show -p MainPID --value fluxvm.service; }
in_daemon_netns() { nsenter -t "$(daemon)" -m -n ip netns exec "$ns" true; }
ready() { for _ in $(seq 60); do curl -fs "$api/readyz" >/dev/null && return 0; sleep 1; done; fail "FluxVM did not come back"; }
same_vm() { [[ $(auth "$api/v1/vms/$vm" | field pid) == "$pid" ]] && kill -0 "$pid" || fail "the VM did not survive $1"; }

echo "== network namespace after a FluxVM restart"
in_daemon_netns || fail "no access to the namespace before any restart"
if ip netns exec "$ns" true 2>/dev/null; then echo "note: the host already sees $ns"; fi
runtime "$image" install --once || fail "reconcile"
ip netns exec "$ns" true || fail "the namespace was not pinned on the host"
for i in 1 2; do
  systemctl restart fluxvm.service
  ready
  in_daemon_netns || fail "ip netns exec fails after restart $i"
done
same_vm "a restart"

echo "== a native Linux container"
oci=docker.io/library/alpine@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
ctr=$(auth -X POST "$api/v1/sandboxes" -d "{\"name\":\"runtime-ctr\",\"runtime\":\"container\",\"trust\":\"trusted\",\"oci\":{\"image\":\"$oci\",\"command\":[\"sleep\",\"900\"],\"read_only_root\":true}}")
ctr_id=$(field id <<<"$ctr") || fail "create container: $ctr"
exec_ctr() { auth -X POST "$api/v1/sandboxes/$ctr_id/process" -d '{"command":"echo container-ok; cat /etc/alpine-release"}'; }
out=$(exec_ctr)
[[ $out == *container-ok* ]] || fail "exec in the container: $out $(auth "$api/v1/sandboxes/$ctr_id/logs")"
systemctl restart fluxvm.service
ready
out=$(exec_ctr)
[[ $out == *container-ok* ]] || fail "exec in the container after a restart: $out"
auth -f -X DELETE "$api/v1/vms/$ctr_id" >/dev/null || fail "delete the container"

if [[ $(cat /sys/module/apparmor/parameters/enabled 2>/dev/null) == Y ]]; then
  echo "== AppArmor"
  [[ $(cat "/proc/$(daemon)/attr/current") == "kairon-fluxvm (enforce)" ]] || fail "the daemon is not confined: $(cat "/proc/$(daemon)/attr/current")"
  [[ $(cat "/proc/$pid/attr/current") == "kairon-fluxvm (enforce)" ]] || fail "the VMM is not confined: $(cat "/proc/$pid/attr/current")"
fi

if journalctl -u fluxvm --no-pager | grep -m1 "TCX unavailable"; then echo "note: see above"; fi

echo "== upgrade"
before=$(cat /etc/systemd/system/fluxvm.service)
runtime kairon-runtime-test:upgrade install --once || fail upgrade
[[ $(cat /etc/systemd/system/fluxvm.service) != "$before" ]] || fail "the unit did not change"
same_vm upgrade

echo "== failed upgrade rolls back"
good=$(cat /etc/systemd/system/fluxvm.service)
if runtime kairon-runtime-test:broken install --once --health-timeout=30s; then fail "a broken runtime was accepted"; fi
[[ $(cat /etc/systemd/system/fluxvm.service) == "$good" ]] || fail "unit not restored"
for _ in $(seq 30); do curl -fs "$api/readyz" >/dev/null && break; sleep 1; done
same_vm rollback

echo "== remove is refused while a VM exists"
if runtime kairon-runtime-test:upgrade remove --once; then fail "removed with a VM present"; fi
same_vm "a refused removal"

echo "== remove"
auth -f -X DELETE "$api/v1/vms/$vm" >/dev/null || fail "delete VM"
vm=
runtime kairon-runtime-test:upgrade remove --once || fail remove
[[ ! -e /etc/fluxvm.toml && ! -e /etc/systemd/system/fluxvm.service ]] || fail "files left behind"
[[ -e /var/lib/fluxvm/vms.json ]] || fail "FluxVM state was removed"
[[ ! -e /etc/apparmor.d/kairon-runtime && ! -e /var/lib/kairon/runtime/bin/fluxvm-container-run ]] || fail "profile or launcher left behind"
if grep -q '^kairon-fluxvm' /sys/kernel/security/apparmor/profiles 2>/dev/null; then fail "profile still loaded"; fi
denials=$(journalctl -k --since "$started" --no-pager | grep 'apparmor="DENIED"' | grep kairon- || true)
[[ -z "$denials" ]] || fail "AppArmor denials: $denials"
rm -f /var/lib/fluxvm/images/kairon-runtime-test.img
echo "PASS"

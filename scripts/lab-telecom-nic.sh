#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

# Virtual NIC options drill for telecom qualification (phase 3 of
# docs/telecom-qualification.md): the software data paths a telecom guest can
# use besides a passthrough VF. It reports:
#
#   virtio-net-floor
#       Zero-loss throughput and latency of the plain virtio-net path (kernel
#       vhost) with the phase 2 DPDK test. Needs a DPDK guest image and a
#       traffic generator host; this script has neither, so it is always
#       "not run" and says so. It never invents a number.
#   vhost-user-net-support
#       Whether the Machine API offers a vhost-user-net NIC at all, read from
#       the Machine CRD on the cluster (the phase 3 gap question). Absent is a
#       gap, recorded as "not run" with the reason; present only means the
#       option is declared, not that it works, so it is never a "pass" either.
#   vhost-user-net
#       The phase 2 measures on a vhost-user-net NIC. Needs the option to
#       exist (above), the DPDK image and a traffic generator: "not run"
#       until all three are there.
#
# and prints COMPATIBILITY.md rows. No Machine is created and nothing on the
# cluster or the node is changed: the only call is a read of the Machine CRD.
#
# Usage:
#   lab-telecom-nic.sh [--node=NAME] [--image=PATH]
#
# --node and --image are accepted so lab-run.sh can pass its usual inputs;
# the node is only named in the notes. Needs KAIRON_KUBE_* (lib/lab.sh).
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib/lab.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lab.sh"

NODE="-"
for arg in "$@"; do
  case "$arg" in
    --node=*) NODE="${arg#*=}" ;;
    --image=*) ;;
    *) echo "unknown flag $arg" >&2; exit 1 ;;
  esac
done

declare -A RESULT NOTE
result() { RESULT[$1]="$2"; NOTE[$1]="$3"; lab_log "$1: $2 -- $3"; }

NEED_HARNESS="needs a DPDK guest image with testpmd and a traffic generator host (the phase 2 harness); none is wired into the lab yet"

result virtio-net-floor "not run" "$NEED_HARNESS"

# --- vhost-user-net-support --------------------------------------------------
crd=""
if ! crd="$(kube_curl GET "apis/apiextensions.k8s.io/v1/customresourcedefinitions/machines.kairon.zyvor.dev" 2>/dev/null)" || [[ -z "$crd" ]]; then
  result vhost-user-net-support "not run" "could not read the Machine CRD from the cluster"
  result vhost-user-net "not run" "could not read the Machine CRD from the cluster; also $NEED_HARNESS"
else
  # Any text in the schema (enum value, field name or description) naming a
  # vhost-user NIC. vhost-user-blk is a disk bus, not a NIC.
  hits="$(grep -o -i -E 'vhost-?user-?net' <<< "$crd" | sort -fu | paste -sd, - || true)"
  if [[ -z "$hits" ]]; then
    result vhost-user-net-support "not run" "gap: the Machine CRD has no vhost-user-net NIC (only vhost-user-blk disks). Decide with the FluxVM owner whether to build it; do not claim it"
    result vhost-user-net "not run" "blocked: no vhost-user-net option exists (see vhost-user-net-support)"
  else
    result vhost-user-net-support "not run" "the Machine CRD mentions $hits; that shows the option is declared, not that it works. Needs the phase 2 measures"
    result vhost-user-net "not run" "$NEED_HARNESS"
  fi
fi

today="$(date -u +%Y-%m-%d)"
echo
for c in virtio-net-floor vhost-user-net-support vhost-user-net; do
  echo "| Dataplane: $c | ${RESULT[$c]:-not run} | $today | Node $NODE, ${NOTE[$c]:-earlier step failed} |"
done

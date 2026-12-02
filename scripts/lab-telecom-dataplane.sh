#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

# SR-IOV and DPDK data-plane drill for telecom qualification (phase 2 of
# docs/telecom-qualification.md). Cases:
#
#   vf-l2fwd         zero-loss throughput of a pinned, hugepage-backed guest with
#                    one VF against the agreed fraction of bare metal.
#   latency          p50/p99/p99.9/max against the agreed bound.
#   pinning-effect   the same test without cpuPinning and hugepages (report only).
#   cross-numa       the same test with the VF on the wrong NUMA node (report only).
#   noisy-neighbour  the same test while a neighbour VM stresses the node.
#   vf-stop-start    stop and start: the same VF comes back and traffic resumes.
#   vf-delete        delete: the VF is free again, no 1Gi hugepage or QEMU leaks.
#
# This script cannot generate traffic. Every measuring case calls the command
# given by --traffic-cmd (run locally, normally a wrapper that drives TRex or
# pktgen on the generator host and the DPDK guest) with the environment
# TRAFFIC_CASE (vf-l2fwd, latency, pinning-effect, noisy-neighbour,
# vf-stop-start), MACHINE, NAMESPACE, NODE and VF_BDF. The command owns the
# pass bound: exit 0 is a pass, anything else a fail, and its last output line
# is the row's notes (put the numbers there). Without --traffic-cmd those cases
# are reported "not run"; nothing is ever passed without a measurement.
#
# Hardware the node lacks is reported "not run" with the reason: an allocatable
# SR-IOV VF, a free 1Gi hugepage, pinnable CPUs, a second NUMA node
# (cross-numa), --dpdk-image, --traffic-cmd, --noise-cmd, --node-ssh.
# The Machines it creates are deleted on exit.
#
# Usage:
#   lab-telecom-dataplane.sh --node=NAME --image=PATH [--dpdk-image=PATH]
#       [--traffic-cmd=CMD] [--noise-cmd=CMD] [--node-ssh=TARGET]
#       [--namespace=ns] [--timeout=600]
#   --noise-cmd   starts the stress load for noisy-neighbour (run locally with
#                 NEIGHBOUR set to the neighbour Machine; it must return).
#   --node-ssh    ssh target for --node, used by vf-delete to look for a leaked
#                 QEMU process.
#
# Needs KAIRON_KUBE_* (lib/lab.sh).
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib/lab.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lab.sh"

NAMESPACE="${KAIRON_HW_NAMESPACE:-default}"
# Scheduling and device checks do not need a guest IP (user-mode networking has
# none). Set KAIRON_HW_REQUIRE_GUEST_IP=1 to require one.
export KAIRON_HW_REQUIRE_GUEST_IP="${KAIRON_HW_REQUIRE_GUEST_IP:-0}"
NODE=""; IMAGE=""; DPDK_IMAGE=""; TRAFFIC_CMD=""; NOISE_CMD=""; NODE_SSH=""; TIMEOUT=600
for arg in "$@"; do
  case "$arg" in
    --namespace=*) NAMESPACE="${arg#*=}" ;;
    --node=*) NODE="${arg#*=}" ;;
    --image=*) IMAGE="${arg#*=}" ;;
    --dpdk-image=*) DPDK_IMAGE="${arg#*=}" ;;
    --traffic-cmd=*) TRAFFIC_CMD="${arg#*=}" ;;
    --noise-cmd=*) NOISE_CMD="${arg#*=}" ;;
    --node-ssh=*) NODE_SSH="${arg#*=}" ;;
    --timeout=*) TIMEOUT="${arg#*=}" ;;
    *) echo "unknown flag $arg" >&2; exit 1 ;;
  esac
done
[[ -n "$NODE" && -n "$IMAGE" ]] || { echo "usage: $0 --node=NAME --image=PATH [--dpdk-image=PATH] [--traffic-cmd=CMD] [--noise-cmd=CMD] [--node-ssh=TARGET]" >&2; exit 1; }

STAMP="$(date -u +%m%d%H%M%S)"
CREATED=()
declare -A RESULT NOTE
result() { RESULT[$1]="$2"; NOTE[$1]="$3"; lab_log "$1: $2 -- $3"; }

cleanup() {
  local m
  for m in "${CREATED[@]}"; do kube_curl DELETE "$(machine_path "$NAMESPACE" "$m")" >/dev/null 2>&1 || true; done
}
trap cleanup EXIT

topology() { kube_curl GET "$LAB_API/nodetopologies/$NODE" 2>/dev/null || true; }
status_message() { machine_field "$NAMESPACE" "$1" '(o.get("status") or {}).get("message") or ""' 2>/dev/null || true; }
machine_gone() { local rc=0; kube_exists "$(machine_path "$NAMESPACE" "$1")" || rc=$?; [[ $rc == 1 ]]; }
delete_machine() {
  kube_curl DELETE "$(machine_path "$NAMESPACE" "$1")" >/dev/null 2>&1 || true
  wait_until 300 "$1 deleted" machine_gone "$1" || true
}
set_power() { kube_curl PATCH "$(machine_path "$NAMESPACE" "$1")" "{\"spec\":{\"powerState\":\"$2\"}}" application/merge-patch+json >/dev/null; }

# summarize TOPOLOGY_JSON -- "free_vf_bdf free_1g_pages numa_nodes"
summarize() {
  python3 - "$1" <<'EOF'
import json, sys
try:
    st = json.loads(sys.argv[1])["status"]
except Exception:
    st = {}
vf = next((d["bdf"] for d in st.get("devices") or [] if d.get("physfn") and d.get("allocatable") and not d.get("allocated")), "-")
nodes = st.get("numaNodes") or []
free = sum(h["free"] for n in nodes for h in n.get("hugepages") or [] if h["size"] == "1Gi")
print(vf, free, len(nodes))
EOF
}

# create_machine NAME IMAGE CPU MEMORY TUNED(true|false) WITH_VF(true|false)
# TUNED = cpuPinning, 1Gi hugepages and single-numa-node placement.
create_machine() {
  local body
  body="$(python3 - "$@" "$NODE" <<'EOF'
import json, sys
name, image, cpu, mem, tuned, vf, node = sys.argv[1:8]
spec = {
    "image": {"path": image},
    "resources": {"cpu": cpu, "memory": mem},
    "runtime": {"backend": "qemu"},
    "placement": {"nodeSelector": {"kubernetes.io/hostname": node}},
    "powerState": "Running",
}
if tuned == "true":
    spec["resources"]["cpuPinning"] = True
    spec["resources"]["hugepages"] = True
    spec["topology"] = {"policy": "single-numa-node", "hugepageSize": "1Gi"}
if vf == "true":
    spec["devices"] = [{"name": "vf", "class": "nic", "virtualFunction": True}]
print(json.dumps({"apiVersion": "kairon.zyvor.dev/v1", "kind": "Machine",
                  "metadata": {"name": name, "labels": {"kairon.zyvor.dev/lab": "telecom-dataplane"}}, "spec": spec}))
EOF
)"
  kube_curl POST "$LAB_API/namespaces/$NAMESPACE/machines" "$body" >/dev/null
  CREATED+=("$1")
}
held_vf() { machine_field "$NAMESPACE" "$1" '",".join(d.get("bdf", "") for d in ((o.get("spec") or {}).get("topologyAllocation") or {}).get("devices") or [])' 2>/dev/null || true; }

# traffic CASE MACHINE VF_BDF -- run --traffic-cmd; sets TRAFFIC_RC and TRAFFIC_OUT.
traffic() {
  local out
  TRAFFIC_RC=0
  out="$(TRAFFIC_CASE="$1" MACHINE="$2" NAMESPACE="$NAMESPACE" NODE="$NODE" VF_BDF="$3" bash -c "$TRAFFIC_CMD" 2>&1)" || TRAFFIC_RC=$?
  TRAFFIC_OUT="$(printf '%s\n' "$out" | tail -n 1)"
}
# record CASE [report] -- turn the last traffic result into a row.
record() {
  local out="${TRAFFIC_OUT:-no output}"
  out="${out//|//}"
  if (( TRAFFIC_RC == 0 )); then
    result "$1" pass "${2:+report only: }${out:0:200}"
  else
    result "$1" fail "traffic command exited $TRAFFIC_RC: ${out:0:160}"
  fi
}

NT="$(topology)"
read -r VF HP NUMA <<<"$(summarize "$NT")"
pinnable="$(kube_curl GET "api/v1/nodes/$NODE" 2>/dev/null | json_eval '(o["metadata"].get("labels") or {}).get("kairon.zyvor.dev/pinnable-cpus") or ""' 2>/dev/null || true)"
npin="$(python3 - "$pinnable" <<'EOF'
import sys
out = set()
try:
    for part in sys.argv[1].replace("_", ",").split(","):
        if part:
            lo, _, hi = part.partition("-")
            out.update(range(int(lo), int(hi or lo) + 1))
except ValueError:
    pass
print(len(out))
EOF
)"

# Why a device-holding guest cannot be built at all, if it cannot.
hw_gap=""
if [[ "$VF" == "-" ]]; then hw_gap="no allocatable SR-IOV VF on $NODE"
elif (( HP < 1 )); then hw_gap="no free 1Gi hugepage on $NODE (reserve at boot: hugepagesz=1G hugepages=N)"
fi

CASES=(vf-l2fwd latency pinning-effect cross-numa noisy-neighbour vf-stop-start vf-delete)
if [[ -n "$hw_gap" ]]; then
  for c in "${CASES[@]}"; do result "$c" "not run" "$hw_gap"; done
else
  # --- vf-l2fwd and latency (one tuned guest) ---------------------------------
  gap=""
  if (( npin < 4 )); then gap="node $NODE has $npin pinnable CPUs (kairon.zyvor.dev/pinnable-cpus); the guest needs 4"
  elif (( HP < 2 )); then gap="fewer than 2 free 1Gi hugepages on $NODE; the guest needs 2Gi"
  elif [[ -z "$DPDK_IMAGE" ]]; then gap="needs --dpdk-image: a guest with DPDK testpmd and the VF driver"
  elif [[ -z "$TRAFFIC_CMD" ]]; then gap="needs --traffic-cmd: a traffic generator (TRex or pktgen) and its bound"
  fi
  vm="tele-dp-$STAMP"
  if [[ -n "$gap" ]]; then
    for c in vf-l2fwd latency; do result "$c" "not run" "$gap"; done
  else
    create_machine "$vm" "$DPDK_IMAGE" 4 2Gi true true
    if ! wait_until "$TIMEOUT" "$vm Running" machine_healthy "$NAMESPACE" "$vm" "$NODE"; then
      why="$vm (4 pinned vCPUs, 2Gi on 1Gi pages, one VF) never became healthy: $(status_message "$vm")"
      result vf-l2fwd fail "$why"; result latency fail "$why"
    else
      bdf="$(held_vf "$vm")"
      for c in vf-l2fwd latency; do traffic "$c" "$vm" "$bdf"; record "$c"; done
    fi
    delete_machine "$vm"
  fi

  # --- pinning-effect (report only; no pinning, no hugepages) ------------------
  if [[ -n "$gap" ]]; then
    result pinning-effect "not run" "$gap"
  else
    vm="tele-dp-plain-$STAMP"
    create_machine "$vm" "$DPDK_IMAGE" 4 2Gi false true
    if wait_until "$TIMEOUT" "$vm Running" machine_healthy "$NAMESPACE" "$vm" "$NODE"; then
      traffic pinning-effect "$vm" "$(held_vf "$vm")"; record pinning-effect report
    else
      result pinning-effect fail "$vm (unpinned, ordinary memory, one VF) never became healthy: $(status_message "$vm")"
    fi
    delete_machine "$vm"
  fi

  # --- cross-numa --------------------------------------------------------------
  if (( NUMA < 2 )); then
    result cross-numa "not run" "$NODE has $NUMA NUMA node(s); needs two to put the VF on the wrong one"
  else
    result cross-numa "not run" "$NODE has $NUMA NUMA nodes, but no Machine field forces a VF onto a non-local NUMA node yet (single-numa-node refuses it); measure it by hand"
  fi

  # --- noisy-neighbour ---------------------------------------------------------
  if [[ -n "$gap" ]]; then
    result noisy-neighbour "not run" "$gap"
  elif [[ -z "$NOISE_CMD" ]]; then
    result noisy-neighbour "not run" "needs --noise-cmd: the CPU and memory stress for the neighbour VM"
  else
    vm="tele-dp-$STAMP"; nb="tele-dp-noise-$STAMP"
    create_machine "$vm" "$DPDK_IMAGE" 4 2Gi true true
    create_machine "$nb" "$IMAGE" 2 1Gi false false
    if ! wait_until "$TIMEOUT" "$vm Running" machine_healthy "$NAMESPACE" "$vm" "$NODE" ||
       ! wait_until "$TIMEOUT" "$nb Running" machine_healthy "$NAMESPACE" "$nb" "$NODE"; then
      result noisy-neighbour fail "$vm or $nb never became healthy"
    elif ! NEIGHBOUR="$nb" NAMESPACE="$NAMESPACE" NODE="$NODE" bash -c "$NOISE_CMD" >/dev/null 2>&1; then
      result noisy-neighbour fail "--noise-cmd failed to start the neighbour load"
    else
      traffic noisy-neighbour "$vm" "$(held_vf "$vm")"; record noisy-neighbour
    fi
    delete_machine "$nb"; delete_machine "$vm"
  fi

  # --- vf-stop-start -----------------------------------------------------------
  if [[ -z "$DPDK_IMAGE" || -z "$TRAFFIC_CMD" ]]; then
    result vf-stop-start "not run" "needs --dpdk-image and --traffic-cmd: traffic must resume after the restart"
  else
    vm="tele-dp-ss-$STAMP"
    create_machine "$vm" "$DPDK_IMAGE" 2 2Gi false true
    if ! wait_until "$TIMEOUT" "$vm Running" machine_healthy "$NAMESPACE" "$vm" "$NODE"; then
      result vf-stop-start fail "$vm never became healthy: $(status_message "$vm")"
    else
      before="$(held_vf "$vm")"
      set_power "$vm" Stopped
      phase_stopped() { [[ "$(machine_phase "$NAMESPACE" "$vm" 2>/dev/null)" == Stopped ]]; }
      if ! wait_until "$TIMEOUT" "$vm Stopped" phase_stopped; then
        result vf-stop-start fail "$vm did not reach Stopped"
      else
        set_power "$vm" Running
        if ! wait_until "$TIMEOUT" "$vm Running again" machine_healthy "$NAMESPACE" "$vm" "$NODE"; then
          result vf-stop-start fail "$vm did not run again: $(status_message "$vm")"
        else
          after="$(held_vf "$vm")"
          if [[ -z "$before" || "$before" != "$after" ]]; then
            result vf-stop-start fail "VF changed or was lost over stop/start: '$before' then '$after'"
          else
            traffic vf-stop-start "$vm" "$after"; record vf-stop-start
          fi
        fi
      fi
    fi
    delete_machine "$vm"
  fi

  # --- vf-delete ---------------------------------------------------------------
  if [[ -z "$NODE_SSH" ]]; then
    result vf-delete "not run" "needs --node-ssh: the QEMU process leak check runs on $NODE"
  elif (( npin < 2 )); then
    result vf-delete "not run" "node $NODE has $npin pinnable CPUs; the check guest needs 2"
  else
    vm="tele-dp-del-$STAMP"
    read -r _ hp_before _ <<<"$(summarize "$(topology)")"
    create_machine "$vm" "$IMAGE" 2 1Gi true true
    if ! wait_until "$TIMEOUT" "$vm Running" machine_healthy "$NAMESPACE" "$vm" "$NODE"; then
      result vf-delete fail "$vm never became healthy: $(status_message "$vm")"
      delete_machine "$vm"
    else
      bdf="$(held_vf "$vm")"
      rid="$(machine_field "$NAMESPACE" "$vm" '(o.get("status") or {}).get("runtimeID") or ""' 2>/dev/null || true)"
      delete_machine "$vm"
      sleep 10
      read -r vf_after hp_after _ <<<"$(summarize "$(topology)")"
      leaked=0
      if [[ -n "$rid" ]] && lab_ssh "$NODE_SSH" "pgrep -f 'qemu.*$rid' >/dev/null" 2>/dev/null; then leaked=1; fi
      if [[ -z "$bdf" || -z "$rid" ]]; then
        result vf-delete fail "could not read the VF or runtimeID of $vm before deleting it"
      elif (( leaked )); then
        result vf-delete fail "a QEMU process for $rid survived the delete"
      elif [[ "$vf_after" == "-" ]]; then
        result vf-delete fail "no VF is allocatable again after deleting $vm (held $bdf)"
      elif (( hp_after < hp_before )); then
        result vf-delete fail "1Gi hugepages free $hp_before before, $hp_after after: leaked"
      else
        result vf-delete pass "VF $bdf free again, 1Gi pages free $hp_before to $hp_after, no QEMU for $rid"
      fi
    fi
  fi
fi

today="$(date -u +%Y-%m-%d)"
rc=0
echo
for c in "${CASES[@]}"; do
  r="${RESULT[$c]:-not run}"
  [[ "$r" == fail ]] && rc=1
  echo "| Dataplane: $c | $r | $today | Node $NODE, ${NOTE[$c]:-earlier step failed} |"
done
exit "$rc"

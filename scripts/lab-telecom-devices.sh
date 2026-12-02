#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

# Device and pinned-CPU lifecycle drill for telecom qualification (phase 4 of
# docs/telecom-qualification.md). On --node it checks:
#
#   pinned-cpu-exhaustion
#       One Machine takes every pinnable CPU; a second stays Pending with a
#       reason that says no CPUs are free; once the first is deleted the
#       second runs. Needs the kairon.zyvor.dev/pinnable-cpus label on the
#       node (8 CPUs or fewer, so one Machine can take them all).
#   live-migration-with-vf
#       A Machine holding an SR-IOV VF is refused a live migration (VFIO
#       cannot live-migrate) and is left running on its source node. Needs
#       --node-b and an allocatable VF on --node.
#   cold-migration-with-vf
#       The same Machine cold-migrates and comes up on --node-b holding a VF
#       that is in --node-b's topology. Needs --node-b and an allocatable VF
#       on both nodes.
#   hotplug-nic
#       A NIC added to and removed from a running Machine; the Machine stays
#       Running throughout. Needs --bridge (a host bridge on --node).
#
# and prints COMPATIBILITY.md rows. Cases the hardware cannot run are
# reported "not run" with the reason. The Machines it creates are deleted on
# exit.
#
# Usage:
#   lab-telecom-devices.sh --node=NAME --image=PATH [--node-b=NAME]
#       [--bridge=NAME] [--namespace=ns] [--timeout=600]
#
# Needs KAIRON_KUBE_* (lib/lab.sh).
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib/lab.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lab.sh"

NAMESPACE="${KAIRON_HW_NAMESPACE:-default}"
# These cases test scheduling, devices and migration, not guest networking, so
# a Machine counts as healthy without a guest IP (user-mode networking has
# none). Set KAIRON_HW_REQUIRE_GUEST_IP=1 to require one.
export KAIRON_HW_REQUIRE_GUEST_IP="${KAIRON_HW_REQUIRE_GUEST_IP:-0}"
NODE=""; NODE_B=""; IMAGE=""; BRIDGE=""; TIMEOUT=600
for arg in "$@"; do
  case "$arg" in
    --namespace=*) NAMESPACE="${arg#*=}" ;;
    --node=*) NODE="${arg#*=}" ;;
    --node-b=*) NODE_B="${arg#*=}" ;;
    --image=*) IMAGE="${arg#*=}" ;;
    --bridge=*) BRIDGE="${arg#*=}" ;;
    --timeout=*) TIMEOUT="${arg#*=}" ;;
    *) echo "unknown flag $arg" >&2; exit 1 ;;
  esac
done
[[ -n "$NODE" && -n "$IMAGE" ]] || { echo "usage: $0 --node=NAME --image=PATH [--node-b=NAME] [--bridge=NAME]" >&2; exit 1; }

STAMP="$(date -u +%m%d%H%M%S)"
CREATED=()
declare -A RESULT NOTE
result() { RESULT[$1]="$2"; NOTE[$1]="$3"; lab_log "$1: $2 -- $3"; }

cleanup() {
  local m
  for m in "${CREATED[@]}"; do kube_curl DELETE "$(machine_path "$NAMESPACE" "$m")" >/dev/null 2>&1 || true; done
}
trap cleanup EXIT

topology_of() { kube_curl GET "$LAB_API/nodetopologies/$1" 2>/dev/null || true; }

# create_machine NAME NODE CPU MEMORY POLICY CPU_PINNING DEVICES_JSON
create_machine() {
  local body
  body="$(python3 - "$1" "$2" "$3" "$4" "$5" "$6" "${7:-[]}" "$IMAGE" <<'EOF'
import json, sys
name, node, cpu, mem, policy, pinning, devices, image = sys.argv[1:9]
spec = {
    "image": {"path": image},
    "resources": {"cpu": cpu, "memory": mem},
    "runtime": {"backend": "qemu"},
    "placement": {"nodeSelector": {"kubernetes.io/hostname": node}},
    "powerState": "Running",
}
if pinning == "true":
    spec["resources"]["cpuPinning"] = True
if policy != "-":
    spec["topology"] = {"policy": policy}
if json.loads(devices):
    spec["devices"] = json.loads(devices)
print(json.dumps({"apiVersion": "kairon.zyvor.dev/v1", "kind": "Machine",
                  "metadata": {"name": name, "labels": {"kairon.zyvor.dev/lab": "telecom-devices"}}, "spec": spec}))
EOF
)"
  kube_curl POST "$LAB_API/namespaces/$NAMESPACE/machines" "$body" >/dev/null
  CREATED+=("$1")
}

scheduled_reason() {
  machine_field "$NAMESPACE" "$1" 'next(((c.get("reason") or "") for c in ((o.get("status") or {}).get("conditions") or []) if c.get("type") == "Scheduled"), "")'
}
status_message() { machine_field "$NAMESPACE" "$1" '(o.get("status") or {}).get("message") or ""' 2>/dev/null || true; }
# pending_refused NAME -- Pending, no node, and a Scheduled reason.
pending_refused() {
  [[ "$(machine_phase "$NAMESPACE" "$1" 2>/dev/null)" == Pending && -z "$(machine_node "$NAMESPACE" "$1" 2>/dev/null)" && -n "$(scheduled_reason "$1" 2>/dev/null)" ]]
}
machine_gone() { local rc=0; kube_exists "$(machine_path "$NAMESPACE" "$1")" || rc=$?; [[ $rc == 1 ]]; }
delete_machine() {
  kube_curl DELETE "$(machine_path "$NAMESPACE" "$1")" >/dev/null 2>&1 || true
  wait_until 300 "$1 deleted" machine_gone "$1" || true
}

# free_vf TOPOLOGY_JSON -- the BDF of an allocatable, unused SR-IOV VF.
free_vf() {
  python3 - "$1" <<'EOF'
import json, sys
try:
    devs = json.loads(sys.argv[1])["status"].get("devices") or []
except Exception:
    devs = []
for d in devs:
    if d.get("physfn") and d.get("allocatable") and not d.get("allocated"):
        print(d["bdf"]); break
EOF
}
VF_DEV='[{"name":"vf","class":"nic","virtualFunction":true}]'

NT_A="$(topology_of "$NODE")"
NT_B=""; [[ -z "$NODE_B" ]] || NT_B="$(topology_of "$NODE_B")"

# --- pinned-cpu-exhaustion ---------------------------------------------------
pinnable="$(kube_curl GET "api/v1/nodes/$NODE" | json_eval '(o["metadata"].get("labels") or {}).get("kairon.zyvor.dev/pinnable-cpus") or ""')"
npin="$(python3 - "$pinnable" <<'EOF'
import sys
out = set()
for part in sys.argv[1].replace("_", ",").split(","):
    if part:
        lo, _, hi = part.partition("-")
        out.update(range(int(lo), int(hi or lo) + 1))
print(len(out))
EOF
)"
if (( npin < 1 )); then
  result pinned-cpu-exhaustion "not run" "node $NODE has no kairon.zyvor.dev/pinnable-cpus label"
elif (( npin > 8 )); then
  result pinned-cpu-exhaustion "not run" "node $NODE has $npin pinnable CPUs; narrow the label to 8 or fewer so one Machine can take them all"
else
  pa="tele-pin-a-$STAMP"; pb="tele-pin-b-$STAMP"
  create_machine "$pa" "$NODE" "$npin" 1Gi - true
  if ! wait_until "$TIMEOUT" "$pa Running" machine_healthy "$NAMESPACE" "$pa"; then
    result pinned-cpu-exhaustion fail "$pa ($npin pinned vCPUs) never became healthy: $(status_message "$pa")"
  else
    create_machine "$pb" "$NODE" 1 1Gi - true
    if ! wait_until 120 "$pb refused while $pa holds every pinnable CPU" pending_refused "$pb"; then
      result pinned-cpu-exhaustion fail "$pb was not refused with all $npin pinnable CPUs in use: phase $(machine_phase "$NAMESPACE" "$pb" 2>/dev/null), node '$(machine_node "$NAMESPACE" "$pb" 2>/dev/null)'"
    else
      msg="$(status_message "$pb")"
      sleep 15
      if [[ "$(machine_phase "$NAMESPACE" "$pb" 2>/dev/null)" == Running ]]; then
        result pinned-cpu-exhaustion fail "$pb started although $pa still held every pinnable CPU (oversubscribed)"
      else
        delete_machine "$pa"
        if wait_until "$TIMEOUT" "$pb Running once $pa is gone" machine_healthy "$NAMESPACE" "$pb"; then
          result pinned-cpu-exhaustion pass "$npin pinnable CPU(s): $pa took all, $pb stayed Pending (${msg:0:90}); after deleting $pa, $pb ran"
        else
          result pinned-cpu-exhaustion fail "$pb did not run after $pa was deleted: the CPUs were not released"
        fi
      fi
    fi
  fi
  delete_machine "$pb"; delete_machine "$pa"
fi

# --- live-migration-with-vf and cold-migration-with-vf ------------------------
vf_a="$(free_vf "$NT_A")"
vf_b="$(free_vf "$NT_B")"
vm="tele-vf-$STAMP"
if [[ -z "$vf_a" ]]; then
  result live-migration-with-vf "not run" "no allocatable SR-IOV VF on $NODE"
  result cold-migration-with-vf "not run" "no allocatable SR-IOV VF on $NODE"
elif [[ -z "$NODE_B" ]]; then
  result live-migration-with-vf "not run" "needs --node-b: a second node to migrate to"
  result cold-migration-with-vf "not run" "needs --node-b: a second node to migrate to"
else
  create_machine "$vm" "$NODE" 2 1Gi none false "$VF_DEV"
  if ! wait_until "$TIMEOUT" "$vm Running" machine_healthy "$NAMESPACE" "$vm" "$NODE"; then
    why="$vm with a VF never became healthy on $NODE: $(status_message "$vm")"
    result live-migration-with-vf fail "$why"
    result cold-migration-with-vf fail "$why"
  else
    # Live: must be refused, and the Machine must stay where it is.
    mig="$(start_migration "$NAMESPACE" "$vm" "$NODE_B" live tele-live || true)"
    if [[ -z "$mig" ]]; then
      result live-migration-with-vf fail "could not create the live MachineMigration"
    else
      migration_done() { migration_in "$NAMESPACE" "$mig" Failed Blocked Succeeded Cancelled NeedsRecovery; }
      if ! wait_until 180 "$mig to settle" migration_done; then
        result live-migration-with-vf fail "$mig still $(migration_phase "$NAMESPACE" "$mig") after 180s: expected it to be refused"
      else
        mphase="$(migration_phase "$NAMESPACE" "$mig")"
        mmsg="$(migration_field "$NAMESPACE" "$mig" '(o.get("status") or {}).get("message") or ""' 2>/dev/null || true)"
        stays="$(machine_node "$NAMESPACE" "$vm" 2>/dev/null || true)"
        if [[ "$mphase" == Succeeded ]]; then
          result live-migration-with-vf fail "a live migration of a VFIO device Machine succeeded; expected a refusal"
        elif [[ "$mmsg" != *"cannot live-migrate"* ]]; then
          result live-migration-with-vf fail "$mphase without the VFIO refusal reason: ${mmsg:0:140}"
        elif [[ "$stays" != "$NODE" ]] || ! machine_healthy "$NAMESPACE" "$vm" "$NODE"; then
          result live-migration-with-vf fail "refused, but $vm is no longer healthy on $NODE (node '$stays', phase $(machine_phase "$NAMESPACE" "$vm" 2>/dev/null))"
        else
          result live-migration-with-vf pass "$mphase: ${mmsg:0:110}; $vm still healthy on $NODE"
        fi
      fi
    fi
    # Cold: must move and hold a VF on the other node.
    if [[ -z "$vf_b" ]]; then
      result cold-migration-with-vf "not run" "no allocatable SR-IOV VF on $NODE_B"
    else
      mig="$(start_migration "$NAMESPACE" "$vm" "$NODE_B" cold tele-cold || true)"
      if [[ -z "$mig" ]]; then
        result cold-migration-with-vf fail "could not create the cold MachineMigration"
      else
        migration_ok() { migration_in "$NAMESPACE" "$mig" Succeeded Failed Blocked Cancelled NeedsRecovery; }
        wait_until "$TIMEOUT" "$mig to settle" migration_ok || true
        mphase="$(migration_phase "$NAMESPACE" "$mig")"
        if [[ "$mphase" != Succeeded ]]; then
          result cold-migration-with-vf fail "$mig ended $mphase: $(migration_field "$NAMESPACE" "$mig" '(o.get("status") or {}).get("message") or ""' 2>/dev/null | cut -c1-140)"
        elif ! wait_until "$TIMEOUT" "$vm Running on $NODE_B" machine_healthy "$NAMESPACE" "$vm" "$NODE_B"; then
          result cold-migration-with-vf fail "migration Succeeded but $vm is not healthy on $NODE_B"
        else
          held="$(machine_field "$NAMESPACE" "$vm" 'json.dumps([d.get("bdf") for d in ((o.get("spec") or {}).get("topologyAllocation") or {}).get("devices") or []])')"
          nt_b="$(topology_of "$NODE_B")"
          if out="$(python3 - "$held" "$nt_b" <<'EOF' 2>&1
import json, sys
held, nt = json.loads(sys.argv[1]), json.loads(sys.argv[2])["status"].get("devices") or []
if not held:
    sys.exit("the Machine holds no allocated device after the move")
known = {d["bdf"] for d in nt if d.get("physfn")}
bad = [b for b in held if b not in known]
if bad:
    sys.exit(f"allocated {bad} are not SR-IOV VFs on the target node")
print("holds VF " + ", ".join(held) + " on the target node")
EOF
)"; then
            result cold-migration-with-vf pass "moved to $NODE_B; $out"
          else
            result cold-migration-with-vf fail "$out"
          fi
        fi
      fi
    fi
  fi
  delete_machine "$vm"
fi

# --- hotplug-nic -------------------------------------------------------------
if [[ -z "$BRIDGE" ]]; then
  result hotplug-nic "not run" "needs --bridge NAME (a host bridge on $NODE)"
else
  hn="tele-nic-$STAMP"
  create_machine "$hn" "$NODE" 1 256Mi - false
  if ! wait_until "$TIMEOUT" "$hn Running" machine_healthy "$NAMESPACE" "$hn"; then
    result hotplug-nic fail "$hn never became healthy: $(status_message "$hn")"
  else
    nics() { "$KAIRONCTL" nic list "$hn" --namespace "$NAMESPACE" 2>/dev/null; }
    has_nic() { nics | grep -q "tele0"; }
    no_nic() { ! has_nic; }
    if ! "$KAIRONCTL" nic add "$hn" tele0 --bridge "$BRIDGE" --namespace "$NAMESPACE" >/dev/null 2>&1; then
      result hotplug-nic fail "kaironctl nic add tele0 --bridge $BRIDGE failed"
    elif ! wait_until 120 "tele0 listed" has_nic; then
      result hotplug-nic fail "tele0 was added but never listed"
    elif ! machine_healthy "$NAMESPACE" "$hn"; then
      result hotplug-nic fail "$hn is no longer healthy after adding tele0"
    elif ! "$KAIRONCTL" nic remove "$hn" tele0 --namespace "$NAMESPACE" >/dev/null 2>&1; then
      result hotplug-nic fail "kaironctl nic remove tele0 failed"
    elif ! wait_until 120 "tele0 removed" no_nic; then
      result hotplug-nic fail "tele0 was removed but is still listed"
    elif ! machine_healthy "$NAMESPACE" "$hn"; then
      result hotplug-nic fail "$hn is no longer healthy after removing tele0"
    else
      result hotplug-nic pass "tele0 added on bridge $BRIDGE and removed; $hn stayed Running"
    fi
  fi
  delete_machine "$hn"
fi

today="$(date -u +%Y-%m-%d)"
rc=0
echo
for c in pinned-cpu-exhaustion live-migration-with-vf cold-migration-with-vf hotplug-nic; do
  r="${RESULT[$c]:-not run}"
  [[ "$r" == fail ]] && rc=1
  echo "| Devices: $c | $r | $today | Node $NODE, ${NOTE[$c]:-earlier step failed} |"
done
exit "$rc"

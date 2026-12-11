#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

# NVIDIA GPU drill on one GPU node. NOT RUN ON HARDWARE: this script was
# written before any NVIDIA GPU was available to us, and has only been
# syntax-checked and dry-run on a host without a GPU. Expect to fix it on the
# first real run. A pass printed by it is not a COMPATIBILITY.md pass until a
# person has read the evidence (docs/runbook-nvidia-gpu-lab.md).
#
# It mirrors lab-vgpu.sh, with an NVIDIA GPU instead of the kernel's mbochs
# sample driver. Cases (--cases=a,b,c, default all):
#
#   passthrough  a Machine asking for one whole NVIDIA GPU boots, the guest
#                sees the PCI function and nvidia-smi, and deleting the
#                Machine frees the GPU in NodeTopology
#   vgpu         inventory, health, boot, accounting, stop, start, delete for
#                an NVIDIA vGPU profile (needs the vGPU host driver and licence)
#   mig          a MIG-backed profile boots and the guest's VRAM matches the
#                profile (needs a MIG-capable GPU with MIG instances created)
#   unhealthy    only when the node already reports an Unhealthy GPU: a GPU
#                Machine is not placed on it. The script never injects faults.
#   migration    live migration of a passthrough Machine is refused, then a
#                cold move to --target-node works (needs a second GPU node)
#
# Safety:
#   --dry-run               print what each case would do and change nothing
#   --allow-destructive     required to create, stop, move or delete Machines.
#                           Without it only the read-only inventory and health
#                           steps run and every other case is "not run".
#   --skip-preflight        with --dry-run only: print the plan even on a host
#                           without a GPU
#
# Preflight always runs first and fails cleanly on a host with no NVIDIA GPU
# or no IOMMU. It never binds drivers, loads modules or edits boot settings.
#
# Usage: lab-nvidia.sh --node=NAME --image=PATH [--cases=LIST] [--bdf=BDF]
#        [--vgpu-profile=NAME] [--mig-profile=NAME] [--target-node=NAME]
#        [--namespace=ns] [--timeout=900] [--dry-run] [--allow-destructive]
# --image must hold the NVIDIA guest driver (nvidia-smi in the guest).
# Needs KAIRON_KUBE_* (lib/lab.sh), FLUXVM_URL (default http://127.0.0.1:7788)
# and, for metrics, KAIRON_CONTROLLER_METRICS_URL. Run it on the GPU node.
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib/lab.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lab.sh"

NAMESPACE="${KAIRON_HW_NAMESPACE:-default}"
NODE=""; IMAGE=""; TIMEOUT=900; BDF=""; TARGET=""
VGPU_PROFILE=""; MIG_PROFILE=""
CASES="passthrough,vgpu,mig,unhealthy,migration"
DRY=0; DESTRUCTIVE=0; SKIP_PREFLIGHT=0
FLUXVM_URL="${FLUXVM_URL:-http://127.0.0.1:7788}"
METRICS_URL="${KAIRON_CONTROLLER_METRICS_URL:-http://127.0.0.1:32301/metrics}"
export KAIRON_HW_REQUIRE_GUEST_IP="${KAIRON_HW_REQUIRE_GUEST_IP:-0}"
for arg in "$@"; do
  case "$arg" in
    --namespace=*) NAMESPACE="${arg#*=}" ;;
    --node=*) NODE="${arg#*=}" ;;
    --image=*) IMAGE="${arg#*=}" ;;
    --cases=*) CASES="${arg#*=}" ;;
    --bdf=*) BDF="${arg#*=}" ;;
    --vgpu-profile=*) VGPU_PROFILE="${arg#*=}" ;;
    --mig-profile=*) MIG_PROFILE="${arg#*=}" ;;
    --target-node=*) TARGET="${arg#*=}" ;;
    --timeout=*) TIMEOUT="${arg#*=}" ;;
    --dry-run) DRY=1 ;;
    --allow-destructive) DESTRUCTIVE=1 ;;
    --skip-preflight) SKIP_PREFLIGHT=1 ;;
    *) echo "unknown flag $arg" >&2; exit 1 ;;
  esac
done
[[ -n "$NODE" && -n "$IMAGE" ]] || { echo "usage: $0 --node=NAME --image=PATH [--dry-run] [--allow-destructive]" >&2; exit 1; }
if (( SKIP_PREFLIGHT )) && (( ! DRY )); then
  echo "--skip-preflight is only allowed with --dry-run" >&2; exit 1
fi
for c in ${CASES//,/ }; do
  case "$c" in passthrough|vgpu|mig|unhealthy|migration) ;; *) echo "unknown case $c" >&2; exit 1 ;; esac
done
want() { [[ ",$CASES," == *",$1,"* ]]; }

STAMP="$(date -u +%m%d%H%M%S)"
VM="nvlab-$STAMP"
BIG="nvlab-big-$STAMP"
CREATED=""
result() { printf -v "RES_${1//[^a-z0-9]/_}" '%s' "$2"; printf -v "NOTE_${1//[^a-z0-9]/_}" '%s' "$3"; lab_log "$1: $2 -- $3"; }
res() { local v="RES_${1//[^a-z0-9]/_}"; echo "${!v:-not run}"; }
note() { local v="NOTE_${1//[^a-z0-9]/_}"; echo "${!v:-earlier step failed}"; }
need_destructive() {
  (( DESTRUCTIVE )) && return 0
  result "$1" "not run" "needs --allow-destructive (creates and deletes Machines)"
  return 1
}

# ---------------------------------------------------------------- preflight
nvidia_gpus() {
  local d
  for d in /sys/bus/pci/devices/*; do
    [[ -e "$d/vendor" ]] || continue
    [[ "$(cat "$d/vendor")" == 0x10de ]] || continue
    case "$(cat "$d/class")" in 0x03*) basename "$d" ;; esac
  done
}
preflight() {
  local fails=() gpus
  gpus="$(nvidia_gpus 2>/dev/null || true)"
  [[ -n "$gpus" ]] || fails+=("no NVIDIA GPU found: no PCI function with vendor 0x10de and class 0x03xx under /sys/bus/pci/devices (this drill needs a real NVIDIA GPU on this host)")
  if [[ -z "$(ls /sys/kernel/iommu_groups 2>/dev/null)" ]]; then
    fails+=("IOMMU is off: /sys/kernel/iommu_groups is empty (enable VT-d or AMD-Vi in the BIOS and intel_iommu=on or amd_iommu=on)")
  fi
  [[ -d /sys/bus/pci/drivers/vfio-pci || -d /sys/module/vfio_pci ]] ||
    fails+=("vfio-pci is not available (modprobe vfio-pci)")
  command -v curl >/dev/null || fails+=("curl is missing")
  command -v python3 >/dev/null || fails+=("python3 is missing")
  if (( ! DRY )); then
    [[ -n "${KAIRON_KUBE_URL:-}" && -n "${KAIRON_KUBE_TOKEN:-}" ]] || fails+=("KAIRON_KUBE_URL and KAIRON_KUBE_TOKEN are not set")
    [[ "$IMAGE" == /* ]] || fails+=("--image must be an absolute path on this host")
  fi
  if (( ${#fails[@]} )); then
    echo "preflight FAILED on $(hostname -s): this host cannot run the NVIDIA drill:" >&2
    printf '  - %s\n' "${fails[@]}" >&2
    echo "Nothing was changed." >&2
    return 1
  fi
  lab_log "preflight ok: NVIDIA GPU(s) $(echo "$gpus" | tr '\n' ' ')"
}
if (( SKIP_PREFLIGHT )); then
  lab_log "preflight skipped (--dry-run --skip-preflight); plan only"
else
  preflight || exit 2
fi

# ------------------------------------------------------------------- dry run
plan() {
  cat <<EOF
DRY RUN: nothing below is executed. Node=$NODE namespace=$NAMESPACE image=$IMAGE
Cases: $CASES   (destructive steps need --allow-destructive; this is a plan only)

READ-ONLY (run even without --allow-destructive)
  GET  $FLUXVM_URL/v1/host/mdev                 vGPU parents and profiles
  GET  $FLUXVM_URL/v1/host/gpus/health          per-GPU health
  GET  NodeTopology/$NODE                       devices (vendor 10de), mediatedDevices

EOF
  want passthrough && cat <<EOF
CASE passthrough  [destructive]
  create Machine $VM  devices: [{name: gpu, class: gpu, vendor: nvidia${BDF:+, bdf hint $BDF}}]
  wait Running, then read the guest console probe: NVLAB pci>=1 smi>=1
  check spec.topologyAllocation.devices[0].bdf is an NVIDIA GPU in NodeTopology
  delete Machine $VM; wait until NodeTopology shows the GPU not allocated

EOF
  want vgpu && cat <<EOF
CASE vgpu  [destructive from boot on]
  inventory: /v1/host/mdev lists nvidia-* types with framebuffer_mib; NodeTopology mediatedDevices matches
  health: /v1/host/gpus/health vs NodeTopology device health
  boot: create Machine $VM  devices: [{class: gpu, vendor: nvidia, profile: ${VGPU_PROFILE:-<first free nvidia profile>}}]
        allocation has parent+uuid; FluxVM vfio_devices == uuid; QEMU sysfsdev=<uuid>; guest sees one NVIDIA function
  accounting: Machine $BIG asks for (free+1) of the profile, stays Pending TopologyUnsatisfiable;
        kairon_vgpu_available_instances drops by 1, kairon_gpu_vram_mib allocated == framebuffer
  stop: powerState Stopped removes the instance; free count returns
  start: powerState Running re-creates the same UUID; guest sees the vGPU
  delete: Machine deleted, instance removed

EOF
  want mig && cat <<EOF
CASE mig  [destructive]
  profile ${MIG_PROFILE:-<first NodeTopology type with migSlices>} must carry migSlices and migMemoryGiB
  record: nvidia-smi --query-gpu=name,memory.total,mig.mode.current --format=csv (host, if it can see the GPU)
  boot Machine $VM with the profile; guest nvidia-smi memory.total within 85-105% of migMemoryGiB

EOF
  want unhealthy && cat <<EOF
CASE unhealthy  [destructive, only if a GPU is already Unhealthy]
  read NodeTopology; if no GPU is Unhealthy the case is "not run" (no faults are injected)
  otherwise create a GPU Machine and check its allocation is not the Unhealthy BDF

EOF
  want migration && cat <<EOF
CASE migration  [destructive]  target=${TARGET:-<--target-node required>}
  boot a passthrough Machine on $NODE
  kaironctl migrate $VM --strategy=live --target-node=${TARGET:-?}: expect refusal
        ("cannot live-migrate" / "use strategy cold")
  kaironctl migrate $VM --strategy=cold --target-node=${TARGET:-?}: expect Succeeded,
        Machine Running on the target, guest sees the GPU again
EOF
}
if (( DRY )); then plan; exit 0; fi

# ------------------------------------------------------------------ helpers
flux() {
  local auth=()
  [[ -n "${FLUXVM_TOKEN:-}" ]] && auth=(-H "Authorization: Bearer $FLUXVM_TOKEN")
  curl -fsS "${auth[@]}" "$FLUXVM_URL$1"
}
cleanup() {
  [[ -n "$CREATED" ]] || return 0
  kube_curl DELETE "$(machine_path "$NAMESPACE" "$BIG")" >/dev/null 2>&1 || true
  kube_curl DELETE "$(machine_path "$NAMESPACE" "$VM")" >/dev/null 2>&1 || true
}
trap cleanup EXIT

probe='#!/bin/sh
i=0
while true; do
  i=$((i+1)); pci=0; smi=0; mem=0
  for d in /sys/bus/pci/devices/*; do
    [ "$(cat "$d/vendor")" = 0x10de ] || continue
    case "$(cat "$d/class")" in 0x03*) pci=$((pci+1)) ;; esac
  done
  if command -v nvidia-smi >/dev/null 2>&1; then
    smi=$(nvidia-smi -L 2>/dev/null | grep -c "^GPU")
    mem=$(nvidia-smi --query-gpu=memory.total --format=csv,noheader,nounits 2>/dev/null | head -1 | tr -dc 0-9)
  fi
  echo "NVLAB tick=$i pci=$pci smi=$smi mem=${mem:-0}" > /dev/ttyS0
  sleep 2
done'
# machine_body NAME DEVICES_JSON PIN(1|0)
machine_body() {
  python3 - "$1" "$NODE" "$IMAGE" "$probe" "$2" "$3" <<'EOF'
import json, sys
name, node, image, probe, devices, pin = sys.argv[1:7]
spec = {
    "image": {"path": image},
    "resources": {"cpu": "4", "memory": "8Gi"},
    "runtime": {"backend": "qemu"},
    "devices": json.loads(devices),
    "cloudInit": {
        "writeFiles": [{"path": "/usr/local/bin/nvlab-probe", "content": probe, "permissions": "0755"}],
        "runCmd": ["systemd-run --unit nvlab-probe /usr/local/bin/nvlab-probe"],
    },
}
if pin == "1":
    spec["placement"] = {"nodeSelector": {"kubernetes.io/hostname": node}}
print(json.dumps({"apiVersion": "kairon.zyvor.dev/v1", "kind": "Machine",
                  "metadata": {"name": name, "labels": {"kairon.zyvor.dev/lab": "nvidia"}}, "spec": spec}))
EOF
}
create_machine() { kube_curl POST "$LAB_API/namespaces/$NAMESPACE/machines" "$(machine_body "$1" "$2" "${3:-1}")" >/dev/null; CREATED=1; }
delete_machine() { kube_curl DELETE "$(machine_path "$NAMESPACE" "$1")" >/dev/null 2>&1 || true; }
machine_gone() { ! kube_curl GET "$(machine_path "$NAMESPACE" "$1")" >/dev/null 2>&1; }
field() { machine_field "$NAMESPACE" "$2" "$1" 2>/dev/null || true; }
phase_is() { [[ "$(field '(o.get("status") or {}).get("phase") or ""' "$VM")" == "$1" ]]; }
set_power() {
  kube_curl PATCH "$(machine_path "$NAMESPACE" "$VM")" "{\"spec\":{\"powerState\":\"$1\"}}" application/merge-patch+json >/dev/null
}
runtime_id() { field '(o.get("status") or {}).get("runtimeID") or ""' "$VM"; }
alloc_field() { field "\",\".join(d.get(\"$1\",\"\") for d in ((o.get(\"spec\") or {}).get(\"topologyAllocation\") or {}).get(\"devices\") or [])" "$VM"; }
status_msg() { field '(o.get("status") or {}).get("phase") or ""' "$1"; }
last_probe() {
  local rid
  rid="$(runtime_id)"
  [[ -n "$rid" ]] || return 1
  flux "/v1/vms/$rid/logs?lines=400" 2>/dev/null | tr -d '\r' | grep -o 'NVLAB tick=[0-9]* pci=[0-9]* smi=[0-9]* mem=[0-9]*' | tail -1 |
    sed -E 's/NVLAB tick=([0-9]+) pci=([0-9]+) smi=([0-9]+) mem=([0-9]+)/\1 \2 \3 \4/'
}
probe_seen() { [[ -n "$(last_probe 2>/dev/null || true)" ]]; }
probe_fresh() { local t; t="$(last_probe 2>/dev/null | cut -d' ' -f1)"; [[ -n "$t" && "$t" -lt "$1" ]]; }
mdev_json() { flux /v1/host/mdev; }
nt() { kube_curl GET "apis/kairon.zyvor.dev/v1/nodetopologies/$1" | json_eval "$2"; }
# NVIDIA whole GPUs on the node: "bdf=health allocatable=X allocated=Y" per line
nt_gpus() { nt "$NODE" "chr(10).join(f'{d[\"bdf\"]} {d.get(\"health\",\"\")} {d.get(\"allocatable\")} {d.get(\"allocated\",False)}' for d in (o.get('status') or {}).get('devices') or [] if d.get('class')=='gpu' and d.get('vendor')=='10de')"; }
gpu_allocated() { nt_gpus | awk -v b="$1" '$1==b {print $4}'; }
metric_is() { [[ "$(metric "$1")" == "$2" ]]; }
gpu_free() { [[ "$(gpu_allocated "$1")" == False ]]; }
metric() { curl -fsS "$METRICS_URL" 2>/dev/null | grep -E "^$1" | awk '{print $2}' | head -1; }
# nt_types: "id|name|available|fbMiB|migSlices|migGiB|parent" per NVIDIA-ish type
nt_types() { nt "$NODE" "chr(10).join(f'{t[\"id\"]}|{t.get(\"name\",\"\")}|{t[\"available\"]}|{t.get(\"framebufferMiB\",0)}|{t.get(\"migSlices\",0)}|{t.get(\"migMemoryGiB\",0)}|{p[\"parent\"]}' for p in (o.get('status') or {}).get('mediatedDevices') or [] if p.get('vendor')=='10de' for t in p.get('types') or [])"; }
profile_line() { # profile mig(0|1)
  nt_types | awk -F'|' -v p="$1" -v mig="$2" 'tolower($1)==tolower(p)||tolower($2)==tolower(p) {print; exit}
    p=="" && $3>0 && ((mig==1 && $5>0)||(mig==0 && $5==0)) {print; exit}'
}
dev_json() { printf '[{"name":"gpu","class":"gpu","vendor":"nvidia","profile":"%s","count":%s}]' "$1" "$2"; }

boot_and_probe() { # NAME DEVICES_JSON PIN
  create_machine "$1" "$2" "${3:-1}"
  wait_until "$TIMEOUT" "$1 Running" machine_healthy "$NAMESPACE" "$1" && wait_until "$TIMEOUT" "$1 probe" probe_seen
}

# ----------------------------------------------------------------- read-only
if want vgpu || want mig; then
  empty_mdev='{"parents":[]}'
  inv="$(mdev_json 2>/dev/null || true)"
  types="$(json_eval "','.join(f'{t[\"id\"]}={t.get(\"framebuffer_mib\")}/{t[\"available_instances\"]}' for p in o['parents'] for t in p['types'] if t['id'].startswith('nvidia'))" <<<"${inv:-$empty_mdev}" 2>/dev/null || true)"
  gpus="$(nt_gpus 2>/dev/null || true)"
  if [[ -n "$types" && -n "$(nt_types)" ]]; then
    result "vgpu inventory" pass "FluxVM /v1/host/mdev nvidia types (MiB/free) $types; NodeTopology mediatedDevices lists $(nt_types | wc -l | tr -d ' ') type(s)"
  else
    result "vgpu inventory" "not run" "no NVIDIA mdev parent on $NODE (vGPU host driver loaded? /sys/class/mdev_bus, --mdev-parents)"
  fi
  health="$(flux /v1/host/gpus/health 2>/dev/null | json_eval "' '.join(f'{i[\"bdf\"]}={i[\"status\"]}' for i in o['items'])" 2>/dev/null || true)"
  if [[ -n "$health" && -n "$gpus" ]]; then
    result "vgpu health" pass "FluxVM: $health; NodeTopology (bdf health allocatable allocated): $(echo "$gpus" | tr '\n' ';')"
  else
    result "vgpu health" fail "FluxVM: '$health'; NodeTopology NVIDIA GPUs: '$gpus'"
  fi
fi

# --------------------------------------------------------------- passthrough
case_passthrough() {
  need_destructive passthrough || return 0
  local allowed
  allowed="$(nt_gpus | awk -v b="$BDF" '$3=="True" && $4=="False" && $2!="Unhealthy" && (b==""||$1==b) {print $1; exit}')"
  [[ -n "$allowed" ]] || { result passthrough "not run" "no free allocatable Healthy NVIDIA GPU in NodeTopology $NODE (KAIRON_VFIO_ALLOWLIST, bound to vfio-pci, ${BDF:+--bdf=$BDF }not held)"; return 0; }
  local devs='[{"name":"gpu","class":"gpu","vendor":"nvidia"}]'
  if boot_and_probe "$VM" "$devs"; then
    local bdf pci smi mem
    bdf="$(alloc_field bdf)"
    read -r _ pci smi mem < <(last_probe)
    if [[ -n "$bdf" && "$pci" -ge 1 && "$smi" -ge 1 ]]; then
      delete_machine "$VM"
      if wait_until "$TIMEOUT" "$VM deleted" machine_gone "$VM" && wait_until 120 "GPU $bdf free" gpu_free "$bdf"; then
        result passthrough pass "allocation bdf $bdf; guest sees $pci NVIDIA function(s), nvidia-smi lists $smi GPU(s), ${mem} MiB; after delete NodeTopology shows $bdf not allocated, host driver now '$(basename "$(readlink -f "/sys/bus/pci/devices/$bdf/driver" 2>/dev/null)" 2>/dev/null || echo none)'"
      else
        result passthrough fail "Machine deleted='$(machine_gone "$VM" && echo yes || echo no)' but $bdf allocated='$(gpu_allocated "$bdf")'"
      fi
    else
      result passthrough fail "bdf='$bdf' guest pci=$pci smi=$smi (pci>=1 proves passthrough, smi>=1 proves the guest driver in --image)"
    fi
  else
    result passthrough fail "$(status_msg "$VM"): $(field '(o.get("status") or {}).get("message") or ""' "$VM")"
  fi
  delete_machine "$VM"; wait_until "$TIMEOUT" "$VM deleted" machine_gone "$VM" || true
}

# ---------------------------------------------------------------------- vgpu
case_vgpu() {
  need_destructive "vgpu boot" || return 0
  local line prof id avail fb parent uuid rid vfio cmdline pci smi mem tn
  line="$(profile_line "$VGPU_PROFILE" 0)"
  [[ -n "$line" ]] || { result "vgpu boot" "not run" "no non-MIG NVIDIA profile with free instances${VGPU_PROFILE:+ matching $VGPU_PROFILE}"; return 0; }
  IFS='|' read -r id prof avail fb _ _ parent <<<"$line"
  lab_log "vGPU profile $id ($prof) on $parent: $avail free, $fb MiB"
  if boot_and_probe "$VM" "$(dev_json "$id" 1)"; then
    uuid="$(alloc_field uuid)"; rid="$(runtime_id)"
    vfio="$(flux "/v1/vms/$rid" | json_eval '",".join(o["request"].get("vfio_devices") or [])')"
    cmdline="$(pgrep -af "qemu.*$rid" | grep -o "sysfsdev=[^ ]*" | head -1 || true)"
    read -r _ pci smi mem < <(last_probe)
    if [[ -n "$uuid" && "$vfio" == "$uuid" && "$cmdline" == *"$uuid"* && "$pci" -ge 1 ]]; then
      result "vgpu boot" pass "allocation $(alloc_field parent)/$uuid profile $id; FluxVM vfio_devices=$vfio; QEMU $cmdline; guest pci=$pci smi=$smi mem=${mem}MiB (smi needs the licence server reachable)"
    else
      result "vgpu boot" fail "uuid=$uuid vfio=$vfio qemu='$cmdline' guest pci=$pci smi=$smi"
    fi
  else
    result "vgpu boot" fail "$(status_msg "$VM"): $(field '(o.get("status") or {}).get("message") or ""' "$VM")"
  fi
  [[ "$(res "vgpu boot")" == pass ]] || { delete_machine "$VM"; return 0; }

  # accounting: ask for one more than is free
  local free_after want_n
  free_after="$(profile_line "$id" 0 | cut -d'|' -f3)"
  want_n=$(( ${free_after:-0} + 1 ))
  create_machine "$BIG" "$(dev_json "$id" "$want_n")"
  sched() { field '" ".join(c.get("reason","")+": "+c.get("message","") for c in (o.get("status") or {}).get("conditions") or [] if c.get("type")=="Scheduled")' "$BIG"; }
  refused() { [[ "$(sched)" == *TopologyUnsatisfiable* ]]; }
  local m_avail m_vram
  if wait_until 120 "$BIG refused" refused; then
    sleep 5
    wait_until 150 "available metric" metric_is "kairon_vgpu_available_instances\\{node=\"$NODE\",parent=\"$parent\",profile=\"$id\"\\}" "$free_after" || true
    m_avail="$(metric "kairon_vgpu_available_instances\\{node=\"$NODE\",parent=\"$parent\",profile=\"$id\"\\}")"
    m_vram="$(metric "kairon_gpu_vram_mib\\{node=\"$NODE\",state=\"allocated\"\\}")"
    tn="$(field '(o.get("spec") or {}).get("nodeName") or ""' "$BIG")"
    if [[ -z "$tn" && "$m_avail" == "$free_after" && "$m_vram" == "$fb" ]]; then
      result "vgpu accounting" pass "${want_n}x $id stays unscheduled: '$(sched)'; kairon_vgpu_available_instances=$m_avail (was $avail), kairon_gpu_vram_mib allocated=$m_vram (framebuffer $fb)"
    else
      result "vgpu accounting" fail "placed on '$tn'; available metric '$m_avail' want $free_after; vram metric '$m_vram' want $fb"
    fi
  else
    result "vgpu accounting" fail "scheduled='$(sched)'"
  fi
  delete_machine "$BIG"

  set_power Stopped
  inst_gone() { ! flux /v1/host/mdev | grep -q "$uuid"; }
  free_is() { [[ "$(profile_line "$id" 0 | cut -d'|' -f3)" == "$1" ]]; }
  if wait_until "$TIMEOUT" "$VM Stopped" phase_is Stopped && wait_until 60 "instance removed" inst_gone &&
    wait_until 150 "$id free back to $avail in NodeTopology" free_is "$avail"; then
    result "vgpu stop" pass "Stopped; instance $uuid removed, $id free back to $avail"
  else
    result "vgpu stop" fail "phase=$(status_msg "$VM") free='$(profile_line "$id" 0 | cut -d'|' -f3)'"
  fi
  if [[ "$(res "vgpu stop")" == pass ]]; then
    set_power Running
    if wait_until "$TIMEOUT" "$VM Running" machine_healthy "$NAMESPACE" "$VM" && wait_until "$TIMEOUT" "new boot probe" probe_fresh 10; then
      read -r _ pci smi mem < <(last_probe)
      if [[ "$(alloc_field uuid)" == "$uuid" && "$pci" -ge 1 ]]; then
        result "vgpu start" pass "Running again with the same UUID $uuid; guest pci=$pci smi=$smi mem=${mem}MiB"
      else
        result "vgpu start" fail "uuid $(alloc_field uuid) (was $uuid) guest pci=$pci smi=$smi"
      fi
    else
      result "vgpu start" fail "phase=$(status_msg "$VM")"
    fi
  fi
  delete_machine "$VM"
  if wait_until "$TIMEOUT" "$VM deleted" machine_gone "$VM" && wait_until 60 "instance removed" inst_gone; then
    result "vgpu delete" pass "Machine deleted; instance $uuid removed"
  else
    result "vgpu delete" fail "Machine or instance $uuid still present"
  fi
}

# ----------------------------------------------------------------------- mig
case_mig() {
  need_destructive mig || return 0
  local line id prof avail slices gib parent pci smi mem lo hi hostsmi
  line="$(profile_line "$MIG_PROFILE" 1)"
  [[ -n "$line" ]] || { result mig "not run" "no MIG-backed profile (migSlices>0) with free instances${MIG_PROFILE:+ matching $MIG_PROFILE}; MIG-capable card, MIG mode on and vGPU MIG types?"; return 0; }
  IFS='|' read -r id prof avail _ slices gib parent <<<"$line"
  hostsmi="$(nvidia-smi --query-gpu=name,memory.total,mig.mode.current --format=csv,noheader 2>&1 | tr '\n' ';' || true)"
  if boot_and_probe "$VM" "$(dev_json "$id" 1)"; then
    read -r _ pci smi mem < <(last_probe)
    lo=$(( gib * 1024 * 85 / 100 )); hi=$(( gib * 1024 * 105 / 100 ))
    if [[ "$pci" -ge 1 && "$mem" -ge "$lo" && "$mem" -le "$hi" ]]; then
      result mig pass "profile $id ($prof): migSlices=$slices migMemoryGiB=$gib on $parent; guest pci=$pci smi=$smi memory.total=${mem}MiB (expected ${lo}-${hi}); host nvidia-smi: ${hostsmi:-n/a}"
    else
      result mig fail "profile $id migSlices=$slices migMemoryGiB=$gib: guest pci=$pci smi=$smi memory.total=${mem}MiB, expected ${lo}-${hi}; host nvidia-smi: ${hostsmi:-n/a}"
    fi
  else
    result mig fail "$(status_msg "$VM"): $(field '(o.get("status") or {}).get("message") or ""' "$VM")"
  fi
  delete_machine "$VM"; wait_until "$TIMEOUT" "$VM deleted" machine_gone "$VM" || true
}

# ------------------------------------------------------------------ unhealthy
case_unhealthy() {
  need_destructive unhealthy || return 0
  local bad
  bad="$(nt_gpus | awk '$2=="Unhealthy" {print $1}' | tr '\n' ' ')"
  if [[ -z "$bad" ]]; then
    result unhealthy "not run" "no NVIDIA GPU on $NODE is Unhealthy; this script never injects faults (see the runbook for waiting for a real one)"
    return 0
  fi
  create_machine "$VM" '[{"name":"gpu","class":"gpu","vendor":"nvidia"}]'
  sleep 20
  local got
  got="$(alloc_field bdf)"
  if [[ -z "$got" || " $bad " != *" $got "* ]]; then
    result unhealthy pass "Unhealthy GPU(s) $bad not allocated; Machine bdf='${got}' phase=$(status_msg "$VM")"
  else
    result unhealthy fail "Machine was given Unhealthy GPU $got"
  fi
  delete_machine "$VM"; wait_until "$TIMEOUT" "$VM deleted" machine_gone "$VM" || true
}

# ------------------------------------------------------------------ migration
case_migration() {
  need_destructive migration || return 0
  [[ -n "$TARGET" ]] || { result migration "not run" "needs --target-node=NAME (a second node with a free allocatable NVIDIA GPU)"; return 0; }
  local mig_out phase mnode
  create_machine "$VM" '[{"name":"gpu","class":"gpu","vendor":"nvidia"}]' 0
  if ! wait_until "$TIMEOUT" "$VM Running" machine_healthy "$NAMESPACE" "$VM" "$NODE" || ! wait_until "$TIMEOUT" "probe" probe_seen; then
    result migration fail "Machine did not become Running on $NODE: $(status_msg "$VM") on '$(machine_node "$NAMESPACE" "$VM")'"
    delete_machine "$VM"; return 0
  fi
  # live: refused either when the migration is created or in its status
  mig_out="$("$KAIRONCTL" migrate "$VM" --namespace "$NAMESPACE" --name="nvlive-$STAMP" --strategy=live --target-node="$TARGET" 2>&1 || true)"
  sleep 5
  phase="$(migration_phase "$NAMESPACE" "nvlive-$STAMP")"
  mnode="$(machine_node "$NAMESPACE" "$VM")"
  if [[ "$mnode" == "$NODE" && ( "$mig_out" == *"cannot live-migrate"* || "$mig_out" == *"use strategy cold"* || "$phase" == Failed ) ]]; then
    lab_log "live migration refused: $mig_out (phase '$phase')"
  else
    result migration fail "live migration was not refused: output '$mig_out' phase '$phase' Machine on '$mnode'"
    delete_machine "$VM"; return 0
  fi
  local name
  name="$(start_migration "$NAMESPACE" "$VM" "$TARGET" cold nvcold)" || { result migration fail "cold migration could not be created"; delete_machine "$VM"; return 0; }
  mig_ok() { migration_in "$NAMESPACE" "$name" Succeeded; }
  if wait_until "$TIMEOUT" "$name Succeeded" mig_ok && wait_until "$TIMEOUT" "$VM on $TARGET" machine_healthy "$NAMESPACE" "$VM" "$TARGET" &&
    wait_until "$TIMEOUT" "probe on target" probe_fresh 10; then
    local pci smi mem
    read -r _ pci smi mem < <(last_probe)
    if [[ "$pci" -ge 1 && "$smi" -ge 1 ]]; then
      result migration pass "live refused ('${mig_out//$'\n'/ }'); cold move $NODE -> $TARGET Succeeded; guest pci=$pci smi=$smi on the target"
    else
      result migration fail "cold move done but guest pci=$pci smi=$smi"
    fi
  else
    result migration fail "cold migration $name phase '$(migration_phase "$NAMESPACE" "$name")'"
  fi
  delete_machine "$VM"; wait_until "$TIMEOUT" "$VM deleted" machine_gone "$VM" || true
}

want passthrough && case_passthrough
want vgpu && case_vgpu
want mig && case_mig
want unhealthy && case_unhealthy
want migration && case_migration

today="$(date -u +%Y-%m-%d)"
rc=0
echo
echo "# Output of lab-nvidia.sh, NOT yet reviewed. Copy a row to COMPATIBILITY.md only after a person has checked the evidence."
for c in "passthrough" "vgpu inventory" "vgpu health" "vgpu boot" "vgpu accounting" "vgpu stop" "vgpu start" "vgpu delete" "mig" "unhealthy" "migration"; do
  r="$(res "$c")"
  [[ "$r" == fail ]] && rc=1
  echo "| NVIDIA: $c | $r | $today | Node $NODE, $(note "$c") |"
done
exit "$rc"

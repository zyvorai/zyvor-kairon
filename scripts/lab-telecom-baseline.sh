#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

# Baseline and host-readiness drill for telecom qualification (phase 0 of
# docs/telecom-qualification.md). It records what the host is and checks that
# it is fit to be measured on. On --node (and --node-b when given) it checks:
#
#   host-description
#       Hardware, firmware, kernel, command line and tuning are readable from
#       the host and recorded in the row. Needs --ssh.
#   host-tuning
#       The host is tuned for pinned, device-backed guests: an active IOMMU,
#       CPU isolation (isolcpus or nohz_full), 1 GiB hugepages reserved and the
#       performance cpufreq governor. Anything missing fails the case and is
#       named. A real-time kernel and PTP devices are recorded, not required.
#       Needs --ssh.
#   two-socket
#       The host has two sockets and two or more NUMA nodes. Needs --ssh.
#   sriov-nic
#       The host has a NIC whose sysfs sriov_totalvfs is above zero. Needs --ssh.
#   second-host
#       --node-b is a Ready, Kairon-capable node and, with --ssh-b, is described
#       the same way. Needs --node-b.
#   doctor
#       `kaironctl doctor --telecom` exits 0 (warnings are recorded, not fatal).
#   selftest-full
#       `kaironctl selftest --profile full` has no failing and no skipped
#       scenario. With skips (no --image, --bridge or PVC) it is "not run" and
#       the row says how many scenarios passed.
#   throughput-zero-loss, latency
#       Bare-metal DPDK numbers against a traffic generator. Not automated: the
#       repository has no generator or DPDK application, so these are always
#       reported "not run".
#
# and prints COMPATIBILITY.md rows. Cases the host cannot run are reported
# "not run" with the reason; a case is never reported as passing from
# anything but a real measurement. The drill creates nothing itself; the
# selftest creates and removes its own Machines.
#
# --ssh=TARGET reads the host over ssh (BatchMode); --ssh=local reads the machine
# the script runs on. The host has to be the one that --node names.
#
# Usage:
#   lab-telecom-baseline.sh --node=NAME [--ssh=TARGET] [--node-b=NAME]
#       [--ssh-b=TARGET] [--image=PATH] [--bridge=NAME] [--skip-selftest]
#       [--expose-network] [--timeout=1500]
#
# --expose-network lets the self-test run its network check, which opens a node
# port on all interfaces to a test guest's SSH while it runs.
#
# Needs KAIRON_KUBE_* (lib/lab.sh) and bash 4+.
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib/lab.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lab.sh"

NODE=""; NODE_B=""; SSH_A=""; SSH_B=""; IMAGE=""; BRIDGE=""; TIMEOUT=1500; SKIP_SELFTEST=0; EXPOSE=0
for arg in "$@"; do
  case "$arg" in
    --node=*) NODE="${arg#*=}" ;;
    --node-b=*) NODE_B="${arg#*=}" ;;
    --ssh=*) SSH_A="${arg#*=}" ;;
    --ssh-b=*) SSH_B="${arg#*=}" ;;
    --image=*) IMAGE="${arg#*=}" ;;
    --bridge=*) BRIDGE="${arg#*=}" ;;
    --timeout=*) TIMEOUT="${arg#*=}" ;;
    --skip-selftest) SKIP_SELFTEST=1 ;;
    --expose-network) EXPOSE=1 ;;
    *) echo "unknown flag $arg" >&2; exit 1 ;;
  esac
done
[[ -n "$NODE" ]] || { echo "usage: $0 --node=NAME [--ssh=TARGET|local] [--node-b=NAME] [--ssh-b=TARGET]" >&2; exit 1; }

declare -A RESULT NOTE
result() { RESULT[$1]="$2"; NOTE[$1]="$3"; lab_log "$1: $2 -- $3"; }
# clean TEXT -- one line, no pipes (rows are split on them).
clean() { printf '%s' "$1" | tr '\n|' '  ' | sed 's/  */ /g; s/^ //; s/ $//'; }

# The probe runs on the host and prints key=value lines. Read-only; no sudo.
# shellcheck disable=SC2016 # expanded on the host
PROBE='
kv() { printf "%s=%s\n" "$1" "$2"; }
kv kernel "$(uname -r)"
kv rt "$(uname -v | grep -qi "PREEMPT_RT" && echo yes || echo no)"
kv os "$(. /etc/os-release 2>/dev/null && echo "${PRETTY_NAME:-unknown}")"
kv cmdline "$(cat /proc/cmdline)"
kv cpu_model "$(sed -n "s/^model name[ \t]*: //p" /proc/cpuinfo | head -1)"
kv threads "$(grep -c "^processor" /proc/cpuinfo)"
kv sockets "$(cat /sys/devices/system/cpu/cpu[0-9]*/topology/physical_package_id 2>/dev/null | sort -u | wc -l)"
kv numa_nodes "$(ls -d /sys/devices/system/node/node[0-9]* 2>/dev/null | wc -l)"
kv mem_mib "$(awk "/^MemTotal/ {print int(\$2/1024)}" /proc/meminfo)"
kv hp2m "$(cat /sys/kernel/mm/hugepages/hugepages-2048kB/nr_hugepages 2>/dev/null || echo 0)"
kv hp1g "$(cat /sys/kernel/mm/hugepages/hugepages-1048576kB/nr_hugepages 2>/dev/null || echo 0)"
kv governor "$(cat /sys/devices/system/cpu/cpu0/cpufreq/scaling_governor 2>/dev/null || echo none)"
kv thp "$(sed -n "s/.*\[\(.*\)\].*/\1/p" /sys/kernel/mm/transparent_hugepage/enabled 2>/dev/null)"
kv iommu_groups "$(ls /sys/kernel/iommu_groups 2>/dev/null | wc -l)"
kv ptp "$(ls /dev/ptp* 2>/dev/null | tr "\n" " ")"
kv isolated "$(cat /sys/devices/system/cpu/isolated 2>/dev/null)"
kv nohz_full "$(cat /sys/devices/system/cpu/nohz_full 2>/dev/null)"
kv bios "$(cat /sys/class/dmi/id/bios_vendor 2>/dev/null) $(cat /sys/class/dmi/id/bios_version 2>/dev/null) $(cat /sys/class/dmi/id/bios_date 2>/dev/null)"
kv board "$(cat /sys/class/dmi/id/sys_vendor 2>/dev/null) $(cat /sys/class/dmi/id/product_name 2>/dev/null)"
nics=""; sriov=""
for d in /sys/class/net/*/device; do
  [ -e "$d" ] || continue
  n="$(basename "$(dirname "$d")")"
  drv="$(basename "$(readlink -f "$d/driver" 2>/dev/null)" 2>/dev/null)"
  speed="$(cat "/sys/class/net/$n/speed" 2>/dev/null)"
  nics="$nics $n($drv${speed:+,${speed}M})"
  t="$(cat "$d/sriov_totalvfs" 2>/dev/null || echo 0)"
  [ "${t:-0}" -gt 0 ] && sriov="$sriov $n:${t}VFs/numa$(cat "$d/numa_node" 2>/dev/null)"
done
kv nics "$nics"
kv sriov "$sriov"
'

declare -A HOST_A HOST_B
# probe_host TARGET ARRAYNAME -- fills the named array from the host's probe;
# returns 1 when the host cannot be read.
probe_host() {
  local target="$1" out line
  local -n into="$2"
  if [[ "$target" == local ]]; then
    out="$(bash -c "$PROBE" 2>/dev/null)" || return 1
  else
    out="$(lab_ssh "$target" bash -s <<< "$PROBE" 2>/dev/null)" || return 1
  fi
  while IFS= read -r line; do
    [[ "$line" == *=* ]] && into["${line%%=*}"]="${line#*=}"
  done <<< "$out"
  [[ -n "${into[kernel]:-}" ]]
}

SSH_OK_A=0; SSH_OK_B=0
if [[ -n "$SSH_A" ]]; then
  if probe_host "$SSH_A" HOST_A; then SSH_OK_A=1; else lab_log "cannot read $NODE over ssh ($SSH_A)"; fi
fi
if [[ -n "$SSH_B" ]]; then
  if probe_host "$SSH_B" HOST_B; then SSH_OK_B=1; else lab_log "cannot read $NODE_B over ssh ($SSH_B)"; fi
fi

NO_SSH="needs --ssh=TARGET (or local) to read the host; not available for $NODE"
if (( SSH_OK_A == 0 )); then
  [[ -z "$SSH_A" ]] || NO_SSH="ssh to $SSH_A failed, so $NODE could not be read"
  for c in host-description host-tuning two-socket sriov-nic; do result "$c" "not run" "$NO_SSH"; done
else
  # host-description
  describe() { # ARRAYNAME NAME
    local -n h="$1"
    echo "${2:+$2: }${h[board]:-?}, BIOS ${h[bios]:-?}; ${h[cpu_model]:-?}, ${h[sockets]:-?} socket(s), ${h[threads]:-?} threads, ${h[numa_nodes]:-?} NUMA node(s), ${h[mem_mib]:-?}MiB; ${h[os]:-?}, kernel ${h[kernel]:-?} (RT kernel: ${h[rt]:-?}); cmdline: ${h[cmdline]:-?}; tuning: governor ${h[governor]:-?}, THP ${h[thp]:-?}, hugepages 2Mi=${h[hp2m]:-?} 1Gi=${h[hp1g]:-?}, IOMMU groups ${h[iommu_groups]:-?}, isolated '${h[isolated]:-}', nohz_full '${h[nohz_full]:-}', PTP '${h[ptp]:-none}'; NICs${h[nics]:-: none}"
  }
  desc="$(describe HOST_A "")"
  (( SSH_OK_B == 0 )) || desc="$desc; $(describe HOST_B "$NODE_B")"
  result host-description pass "$(clean "$desc")"

  # host-tuning: every host that was read must have no gap.
  tuning_gaps() { # ARRAYNAME NAME
    local -n h="$1"; local g=()
    (( ${h[iommu_groups]:-0} > 0 )) || g+=("no IOMMU groups (IOMMU off: add intel_iommu=on or amd_iommu=on)")
    [[ -n "${h[isolated]:-}" || -n "${h[nohz_full]:-}" ]] || g+=("no isolated or nohz_full CPUs")
    (( ${h[hp1g]:-0} > 0 )) || g+=("no 1Gi hugepages reserved")
    [[ "${h[governor]:-}" == performance ]] || g+=("cpufreq governor is '${h[governor]:-none}', not performance")
    (( ${#g[@]} == 0 )) || { local out; printf -v out '%s; ' "${g[@]}"; echo "${2:+$2: }${out%; }"; }
  }
  gaps="$(tuning_gaps HOST_A "")"
  if (( SSH_OK_B )); then
    gb="$(tuning_gaps HOST_B "$NODE_B")"
    [[ -z "$gb" ]] || gaps="${gaps:+$gaps. }$gb"
  fi
  if [[ -z "$gaps" ]]; then
    result host-tuning pass "IOMMU active, CPU isolation set, 1Gi hugepages reserved, governor performance; RT kernel ${HOST_A[rt]}, PTP '${HOST_A[ptp]:-none}'"
  else
    result host-tuning fail "$(clean "$gaps")"
  fi

  # two-socket
  two_socket_ok() { local -n h="$1"; (( ${h[sockets]:-0} >= 2 && ${h[numa_nodes]:-0} >= 2 )); }
  if two_socket_ok HOST_A && { (( SSH_OK_B == 0 )) || two_socket_ok HOST_B; }; then
    result two-socket pass "$NODE: ${HOST_A[sockets]} sockets, ${HOST_A[numa_nodes]} NUMA nodes${HOST_B[sockets]:+; $NODE_B: ${HOST_B[sockets]} sockets, ${HOST_B[numa_nodes]} NUMA nodes}"
  elif two_socket_ok HOST_A; then
    result two-socket fail "$NODE_B has ${HOST_B[sockets]:-?} socket(s) and ${HOST_B[numa_nodes]:-?} NUMA node(s)"
  else
    result two-socket "not run" "$NODE has ${HOST_A[sockets]:-?} socket(s) and ${HOST_A[numa_nodes]:-?} NUMA node(s); needs a two-socket host"
  fi

  # sriov-nic
  if [[ -n "${HOST_A[sriov]// /}" ]]; then
    result sriov-nic pass "$NODE:${HOST_A[sriov]}${HOST_B[sriov]:+; $NODE_B:${HOST_B[sriov]}}"
  else
    result sriov-nic "not run" "$NODE has no NIC with sriov_totalvfs above 0 (NICs:${HOST_A[nics]:- none})"
  fi
fi

# second-host
if [[ -z "$NODE_B" ]]; then
  result second-host "not run" "needs --node-b: a second node"
else
  nb="$(kube_curl GET "api/v1/nodes/$NODE_B" 2>/dev/null | json_eval '"Ready=" + next((c["status"] for c in o["status"].get("conditions", []) if c["type"] == "Ready"), "?") + " kairon-capable=" + str((o["metadata"].get("labels") or {}).get("kairon.zyvor.dev/capable", "?"))' 2>/dev/null || true)"
  nt="$(kube_curl GET "$LAB_API/nodetopologies/$NODE_B" 2>/dev/null | json_eval '"yes" if o.get("status") else ""' 2>/dev/null || true)"
  if [[ -z "$nb" ]]; then
    result second-host fail "node $NODE_B not found through the Kubernetes API"
  elif [[ "$nb" != Ready=True* ]]; then
    result second-host fail "$NODE_B is not Ready ($nb)"
  elif [[ "$nt" != yes ]]; then
    result second-host fail "$NODE_B is Ready but has no NodeTopology status, so it is not Kairon-capable"
  else
    result second-host pass "$NODE_B is Ready with a NodeTopology ($nb)$([[ $SSH_OK_B == 1 ]] && echo '; described and tuned as above' || echo '; not described: no --ssh-b')"
  fi
fi

# doctor
dlog="$(mktemp)"; trap 'rm -f "$dlog" "${slog:-}"' EXIT
rc=0
timeout 300 "$KAIRONCTL" doctor --telecom -o json > "$dlog" 2>/dev/null || rc=$?
dsum="$(python3 - "$dlog" <<'EOF' 2>/dev/null || true
import json, sys
r = json.load(open(sys.argv[1]))
line = f"{r.get('ok', 0)} ok, {r.get('warn', 0)} warn, {r.get('fail', 0)} fail, {r.get('skip', 0)} skip"
bad = [c["name"] for c in r.get("checks", []) if c.get("status") in ("fail", "warn")]
if bad:
    line += "; not ok: " + ", ".join(bad[:8])
print(line)
EOF
)"
if [[ -z "$dsum" ]]; then
  result doctor fail "kaironctl doctor --telecom exited $rc without a readable report"
elif (( rc != 0 )); then
  result doctor fail "exit $rc: $(clean "$dsum")"
else
  result doctor pass "$(clean "$dsum")"
fi

# selftest-full
if (( SKIP_SELFTEST )); then
  result selftest-full "not run" "--skip-selftest"
else
  slog="$(mktemp)"
  sargs=(selftest --profile full -o json --timeout "${TIMEOUT}s")
  [[ -z "$IMAGE" ]] || sargs+=(--image "$IMAGE")
  [[ -z "$BRIDGE" ]] || sargs+=(--bridge "$BRIDGE")
  (( ! EXPOSE )) || sargs+=(--expose-network)
  rc=0
  "$KAIRONCTL" "${sargs[@]}" > "$slog" 2>/dev/null || rc=$?
  "$KAIRONCTL" selftest --cleanup >/dev/null 2>&1 || true
  ssum="$(python3 - "$slog" <<'EOF' 2>/dev/null || true
import json, sys
raw = open(sys.argv[1]).read()
r = json.loads(raw[raw.index("{"):])
s, res = r["summary"], r["results"]
a = {k.lower(): v for k, v in s.items()}
line = f"{a.get('pass', 0)} pass, {a.get('fail', 0)} fail, {a.get('skip', 0)} skip"
bad = [f"{x['id']}: {(x.get('reason') or '')[:70]}" for x in res if x.get("status") == "fail"]
skp = [x["id"] for x in res if x.get("status") == "skip"]
if bad:
    line += "; failing: " + "; ".join(bad[:4])
if skp:
    line += "; skipped: " + ", ".join(skp[:8])
print(("FAIL " if a.get("fail", 0) else "PART " if a.get("skip", 0) else "OK ") + line)
EOF
)"
  case "$ssum" in
    "") result selftest-full fail "kaironctl selftest --profile full exited $rc without a readable report" ;;
    FAIL*) result selftest-full fail "$(clean "${ssum#FAIL }")" ;;
    PART*) result selftest-full "not run" "partly: $(clean "${ssum#PART }") (give --image, --bridge and --expose-network so every scenario can run)" ;;
    *) if (( rc != 0 )); then result selftest-full fail "exit $rc: $(clean "${ssum#OK }")"; else result selftest-full pass "$(clean "${ssum#OK }")"; fi ;;
  esac
fi

result throughput-zero-loss "not run" "needs a traffic generator host and a DPDK application on bare metal; not automated by this repository"
result latency "not run" "needs a traffic generator host and a DPDK application on bare metal; not automated by this repository"

today="$(date -u +%Y-%m-%d)"
rc=0
echo
for c in host-description host-tuning two-socket sriov-nic second-host doctor selftest-full throughput-zero-loss latency; do
  r="${RESULT[$c]:-not run}"
  [[ "$r" == fail ]] && rc=1
  echo "| Baseline: $c | $r | $today | Node $NODE, ${NOTE[$c]:-earlier step failed} |"
done
exit "$rc"

#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

# Timing and real-time assessment for telecom qualification (phase 6 of
# docs/telecom-qualification.md, the profile C gap assessment). On --node it
# checks:
#
#   cyclictest
#       cyclictest in a pinned guest, under memory load, for --duration seconds
#       (the plan asks for 3600); the maximum latency is recorded and, when
#       --node-ssh is given and the host has cyclictest, compared with the same
#       run on an isolated host CPU. A run shorter than 3600s is recorded as
#       "not run" with its number, never as a pass. --max-us makes a maximum
#       above it a fail. Needs KAIRON_UI_URL and KAIRON_UI_TOKEN (guest exec),
#       an image with qemu-guest-agent and cyclictest (rt-tests), and at least
#       2 pinnable CPUs.
#   host-isolation
#       What the host kernel command line says about the cores given to
#       guests: isolcpus, nohz_full and rcu_nocbs must each cover every CPU in
#       the kairon.zyvor.dev/pinnable-cpus label, and the IOMMU must be on. The
#       API cannot see this, so it needs --node-ssh. A gap is a fail: it is a
#       finding for the go or no-go, not a drill error.
#   ptp
#       A guest keeps within --ptp-max-offset-ns of a PTP grandmaster. Needs
#       --node-ssh to a host with a PTP hardware clock and ptp4l running, an
#       agreed --ptp-max-offset-ns, and a guest with a KVM PTP clock and
#       phc_ctl (linuxptp). The offset is the host's ptp4l master offset plus
#       the guest PHC's offset to the guest system clock, both recorded; it is
#       one sample, not a steady-state run.
#
# and prints COMPATIBILITY.md rows. Cases the hardware or inputs cannot run
# are reported "not run" with the reason; nothing is reported as a pass that
# was not measured. The Machine it creates is deleted on exit; it changes
# nothing on the host (--node-ssh commands only read, apart from the host
# cyclictest process, which ends by itself).
#
# Usage:
#   lab-telecom-realtime.sh --node=NAME --image=PATH [--node-ssh=USER@HOST]
#       [--duration=3600] [--max-us=N] [--ptp-max-offset-ns=N]
#       [--namespace=ns] [--timeout=600]
#
# Needs KAIRON_KUBE_* (lib/lab.sh).
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib/lab.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lab.sh"

NAMESPACE="${KAIRON_HW_NAMESPACE:-default}"
# These cases test latency and host settings, not guest networking, so a
# Machine counts as healthy without a guest IP.
export KAIRON_HW_REQUIRE_GUEST_IP="${KAIRON_HW_REQUIRE_GUEST_IP:-0}"
NODE=""; IMAGE=""; NODE_SSH=""; DURATION=3600; MAX_US=""; PTP_MAX_NS=""; TIMEOUT=600
for arg in "$@"; do
  case "$arg" in
    --namespace=*) NAMESPACE="${arg#*=}" ;;
    --node=*) NODE="${arg#*=}" ;;
    --image=*) IMAGE="${arg#*=}" ;;
    --node-ssh=*) NODE_SSH="${arg#*=}" ;;
    --duration=*) DURATION="${arg#*=}" ;;
    --max-us=*) MAX_US="${arg#*=}" ;;
    --ptp-max-offset-ns=*) PTP_MAX_NS="${arg#*=}" ;;
    --timeout=*) TIMEOUT="${arg#*=}" ;;
    *) echo "unknown flag $arg" >&2; exit 1 ;;
  esac
done
[[ -n "$NODE" && -n "$IMAGE" ]] || { echo "usage: $0 --node=NAME --image=PATH [--node-ssh=USER@HOST] [--duration=3600] [--max-us=N] [--ptp-max-offset-ns=N]" >&2; exit 1; }
[[ "$DURATION" =~ ^[0-9]+$ && "$DURATION" -ge 1 ]] || { echo "--duration must be a positive number of seconds" >&2; exit 1; }
[[ -z "$MAX_US" || "$MAX_US" =~ ^[0-9]+$ ]] || { echo "--max-us must be a number" >&2; exit 1; }

STAMP="$(date -u +%m%d%H%M%S)"
CREATED=()
declare -A RESULT NOTE
result() { RESULT[$1]="$2"; NOTE[$1]="$3"; lab_log "$1: $2 -- $3"; }

cleanup() {
  local m
  for m in "${CREATED[@]}"; do kube_curl DELETE "$(machine_path "$NAMESPACE" "$m")" >/dev/null 2>&1 || true; done
}
trap cleanup EXIT

machine_gone() { local rc=0; kube_exists "$(machine_path "$NAMESPACE" "$1")" || rc=$?; [[ $rc == 1 ]]; }
delete_machine() {
  kube_curl DELETE "$(machine_path "$NAMESPACE" "$1")" >/dev/null 2>&1 || true
  wait_until 300 "$1 deleted" machine_gone "$1" || true
}
status_message() { machine_field "$NAMESPACE" "$1" '(o.get("status") or {}).get("message") or ""' 2>/dev/null || true; }
host() { lab_ssh "$NODE_SSH" "$@"; }

# cpulist STRING -- the CPUs in "0-3,8" (or the label's "0-3_8"), one per line.
cpulist() {
  python3 - "$1" <<'EOF'
import sys
out = set()
for part in sys.argv[1].replace("_", ",").split(","):
    part = part.strip()
    if part:
        lo, _, hi = part.partition("-")
        out.update(range(int(lo), int(hi or lo) + 1))
print("\n".join(str(c) for c in sorted(out)))
EOF
}

PINNABLE="$(kube_curl GET "api/v1/nodes/$NODE" | json_eval '(o["metadata"].get("labels") or {}).get("kairon.zyvor.dev/pinnable-cpus") or ""')"
mapfile -t PIN_CPUS < <(cpulist "$PINNABLE")
NPIN="${#PIN_CPUS[@]}"
[[ -n "${PIN_CPUS[0]:-}" ]] || NPIN=0

# guest_json JSON FIELD -- a field of a guest_exec result.
guest_json() { python3 -c 'import json,sys; print(json.loads(sys.argv[1]).get(sys.argv[2], ""))' "$1" "$2"; }
# gexec SCRIPT [TIMEOUT] -- stdout of the guest command; non-zero when it
# failed or the exec could not be made.
gexec() {
  local out rc
  out="$(guest_exec "$NAMESPACE" "$GUEST" "$1" "${2:-30}" 2>/dev/null)" || return 125
  rc="$(guest_json "$out" exitCode)"
  guest_json "$out" stdout
  [[ "$rc" == 0 ]]
}

# --- the guest -----------------------------------------------------------------
# One pinned 2-vCPU Machine serves cyclictest and ptp. GUEST_WHY says why there
# is none; every guest case is then "not run" (or fail, for a boot failure).
GUEST=""; GUEST_WHY=""; GUEST_FAIL=0
need_guest() {
  [[ -z "$GUEST" && -z "$GUEST_WHY" ]] || return 0
  if [[ -z "${KAIRON_UI_URL:-}" || -z "${KAIRON_UI_TOKEN:-}" ]]; then
    GUEST_WHY="needs KAIRON_UI_URL and KAIRON_UI_TOKEN to run commands in the guest"; return 0
  fi
  if (( NPIN < 2 )); then
    GUEST_WHY="node $NODE has $NPIN pinnable CPUs (kairon.zyvor.dev/pinnable-cpus); the guest needs 2"; return 0
  fi
  local name="tele-rt-$STAMP" body
  body="$(python3 - "$name" "$NODE" "$IMAGE" <<'EOF'
import json, sys
name, node, image = sys.argv[1:4]
print(json.dumps({"apiVersion": "kairon.zyvor.dev/v1", "kind": "Machine",
  "metadata": {"name": name, "labels": {"kairon.zyvor.dev/lab": "telecom-realtime"}},
  "spec": {"image": {"path": image},
           "resources": {"cpu": "2", "memory": "2Gi", "cpuPinning": True},
           "runtime": {"backend": "qemu"},
           "guestAgent": {"enabled": True},
           "placement": {"nodeSelector": {"kubernetes.io/hostname": node}},
           "powerState": "Running"}}))
EOF
)"
  kube_curl POST "$LAB_API/namespaces/$NAMESPACE/machines" "$body" >/dev/null
  CREATED+=("$name"); GUEST="$name"
  if ! wait_until "$TIMEOUT" "$name Running" machine_healthy "$NAMESPACE" "$name"; then
    GUEST_WHY="$name (2 pinned vCPUs) never became healthy: $(status_message "$name")"; GUEST_FAIL=1; return 0
  fi
  local _
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    gexec 'echo up' 20 >/dev/null 2>&1 && return 0
    sleep 15
  done
  GUEST_WHY="the guest agent in $name never answered (image needs qemu-guest-agent)"
}

# guest_case CASE -- 0 when the guest is usable; otherwise records the row.
guest_case() {
  need_guest
  [[ -n "$GUEST_WHY" ]] || return 0
  if (( GUEST_FAIL )); then result "$1" fail "$GUEST_WHY"; else result "$1" "not run" "$GUEST_WHY"; fi
  return 1
}

# --- cyclictest ----------------------------------------------------------------
# max_us TEXT -- the largest "Max:" value in cyclictest -q output.
max_us() { python3 -c 'import re,sys; v=[int(x) for x in re.findall(r"Max:\s*(\d+)", sys.argv[1])]; print(max(v) if v else "")' "$1"; }
ct_done() { ! gexec 'pgrep -x cyclictest' 15 >/dev/null 2>&1; }

run_cyclictest() {
  guest_case cyclictest || return 0
  if ! gexec 'command -v cyclictest' >/dev/null 2>&1; then
    result cyclictest "not run" "the image has no cyclictest (install rt-tests)"; return 0
  fi
  start_guest_load "$NAMESPACE" "$GUEST" 256 $((DURATION + 120)) || lab_log "could not start the guest memory load"
  if ! gexec "nohup cyclictest -q -m -p 95 -a 1 -t 1 -i 1000 -D ${DURATION}s >/tmp/ct.out 2>&1 </dev/null & echo started" 30 >/dev/null 2>&1; then
    stop_guest_load "$NAMESPACE" "$GUEST"; result cyclictest fail "could not start cyclictest in the guest"; return 0
  fi
  sleep 5
  if ! wait_until $((DURATION + 300)) "guest cyclictest to finish" ct_done; then
    stop_guest_load "$NAMESPACE" "$GUEST"; result cyclictest fail "cyclictest still running ${DURATION}s + 300s after it started"; return 0
  fi
  stop_guest_load "$NAMESPACE" "$GUEST"
  local gout gmax hmax="" hnote="no host comparison (needs --node-ssh and cyclictest on the host)"
  gout="$(gexec 'cat /tmp/ct.out' 15 2>/dev/null || true)"
  gmax="$(max_us "$gout")"
  if [[ -z "$gmax" ]]; then
    result cyclictest fail "cyclictest produced no Max line: ${gout:0:120}"; return 0
  fi
  if [[ -n "$NODE_SSH" ]] && host 'command -v cyclictest' >/dev/null 2>&1; then
    local cpu="${PIN_CPUS[$((NPIN - 1))]}"
    hmax="$(max_us "$(host "sudo -n cyclictest -q -m -p 95 -a $cpu -t 1 -i 1000 -D ${DURATION}s" 2>/dev/null || true)")"
    if [[ -n "$hmax" ]]; then hnote="host CPU $cpu max $hmax us"; else hnote="host CPU $cpu: no result (cyclictest needs root, sudo -n)"; fi
  fi
  local detail="guest max ${gmax} us over ${DURATION}s on pinned vCPU 1 under memory load; ${hnote}"
  if (( DURATION < 3600 )); then
    result cyclictest "not run" "short run, the plan needs 3600s: $detail"
  elif [[ -n "$MAX_US" ]] && (( gmax > MAX_US )); then
    result cyclictest fail "$detail; above the agreed ${MAX_US} us"
  elif [[ -n "$MAX_US" ]]; then
    result cyclictest pass "$detail; within the agreed ${MAX_US} us"
  else
    result cyclictest pass "$detail; no target agreed, number recorded"
  fi
}

# --- host-isolation ------------------------------------------------------------
run_host_isolation() {
  if [[ -z "$NODE_SSH" ]]; then
    result host-isolation "not run" "the kernel command line is not visible through the API; needs --node-ssh=USER@HOST"; return 0
  fi
  local cmdline groups rt out
  cmdline="$(host 'cat /proc/cmdline' 2>/dev/null)" || { result host-isolation "not run" "cannot ssh to $NODE_SSH"; return 0; }
  groups="$(host 'ls /sys/kernel/iommu_groups 2>/dev/null | wc -l' 2>/dev/null || echo 0)"
  rt="$(host 'uname -v; cat /sys/kernel/realtime 2>/dev/null; true' 2>/dev/null | tr '\n' ' ' || true)"
  out="$(python3 - "$PINNABLE" "$cmdline" "$groups" "$rt" <<'EOF'
import re, sys
label, cmdline, groups, rt = sys.argv[1:5]
def cpus(s):
    out = set()
    for part in s.replace("_", ",").split(","):
        part = part.strip()
        if re.fullmatch(r"\d+(-\d+)?", part):
            lo, _, hi = part.partition("-")
            out.update(range(int(lo), int(hi or lo) + 1))
    return out
def value(key):
    # isolcpus takes flags before the list ("isolcpus=managed_irq,domain,2-5").
    m = re.search(r"(?:^|\s)" + key + r"=(\S+)", cmdline)
    return m.group(1) if m else ""
want = cpus(label)
gaps = []
if not want:
    gaps.append("no kairon.zyvor.dev/pinnable-cpus label on the node")
for key in ("isolcpus", "nohz_full", "rcu_nocbs"):
    raw = value(key)
    if not raw:
        gaps.append(f"{key} not set")
    elif want and not want <= cpus(re.sub(r"[A-Za-z_]+,?", "", raw)):
        gaps.append(f"{key} misses CPUs {sorted(want - cpus(re.sub(r'[A-Za-z_]+,?', '', raw)))}")
if int(groups.strip() or 0) <= 0:
    gaps.append("no IOMMU groups (intel_iommu=on or amd_iommu=on missing, or IOMMU off in firmware)")
rtk = "PREEMPT_RT" in rt or rt.split()[-1:] == ["1"]
state = (f"pinnable [{label or '-'}], isolcpus={value('isolcpus') or '-'} nohz_full={value('nohz_full') or '-'} "
         f"rcu_nocbs={value('rcu_nocbs') or '-'}, IOMMU groups {groups.strip()}, {'real-time kernel' if rtk else 'no real-time kernel'}")
print(("fail\t" if gaps else "pass\t") + state + ("; gaps: " + "; ".join(gaps) if gaps else ""))
EOF
)"
  result host-isolation "${out%%$'\t'*}" "${out#*$'\t'}"
}

# --- ptp -----------------------------------------------------------------------
run_ptp() {
  if [[ -z "$NODE_SSH" ]]; then
    result ptp "not run" "needs --node-ssh=USER@HOST to a host with a PTP hardware clock and a PTP source"; return 0
  fi
  if ! host 'ls /dev/ptp* >/dev/null 2>&1'; then
    result ptp "not run" "no PTP hardware clock (/dev/ptp*) on $NODE_SSH"; return 0
  fi
  if ! host 'pgrep -x ptp4l >/dev/null'; then
    result ptp "not run" "PTP hardware clock present but ptp4l is not running: no grandmaster or PTP sync on the host"; return 0
  fi
  if [[ ! "$PTP_MAX_NS" =~ ^[0-9]+$ ]]; then
    result ptp "not run" "no agreed offset target: pass --ptp-max-offset-ns (it must be set before the run)"; return 0
  fi
  guest_case ptp || return 0
  local hoff goff clk
  hoff="$(host "sudo -n pmc -u -b 0 'GET TIME_STATUS_NP'" 2>/dev/null | sed -n 's/.*master_offset[[:space:]]*\(-\{0,1\}[0-9]*\).*/\1/p' | head -1 || true)"
  if [[ -z "$hoff" ]]; then
    result ptp "not run" "ptp4l is running but pmc gave no master_offset (needs sudo -n pmc)"; return 0
  fi
  clk="$(gexec 'cat /sys/class/ptp/ptp*/clock_name 2>/dev/null' 2>/dev/null || true)"
  if [[ "$clk" != *KVM* ]]; then
    result ptp "not run" "the guest has no KVM PTP clock (ptp_kvm); clock_name: '${clk:-none}'"; return 0
  fi
  goff="$(gexec 'phc_ctl /dev/ptp0 cmp' 30 2>/dev/null | sed -n 's/.*offset from CLOCK_REALTIME is \(-\{0,1\}[0-9]*\)ns.*/\1/p' | head -1 || true)"
  if [[ -z "$goff" ]]; then
    result ptp "not run" "guest has a KVM PTP clock but no phc_ctl output (install linuxptp)"; return 0
  fi
  local total=$(( hoff + goff ))
  if (( ${total#-} <= PTP_MAX_NS )); then
    result ptp pass "host ptp4l master_offset ${hoff} ns + guest PHC offset ${goff} ns = ${total} ns, within ${PTP_MAX_NS} ns; one sample"
  else
    result ptp fail "host ptp4l master_offset ${hoff} ns + guest PHC offset ${goff} ns = ${total} ns, above ${PTP_MAX_NS} ns"
  fi
}

run_host_isolation
run_cyclictest
run_ptp
[[ -z "$GUEST" ]] || delete_machine "$GUEST"

today="$(date -u +%Y-%m-%d)"
rc=0
echo
for c in cyclictest host-isolation ptp; do
  r="${RESULT[$c]:-not run}"
  [[ "$r" == fail ]] && rc=1
  case "$c" in cyclictest|host-isolation) label="Realtime: $c" ;; *) label="Timing: $c" ;; esac
  echo "| $label | $r | $today | Node $NODE, ${NOTE[$c]:-earlier step failed} |"
done
exit "$rc"

#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
#
# Runs the per-feature lab drills (scripts/lab-*.sh) on the lab and records
# each drill's rows in docs/COMPATIBILITY.md, so the stability check
# (scripts/stability-check.py) has dated evidence. The nightly job
# (.github/workflows/lab-features.yml) calls it; it also works by hand.
#
# Usage: lab-run.sh [--write-compat] [--list] [FEATURE...]
#   no FEATURE runs every feature whose inputs are set.
#
# Inputs (env, all from the lab runner's vars/secrets):
#   KAIRON_KUBE_URL / KAIRON_KUBE_TOKEN / KAIRON_KUBE_CA   (lib/lab.sh)
#   KAIRON_LAB_NODE       node the single-node drills run on
#   KAIRON_LAB_IMAGE      boot image path on that node
#   KAIRON_LAB_NODE_B     second node (two-node rows), optional
#   KAIRON_LAB_BRIDGE     a host bridge on KAIRON_LAB_NODE (NIC hotplug; required by telecom-network)
#   KAIRON_LAB_BRIDGE_B   a second host bridge (telecom-network multi-nic), optional
#   KAIRON_LAB_GUEST_SSH_USER / KAIRON_LAB_GUEST_SSH_KEY   ssh into guests (telecom-network), optional
#   KAIRON_LAB_PRESSURE_CMD / KAIRON_LAB_RELIEF_CMD   elastic memory
#   KAIRON_UI_URL / KAIRON_UI_TOKEN   kairon-ui (required by incident-bundle);
#                         KAIRON_UI_CA or KAIRON_UI_INSECURE=true if self-signed
#   KAIRON_UI_ADMIN_PASSWORD, KAIRON_UI_VIEWER_USERNAME / KAIRON_UI_VIEWER_PASSWORD,
#   KAIRON_LAB_EBPF=1     incident-bundle's session, non-admin and packet capture
#                         cases, "not run" without them
#   KAIRON_LAB_CBT_MACHINE, KAIRON_LAB_MINIO_SSH       incremental backups
#   KAIRON_LAB_DPDK_IMAGE / KAIRON_LAB_TRAFFIC_CMD / KAIRON_LAB_NOISE_CMD / KAIRON_LAB_NODE_SSH
#                         DPDK guest image, traffic generator wrapper, neighbour stress and
#                         node ssh target (telecom-dataplane), optional
#   KAIRON_LAB_NODE_SSH   ssh target (or "local") for KAIRON_LAB_NODE, host readiness (telecom-baseline)
#   KAIRON_LAB_NODE_B_SSH ssh target for KAIRON_LAB_NODE_B, optional
#   KAIRON_LAB_UPGRADE_TO_VERSION   chart version for the opt-in telecom-upgrade drill
# A drill missing an input is reported "skipped", never "pass".
# --write-compat keeps an earlier "pass" row when a case is "not run"
# (scripts/lib/write_compat.py).
#
#   KAIRON_LAB_NODE_SSH   USER@HOST of KAIRON_LAB_NODE (telecom-realtime: kernel command line, PTP), optional
#   KAIRON_LAB_RT_DURATION / KAIRON_LAB_RT_MAX_US / KAIRON_LAB_PTP_MAX_NS   telecom-realtime run length and agreed targets
# telecom-realtime is opt-in too (a 1 hour cyclictest run); it needs KAIRON_UI_URL and
# KAIRON_UI_TOKEN for its guest cases, which are otherwise reported "not run".
# telecom-upgrade is opt-in and is NOT in the default ORDER, so the nightly job
# never upgrades a cluster. It runs only when named (lab-run.sh telecom-upgrade),
# needs KAIRON_LAB_UPGRADE_TO_VERSION and KAIRON_LAB_UPGRADE_CONFIRM=yes, and
# upgrades then rolls back the Kairon Helm release (see lab-telecom-upgrade.sh).
#
# Exit: 1 if any row is `fail` or a drill exits non-zero; 0 otherwise.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/lab.sh
source "$ROOT/scripts/lib/lab.sh"

WRITE=0; LIST=0; WANT=()
for a in "$@"; do
  case "$a" in
    --write-compat) WRITE=1 ;;
    --list) LIST=1 ;;
    -*) echo "unknown flag $a" >&2; exit 2 ;;
    *) WANT+=("$a") ;;
  esac
done

NODE="${KAIRON_LAB_NODE:-}"; IMAGE="${KAIRON_LAB_IMAGE:-}"

# feature -> "script|required env vars|extra args"
declare -A SPEC=(
  [maintenance]="lab-maintenance.sh|NODE IMAGE|"
  [drs-pressure]="lab-drs-pressure.sh|NODE IMAGE|"
  [hibernate]="lab-hibernate.sh|NODE IMAGE|"
  [incident-bundle]="lab-incident-bundle.sh|NODE IMAGE KAIRON_UI_URL KAIRON_UI_TOKEN|"
  [nvmeof]="lab-nvmeof.sh|NODE IMAGE|"
  [topology]="lab-topology.sh|NODE IMAGE|"
  [telecom-baseline]="lab-telecom-baseline.sh|NODE KAIRON_LAB_NODE_SSH|"
  [telecom-devices]="lab-telecom-devices.sh|NODE IMAGE|"
  [telecom-nic]="lab-telecom-nic.sh|NODE IMAGE|"
  [telecom-dataplane]="lab-telecom-dataplane.sh|NODE IMAGE|"
  [telecom-upgrade]="lab-telecom-upgrade.sh|NODE IMAGE KAIRON_LAB_UPGRADE_TO_VERSION KAIRON_LAB_UPGRADE_CONFIRM|"
  [telecom-realtime]="lab-telecom-realtime.sh|NODE IMAGE|"
  [telecom-network]="lab-telecom-network.sh|NODE IMAGE KAIRON_LAB_BRIDGE|"
  [accel]="lab-accel.sh|NODE IMAGE|"
  [vgpu]="lab-vgpu.sh|NODE IMAGE|"
  [virtual-network]="lab-virtual-network.sh|NODE IMAGE|"
  [elastic-memory]="lab-elastic-memory.sh|NODE IMAGE KAIRON_LAB_PRESSURE_CMD KAIRON_LAB_RELIEF_CMD|"
  [cbt-backup]="lab-cbt-backup.sh|KAIRON_LAB_CBT_MACHINE KAIRON_LAB_MINIO_SSH|"
  [dr]="lab-dr.sh|IMAGE|"
  [mac-fabric]="lab-mac-fabric.sh|NODE|"
)
ORDER=(maintenance drs-pressure hibernate incident-bundle nvmeof topology telecom-baseline telecom-devices telecom-dataplane telecom-network telecom-nic accel vgpu virtual-network elastic-memory cbt-backup dr mac-fabric)

# Opt-in features: runnable by name, never part of the default run.
if (( LIST )); then printf '%s\n' "${ORDER[@]}"; exit 0; fi
((${#WANT[@]})) || WANT=("${ORDER[@]}")

missing() { # names of unset inputs for a spec
  local v out=()
  for v in $1; do
    case "$v" in
      NODE) [[ -n "$NODE" ]] || out+=(KAIRON_LAB_NODE) ;;
      IMAGE) [[ -n "$IMAGE" ]] || out+=(KAIRON_LAB_IMAGE) ;;
      *) [[ -n "${!v:-}" ]] || out+=("$v") ;;
    esac
  done
  echo "${out[*]:-}"
}

# trim S -- S without leading and trailing blanks. Notes are free text, so no
# tool that reads quotes (xargs does) can be used for this.
trim() {
  local s="$1"
  s="${s#"${s%%[![:space:]]*}"}"
  printf '%s' "${s%"${s##*[![:space:]]}"}"
}

LOGDIR="${LAB_LOG_DIR:-$ROOT/lab-logs}"; mkdir -p "$LOGDIR"
ROWS="$LOGDIR/rows.tsv"; : > "$ROWS"
SUMMARY="$LOGDIR/summary.md"; printf '| Drill | Outcome | Rows |\n|---|---|---|\n' > "$SUMMARY"
FAILED=0

for f in "${WANT[@]}"; do
  spec="${SPEC[$f]:-}"
  [[ -n "$spec" ]] || { echo "unknown feature $f" >&2; exit 2; }
  IFS='|' read -r script need _ <<< "$spec"
  miss="$(missing "$need")"
  if [[ -n "$miss" ]]; then
    lab_log "$f: skipped (unset: $miss)"
    echo "| $f | skipped | needs $miss |" >> "$SUMMARY"
    [[ -z "${GITHUB_ACTIONS:-}" ]] || echo "::warning title=Lab drill skipped::$f did not run, unset: $miss (see docs/runbook-lab-setup.md)"
    continue
  fi
  case "$f" in
    cbt-backup) args=(--machine="$KAIRON_LAB_CBT_MACHINE" --disposable --minio-ssh="$KAIRON_LAB_MINIO_SSH") ;;
    elastic-memory) args=(--node="$NODE" --image="$IMAGE" --pressure-cmd="$KAIRON_LAB_PRESSURE_CMD" --relief-cmd="$KAIRON_LAB_RELIEF_CMD") ;;
    dr) args=(--image="$IMAGE" --node="$NODE") ;;
    mac-fabric) args=(--node="$NODE") ;;
    telecom-baseline)
      args=(--node="$NODE" --ssh="$KAIRON_LAB_NODE_SSH")
      [[ -z "$IMAGE" ]] || args+=(--image="$IMAGE")
      [[ -z "${KAIRON_LAB_NODE_B:-}" ]] || args+=(--node-b="$KAIRON_LAB_NODE_B")
      [[ -z "${KAIRON_LAB_NODE_B_SSH:-}" ]] || args+=(--ssh-b="$KAIRON_LAB_NODE_B_SSH")
      [[ -z "${KAIRON_LAB_BRIDGE:-}" ]] || args+=(--bridge="$KAIRON_LAB_BRIDGE")
      ;;
    telecom-devices)
      args=(--node="$NODE" --image="$IMAGE")
      [[ -z "${KAIRON_LAB_NODE_B:-}" ]] || args+=(--node-b="$KAIRON_LAB_NODE_B")
      [[ -z "${KAIRON_LAB_BRIDGE:-}" ]] || args+=(--bridge="$KAIRON_LAB_BRIDGE")
      ;;
    telecom-dataplane)
      args=(--node="$NODE" --image="$IMAGE")
      [[ -z "${KAIRON_LAB_DPDK_IMAGE:-}" ]] || args+=(--dpdk-image="$KAIRON_LAB_DPDK_IMAGE")
      [[ -z "${KAIRON_LAB_TRAFFIC_CMD:-}" ]] || args+=(--traffic-cmd="$KAIRON_LAB_TRAFFIC_CMD")
      [[ -z "${KAIRON_LAB_NOISE_CMD:-}" ]] || args+=(--noise-cmd="$KAIRON_LAB_NOISE_CMD")
      [[ -z "${KAIRON_LAB_NODE_SSH:-}" ]] || args+=(--node-ssh="$KAIRON_LAB_NODE_SSH")
      ;;
    telecom-upgrade)
      args=(--node="$NODE" --image="$IMAGE" --to-version="$KAIRON_LAB_UPGRADE_TO_VERSION")
      [[ "$KAIRON_LAB_UPGRADE_CONFIRM" != yes ]] || args+=(--i-understand-this-upgrades-the-cluster)
      ;;
    telecom-realtime)
      args=(--node="$NODE" --image="$IMAGE")
      [[ -z "${KAIRON_LAB_NODE_SSH:-}" ]] || args+=(--node-ssh="$KAIRON_LAB_NODE_SSH")
      [[ -z "${KAIRON_LAB_RT_DURATION:-}" ]] || args+=(--duration="$KAIRON_LAB_RT_DURATION")
      [[ -z "${KAIRON_LAB_RT_MAX_US:-}" ]] || args+=(--max-us="$KAIRON_LAB_RT_MAX_US")
      [[ -z "${KAIRON_LAB_PTP_MAX_NS:-}" ]] || args+=(--ptp-max-offset-ns="$KAIRON_LAB_PTP_MAX_NS")
      ;;
    telecom-network)
      args=(--node="$NODE" --image="$IMAGE" --bridge="$KAIRON_LAB_BRIDGE")
      [[ -z "${KAIRON_LAB_BRIDGE_B:-}" ]] || args+=(--bridge-b="$KAIRON_LAB_BRIDGE_B")
      [[ -z "${KAIRON_LAB_GUEST_SSH_USER:-}" ]] || args+=(--guest-ssh-user="$KAIRON_LAB_GUEST_SSH_USER")
      [[ -z "${KAIRON_LAB_GUEST_SSH_KEY:-}" ]] || args+=(--guest-ssh-key="$KAIRON_LAB_GUEST_SSH_KEY")
      ;;
    *) args=(--node="$NODE" --image="$IMAGE") ;;
  esac
  lab_log "$f: running $script"
  logf="$LOGDIR/$f.log"
  rc=0
  bash "$ROOT/scripts/$script" "${args[@]}" > "$logf" 2> "$LOGDIR/$f.err" || rc=$?
  # Rows look like: | Case | result | date | notes |
  n=0; fails=0
  while IFS= read -r line; do
    [[ "$line" == "|"* ]] || continue
    IFS='|' read -r _ c r _d notes _ <<< "$line"
    c="$(trim "$c")"; r="$(trim "$r")"; notes="$(trim "$notes")"
    [[ -n "$c" && "$c" != "Case" && "$c" != --* ]] || continue
    printf '%s\t%s\t%s\n' "$c" "$r" "$notes" >> "$ROWS"
    n=$((n + 1)); [[ "$r" == fail* ]] && fails=$((fails + 1))
  done < "$logf"
  if (( rc != 0 || fails > 0 )); then
    FAILED=1; outcome="FAILED (exit $rc, $fails failing rows)"
  elif (( n == 0 )); then
    FAILED=1; outcome="FAILED (no rows printed)"
  else
    outcome="ok"
  fi
  echo "| $f | $outcome | $n |" >> "$SUMMARY"
done

cat "$SUMMARY"
[[ -n "${GITHUB_STEP_SUMMARY:-}" ]] && cat "$SUMMARY" >> "$GITHUB_STEP_SUMMARY"
if (( WRITE )) && [[ -s "$ROWS" ]]; then
  python3 "$ROOT/scripts/lib/write_compat.py" "$ROOT/docs/COMPATIBILITY.md" "$(date -u +%F)" < "$ROWS" || FAILED=1
fi
exit "$FAILED"

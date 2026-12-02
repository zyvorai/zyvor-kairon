#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

# Upgrade and rollback drill for telecom qualification (phase 5 of
# docs/telecom-qualification.md). THIS UPGRADES THE CLUSTER'S KAIRON RELEASE
# and then rolls it back. On --node it runs:
#
#   rolling
#       --machines Machines (default 2) run on --node. `kaironctl upgrade` moves
#       the release to --to-version (chart --chart, values kept). Then it checks
#       the controller, node and UI rollouts are complete, the release is on the
#       target chart, and every Machine is the same runtime (status.runtimeID,
#       or uid and node when the status does not expose one), never left
#       Running, and (when the guest agent is reachable) has not rebooted.
#       Recorded as numbers, with no verdict on them: the time from the first
#       failed to the first successful kairon-ui /readyz probe (needs
#       KAIRON_UI_URL), guest ping loss (only when a guest IP answers a ping
#       from this host; otherwise only Machine state is recorded), and the
#       number of Machine API reads that failed.
#   rollback
#       `kaironctl rollback` to the revision that was deployed before the
#       upgrade, with the same checks. Runs only when the upgrade created a new
#       revision.
#
# and prints COMPATIBILITY.md rows. Refuses to do anything unless
# --i-understand-this-upgrades-the-cluster and --to-version are both given, and
# unless the Helm release has a previous revision to roll back to; otherwise
# both cases are reported "not run" with the reason. The Machines it creates
# are deleted on exit. It never runs from the nightly job.
#
# Usage:
#   lab-telecom-upgrade.sh --node=NAME --image=PATH --to-version=X.Y.Z
#       --i-understand-this-upgrades-the-cluster [--machines=2]
#       [--chart=oci://ghcr.io/zyvorai/charts/kairon] [--system-namespace=kairon-system]
#       [--namespace=ns] [--timeout=600]
#
# Needs KAIRON_KUBE_* (lib/lab.sh). Optional: KAIRON_UI_URL (+ KAIRON_UI_CA or
# KAIRON_UI_INSECURE=true) for the control-plane probe; KAIRON_UI_TOKEN as well
# for guest uptime through the guest agent.
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib/lab.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lab.sh"
HELPER="$(dirname "${BASH_SOURCE[0]}")/lib/telecom_upgrade.py"
helper() { python3 -I "$HELPER" "$@"; }

NAMESPACE="${KAIRON_HW_NAMESPACE:-default}"
# The cases test the upgrade, not guest networking, so a Machine counts as
# healthy without a guest IP. Set KAIRON_HW_REQUIRE_GUEST_IP=1 to require one.
export KAIRON_HW_REQUIRE_GUEST_IP="${KAIRON_HW_REQUIRE_GUEST_IP:-0}"
NODE=""; IMAGE=""; TO_VERSION=""; CONSENT=0; COUNT=2; TIMEOUT=600
CHART="${KAIRON_LAB_CHART:-oci://ghcr.io/zyvorai/charts/kairon}"
SYS_NS="kairon-system"
for arg in "$@"; do
  case "$arg" in
    --namespace=*) NAMESPACE="${arg#*=}" ;;
    --system-namespace=*) SYS_NS="${arg#*=}" ;;
    --node=*) NODE="${arg#*=}" ;;
    --image=*) IMAGE="${arg#*=}" ;;
    --to-version=*) TO_VERSION="${arg#*=}" ;;
    --chart=*) CHART="${arg#*=}" ;;
    --machines=*) COUNT="${arg#*=}" ;;
    --timeout=*) TIMEOUT="${arg#*=}" ;;
    --i-understand-this-upgrades-the-cluster) CONSENT=1 ;;
    *) echo "unknown flag $arg" >&2; exit 1 ;;
  esac
done
[[ -n "$NODE" && -n "$IMAGE" ]] || { echo "usage: $0 --node=NAME --image=PATH --to-version=X.Y.Z --i-understand-this-upgrades-the-cluster [--machines=2]" >&2; exit 1; }
[[ "$COUNT" =~ ^[1-9][0-9]*$ ]] || { echo "--machines must be a positive integer" >&2; exit 1; }

declare -A RESULT NOTE
result() { RESULT[$1]="$2"; NOTE[$1]="$3"; lab_log "$1: $2 -- $3"; }
CASES=(rolling rollback)

emit_rows() {
  local today rc=0 c r
  today="$(date -u +%Y-%m-%d)"
  echo
  for c in "${CASES[@]}"; do
    r="${RESULT[$c]:-not run}"
    [[ "$r" == fail ]] && rc=1
    echo "| Upgrade: $c | $r | $today | Node $NODE, ${NOTE[$c]:-earlier step failed} |"
  done
  return "$rc"
}

cat >&2 <<PLAN
This drill UPGRADES the Kairon release in namespace $SYS_NS, then rolls it back:
  1. create $COUNT Machine(s) on node $NODE (image $IMAGE) in namespace $NAMESPACE
  2. kaironctl upgrade --chart $CHART --version ${TO_VERSION:-<--to-version>} --wait   (values kept)
  3. check controller, node and UI rollouts, Machine identity and phase; record control-plane downtime
  4. kaironctl rollback <the revision deployed before step 2> --wait, and the same checks
The controller, node agent and UI restart during it. The Machines are deleted at the end.
PLAN

if [[ -z "$TO_VERSION" ]]; then
  for c in "${CASES[@]}"; do result "$c" "not run" "needs --to-version: the chart version to upgrade to"; done
  emit_rows; exit $?
fi
if (( ! CONSENT )); then
  for c in "${CASES[@]}"; do result "$c" "not run" "disruptive: needs --i-understand-this-upgrades-the-cluster"; done
  emit_rows; exit $?
fi

WORK="$(mktemp -d)"
CREATED=(); MON_PIDS=()
stop_monitors() {
  local p
  for p in "${MON_PIDS[@]}"; do kill "$p" 2>/dev/null || true; done
  for p in "${MON_PIDS[@]}"; do wait "$p" 2>/dev/null || true; done
  MON_PIDS=()
}
cleanup() {
  local m
  stop_monitors
  for m in "${CREATED[@]}"; do kube_curl DELETE "$(machine_path "$NAMESPACE" "$m")" >/dev/null 2>&1 || true; done
  rm -rf "$WORK"
}
trap cleanup EXIT

now_ms() { local t="${EPOCHREALTIME:-}"; if [[ -n "$t" ]]; then t="${t/./}"; echo "${t:0:${#t}-3}"; else echo "$(date +%s)000"; fi; }

# --- release revisions --------------------------------------------------------
history_json() { "$KAIRONCTL" history --namespace "$SYS_NS" -o json 2>/dev/null; }
read -r CUR_REV CUR_CHART PREV_REV PREV_CHART < <(history_json | helper history 2>/dev/null || echo "- - - -")
if [[ "$CUR_REV" == - ]]; then
  for c in "${CASES[@]}"; do result "$c" "not run" "no Kairon Helm release found in $SYS_NS"; done
  emit_rows; exit $?
fi
if [[ "$PREV_REV" == - ]]; then
  for c in "${CASES[@]}"; do result "$c" "not run" "release is at revision $CUR_REV with no previous revision to roll back to"; done
  emit_rows; exit $?
fi
lab_log "release: revision $CUR_REV ($CUR_CHART), previous revision $PREV_REV ($PREV_CHART)"
ORIG_REV="$CUR_REV"; ORIG_CHART="$CUR_CHART"

# --- Machines -----------------------------------------------------------------
STAMP="$(date -u +%m%d%H%M%S)"
MACHINES=()
create_machine() {
  local body
  body="$(python3 - "$1" "$NODE" "$IMAGE" "${KAIRON_UI_TOKEN:+1}" <<'PYEOF'
import json, sys
name, node, image, agent = sys.argv[1:5]
spec = {
    "image": {"path": image},
    "resources": {"cpu": "1", "memory": "256Mi"},
    "runtime": {"backend": "qemu"},
    "placement": {"nodeSelector": {"kubernetes.io/hostname": node}},
    "powerState": "Running",
}
if agent:
    spec["guestAgent"] = {"enabled": True}
print(json.dumps({"apiVersion": "kairon.zyvor.dev/v1", "kind": "Machine",
                  "metadata": {"name": name, "labels": {"kairon.zyvor.dev/lab": "telecom-upgrade"}}, "spec": spec}))
PYEOF
)"
  kube_curl POST "$LAB_API/namespaces/$NAMESPACE/machines" "$body" >/dev/null
  CREATED+=("$1")
}
status_message() { machine_field "$NAMESPACE" "$1" '(o.get("status") or {}).get("message") or ""' 2>/dev/null || true; }
# identity NAME -- "uid|runtimeID|node|guestIP".
identity() {
  machine_field "$NAMESPACE" "$1" '"|".join([(o["metadata"].get("uid") or ""), (o.get("status") or {}).get("runtimeID") or "", (o.get("status") or {}).get("nodeName") or "", (o.get("status") or {}).get("guestIP") or ""])' 2>/dev/null || true
}
# guest_uptime NAME -- seconds, or "" when the guest agent is not reachable.
guest_uptime() {
  [[ -n "${KAIRON_UI_URL:-}" && -n "${KAIRON_UI_TOKEN:-}" ]] || return 0
  local out
  out="$(guest_exec "$NAMESPACE" "$1" 'cut -d" " -f1 /proc/uptime' 10 2>/dev/null)" || return 0
  python3 -c 'import json,sys; r=json.loads(sys.argv[1]); print(r.get("stdout","").strip() if r.get("exitCode")==0 else "")' "$out" 2>/dev/null || true
}

for ((i = 1; i <= COUNT; i++)); do
  m="tele-up-$i-$STAMP"
  create_machine "$m"
  MACHINES+=("$m")
done
for m in "${MACHINES[@]}"; do
  if ! wait_until "$TIMEOUT" "$m Running" machine_healthy "$NAMESPACE" "$m" "$NODE"; then
    why="$m never became healthy on $NODE before the upgrade: $(status_message "$m")"
    for c in "${CASES[@]}"; do result "$c" fail "$why"; done
    emit_rows; exit $?
  fi
done

# --- monitors -----------------------------------------------------------------
ui_probe_loop() {
  local tls=() code
  if [[ "${KAIRON_UI_INSECURE:-}" == "true" ]]; then tls=(-k); elif [[ -n "${KAIRON_UI_CA:-}" ]]; then tls=(--cacert "$KAIRON_UI_CA"); fi
  while :; do
    code="$(curl -sS -m 2 -o /dev/null -w '%{http_code}' ${tls[@]+"${tls[@]}"} "${KAIRON_UI_URL%/}/readyz" 2>/dev/null || true)"
    echo "$(now_ms) ${code:-000}" >> "$1"
    sleep 1
  done
}
phase_loop() {
  local m ph
  while :; do
    for m in "${MACHINES[@]}"; do
      ph="$(machine_phase "$NAMESPACE" "$m" 2>/dev/null || true)"
      echo "$(now_ms) $m ${ph:-ERR}" >> "$1"
    done
    sleep 2
  done
}
ping_loop() { # LOG NAME IP
  local ok
  while :; do
    if ping -c1 -W1 "$3" >/dev/null 2>&1; then ok=1; else ok=0; fi
    echo "$(now_ms) $2 $ok" >> "$1"
    sleep 1
  done
}

# run_case CASE COMMAND... -- runs COMMAND (a kaironctl call) while sampling,
# then verifies. expect_chart is the chart version the release must be on.
run_case() {
  local case="$1"; shift
  local ui_log="$WORK/$case.ui" ph_log="$WORK/$case.phase" ping_log="$WORK/$case.ping"
  : > "$ui_log"; : > "$ph_log"; : > "$ping_log"
  local before=() up_before=() m i ip probed=() probe_note="" ui_note=""
  for m in "${MACHINES[@]}"; do
    before+=("$(identity "$m")"); up_before+=("$(guest_uptime "$m")")
  done
  # Guest reachability only where a guest IP answers a ping from here.
  for i in "${!MACHINES[@]}"; do
    ip="$(cut -d'|' -f4 <<<"${before[$i]}")"
    if [[ -n "$ip" ]] && ping -c1 -W2 "$ip" >/dev/null 2>&1; then
      probed+=("${MACHINES[$i]}"); ping_loop "$ping_log" "${MACHINES[$i]}" "$ip" & MON_PIDS+=("$!")
    fi
  done
  (( ${#probed[@]} )) || probe_note="guest reachability not probed (no guest IP answered a ping from this host); Machine state only"
  if [[ -n "${KAIRON_UI_URL:-}" ]]; then
    ui_probe_loop "$ui_log" & MON_PIDS+=("$!")
  else
    ui_note="control-plane downtime not measured (KAIRON_UI_URL unset)"
  fi
  phase_loop "$ph_log" & MON_PIDS+=("$!")

  local t0 t1 acmd_out acmd_rc=0 acmd_tail
  t0="$(date +%s)"
  lab_log "$case: running: $*"
  acmd_out="$("$@" 2>&1)" || acmd_rc=$?
  t1="$(date +%s)"
  acmd_tail="$(tail -n 3 <<<"$acmd_out" | tr '\n' ' ' | cut -c1-200)"

  # Wait for the rollouts, then keep sampling a little after they settle.
  local rollouts_ok=1 rollout_notes=() spec kind name
  rollout_check() { kube_curl GET "apis/apps/v1/namespaces/$SYS_NS/$1/$2" | helper rollout; }
  for spec in "deployments kairon-controller" "daemonsets kairon-node" "deployments kairon-ui"; do
    read -r kind name <<<"$spec"
    if wait_until 300 "$name rollout complete" rollout_check "$kind" "$name" >/dev/null 2>&1; then
      rollout_notes+=("$name $(rollout_check "$kind" "$name")")
    elif kube_exists "apis/apps/v1/namespaces/$SYS_NS/$kind/$name"; then
      rollouts_ok=0; rollout_notes+=("$name NOT complete: $(rollout_check "$kind" "$name" 2>&1 | tail -n 1)")
    elif [[ "$name" == kairon-ui ]]; then
      rollout_notes+=("$name not deployed")
    else
      rollouts_ok=0; rollout_notes+=("$name missing")
    fi
  done
  sleep 20
  stop_monitors
  local took=$(( t1 - t0 ))

  # Verify.
  local problems=() cur_chart cur_rev ident_note="" up_note="" b a ub ua
  (( acmd_rc == 0 )) || problems+=("command exited $acmd_rc: $acmd_tail")
  read -r cur_rev cur_chart _ _ < <(history_json | helper history 2>/dev/null || echo "- - - -")
  printf '%s' "$cur_chart" | helper chart-is "$expect_chart" || problems+=("release is on $cur_chart (revision $cur_rev), expected chart version $expect_chart")
  (( rollouts_ok )) || problems+=("a rollout did not complete")
  for i in "${!MACHINES[@]}"; do
    m="${MACHINES[$i]}"; b="${before[$i]}"; a="$(identity "$m")"
    if [[ "$(cut -d'|' -f1-3 <<<"$b")" != "$(cut -d'|' -f1-3 <<<"$a")" ]]; then
      problems+=("$m identity changed: '${b%|*}' -> '${a%|*}'")
    fi
    [[ -n "$(cut -d'|' -f2 <<<"$b")" ]] || ident_note="status.runtimeID not exposed, compared uid and node"
    machine_healthy "$NAMESPACE" "$m" "$NODE" || problems+=("$m is not healthy on $NODE afterwards (phase $(machine_phase "$NAMESPACE" "$m" 2>/dev/null))")
    ub="${up_before[$i]}"; ua="$(guest_uptime "$m")"
    if [[ -n "$ub" && -n "$ua" ]]; then
      python3 -c 'import sys; sys.exit(0 if float(sys.argv[2]) >= float(sys.argv[1]) else 1)' "$ub" "$ua" || problems+=("$m guest uptime went from ${ub}s to ${ua}s (rebooted)")
      up_note="guest uptime ${ub}s -> ${ua}s"
    fi
  done
  local nsamples nbad nerr
  read -r nsamples nbad nerr <<<"$(helper phases "$ph_log")"
  (( nbad == 0 )) || problems+=("$nbad phase sample(s) were not Running")

  local numbers="command ${took}s; rollouts: ${rollout_notes[*]}; Machine phase samples $nsamples, not Running $nbad, API read errors $nerr"
  [[ -z "$ident_note" ]] || numbers+="; $ident_note"
  [[ -z "$up_note" ]] || numbers+="; $up_note"
  if [[ -n "$ui_note" ]]; then numbers+="; $ui_note"; else numbers+="; kairon-ui /readyz: $(helper outage "$ui_log")"; fi
  if [[ -n "$probe_note" ]]; then
    numbers+="; $probe_note"
  else
    numbers+="; guest ping (name sent lost longest-run): $(helper loss "$ping_log" | tr '\n' ',' | sed 's/,$//')"
  fi
  if (( ${#problems[@]} )); then
    result "$case" fail "${problems[*]}; $numbers"
  else
    result "$case" pass "revision $cur_rev ($cur_chart); $COUNT Machine(s) kept their runtime and stayed Running; $numbers"
  fi
}

# --- rolling ------------------------------------------------------------------
expect_chart="$TO_VERSION"
run_case rolling "$KAIRONCTL" upgrade --namespace "$SYS_NS" --chart "$CHART" --version "$TO_VERSION" --wait --timeout 10m

# --- rollback -----------------------------------------------------------------
read -r NEW_REV _ _ _ < <(history_json | helper history 2>/dev/null || echo "- - - -")
if [[ "$NEW_REV" == - || "$NEW_REV" == "$ORIG_REV" ]]; then
  result rollback "not run" "the upgrade created no new revision (still revision $ORIG_REV), so there is nothing to roll back"
else
  expect_chart="${ORIG_CHART#*-}"
  run_case rollback "$KAIRONCTL" rollback "$ORIG_REV" --namespace "$SYS_NS" --wait --timeout 10m
fi

emit_rows

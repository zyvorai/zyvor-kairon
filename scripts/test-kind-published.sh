#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
#
# Test the PUBLISHED release $TO on a throwaway kind cluster: a fresh install,
# or an upgrade from the published release $FROM. Nothing is built from this
# tree. No VM is started (kind has no FluxVM); where a check needs a Machine
# that once ran, its status is written by hand ("emulated" below).
#
#   test-kind-published.sh fresh   helm|kaironctl|manifests
#   test-kind-published.sh upgrade helm|kaironctl|kaironctl-old|helm-crds-late
#   test-kind-published.sh ui-token helm|kaironctl|manifests
#   test-kind-published.sh ui-token-upgrade helm
#
# FROM (environment) is the release an upgrade starts from: 0.11.0 or 0.10.14.
set -euo pipefail

MODE=${1:?mode}
METHOD=${2:?method}
: "${KIND_CLUSTER:?set KIND_CLUSTER}"
FROM=${FROM:-0.10.14}
TO=0.11.1
case "$FROM" in 0.10.14 | 0.11.0) ;; *) echo "unsupported FROM=$FROM" >&2; exit 2 ;; esac
# 0.11.0 and 0.11.1 ship the same CRDs, so late CRDs hold nothing back there.
if [ "$METHOD" = helm-crds-late ] && [ "$FROM" != 0.10.14 ]; then echo "helm-crds-late needs FROM=0.10.14" >&2; exit 2; fi
REPO=https://github.com/zyvorai/zyvor-kairon
CHART=oci://ghcr.io/zyvorai/charts/kairon
CRD_URL=https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v$TO/deploy/crd.yaml

cd "$(dirname "$0")/.."
NS=upgrade-test
KNS=kairon-system
RNS=restart-cap
QNS=restart-quota
TMP=$(mktemp -d)
PF_PID=
trap '[ -z "$PF_PID" ] || kill "$PF_PID" 2>/dev/null || true; rm -rf "$TMP"' EXIT

step() { echo; echo "== $*"; }
diagnose() {
  kubectl -n "$KNS" get pods -o wide >&2 || true
  kubectl -n "$KNS" logs deploy/kairon-controller --tail=60 >&2 || true
  kubectl -n "$KNS" logs daemonset/kairon-node --tail=40 >&2 || true
  kubectl -n "$KNS" logs deploy/kairon-ui --tail=40 >&2 || true
  kubectl get machines.kairon.zyvor.dev -A -o yaml >&2 || true
}
fail() {
  echo "FAIL: $*" >&2
  diagnose
  exit 1
}
wait_for() { # description, command...
  local what=$1
  shift
  for _ in $(seq 90); do
    if "$@" >/dev/null 2>&1; then return 0; fi
    sleep 2
  done
  fail "timed out waiting for $what"
}

[ "$(kubectl config current-context)" = "kind-$KIND_CLUSTER" ] ||
  { echo "refusing to run: current context is not kind-$KIND_CLUSTER" >&2; exit 2; }

pods() { kubectl -n "$KNS" get pods -l "app.kubernetes.io/name=$1" -o json; }
mf() { kubectl -n "$1" get machine "$2" -o jsonpath="{$3}"; } # ns, name, jsonpath
scheduled() { [ -n "$(mf "$1" "$2" .spec.nodeName)" ]; }
admitted() { [ "$(mf "$1" "$2" .status.restart.admitted)" = true ]; }
ready_reason() { [ "$(mf "$1" "$2" '.status.conditions[?(@.type=="Ready")].reason')" = "$3" ]; }
power() { kubectl -n "$1" patch machine "$2" --type=merge -p "{\"spec\":{\"powerState\":\"$3\"}}"; }
reservations() { kubectl -n "$KNS" get pods -l kairon.zyvor.dev/capacity-reservation -o json; }
reserved_for() { # ns, name
  reservations | jq -e --arg s "/$1/$2" '[.items[] | select(.metadata.deletionTimestamp == null and .status.phase == "Running")
    | select(.metadata.annotations["kairon.zyvor.dev/reservation-for"] // "" | endswith($s))] | length > 0' >/dev/null
}
any_reservation() { reservations | jq -e '[.items[] | select(.metadata.deletionTimestamp == null and .status.phase == "Running")] | length > 0' >/dev/null; }

controller_healthy() {
  kubectl -n "$KNS" rollout status deploy/kairon-controller --timeout=300s || fail "controller rollout"
}
# kairon-node's readiness follows FluxVM, which kind does not have: require the
# pod of the current template to be Running with the expected image.
node_running() {
  local ds gen
  ds=$(kubectl -n "$KNS" get daemonset kairon-node -o json)
  gen=$(jq .metadata.generation <<<"$ds")
  jq -e --argjson g "$gen" '.status | .observedGeneration >= $g and .updatedNumberScheduled == .desiredNumberScheduled and .desiredNumberScheduled == 1' <<<"$ds" >/dev/null &&
    pods kairon-node | jq -e --arg img "$1" '[.items[] | select(.metadata.deletionTimestamp == null)] | length == 1 and .[0].status.phase == "Running" and .[0].spec.containers[0].image == $img and (.[0].status.containerStatuses[0].state.running != null)' >/dev/null
}
probe() { # app, port, path
  local pod
  pod=$(pods "$1" | jq -r '[.items[] | select(.metadata.deletionTimestamp == null)][0].metadata.name')
  kubectl get --raw "/api/v1/namespaces/$KNS/pods/$pod:$2/proxy$3"
}
no_restarts() {
  local n
  n=$(kubectl -n "$KNS" get pods -o json | jq '[.items[] | select(.metadata.labels["kairon.zyvor.dev/capacity-reservation"] == null) | .status.containerStatuses[]?.restartCount] | add // 0')
  [ "$n" = 0 ] || fail "$n container restarts in $KNS"
}
no_forbidden() {
  local app
  for app in kairon-controller kairon-node; do
    kubectl -n "$KNS" logs -l "app.kubernetes.io/name=$app" --all-containers --tail=-1 >"$TMP/$app.log"
    if grep -iE 'forbidden|cannot (get|list|watch|create|update|patch|delete) resource' "$TMP/$app.log" >"$TMP/denied"; then
      head -20 "$TMP/denied" >&2
      fail "$app was refused by the API server"
    fi
  done
}

# Every rule the installed release binds to a ServiceAccount must be granted.
installed_objects() {
  if [ "$METHOD" = manifests ]; then
    cat "$TMP"/manifests/{rbac,controller,node}.yaml
  else
    helm get manifest kairon -n "$KNS"
  fi
}
check_permissions() {
  local checked=0 sa ns verb group resource name
  installed_objects | kubectl create --dry-run=client -o json -f - | jq -s '[.[] | if .kind == "List" then .items[] else . end]' >"$TMP/manifest.json"
  jq -r '
    . as $all
    | $all[] | select(.kind | endswith("RoleBinding")) | . as $b
    | $all[] | select(.kind == $b.roleRef.kind and .metadata.name == $b.roleRef.name) | . as $role
    | $b.subjects[] | select(.kind == "ServiceAccount") | . as $s
    | $role.rules[] | . as $r
    | $r.verbs[] as $v | $r.apiGroups[] as $g | $r.resources[] as $res | ($r.resourceNames // ["-"])[] as $n
    | [$s.name, (if $b.kind == "RoleBinding" then ($b.metadata.namespace // "kairon-system") else "-" end), $v,
       (if $g == "" then "-" else $g end), $res, $n] | @tsv
  ' "$TMP/manifest.json" | sort -u >"$TMP/rules.tsv"
  while IFS=$'\t' read -r sa ns verb group resource name; do
    jq -n --arg user "system:serviceaccount:$KNS:$sa" --arg ns "$ns" --arg verb "$verb" --arg group "$group" \
      --arg resource "$resource" --arg name "$name" '
      def opt($v): if $v == "-" then "" else $v end;
      {apiVersion: "authorization.k8s.io/v1", kind: "SubjectAccessReview",
       spec: {user: $user, resourceAttributes: {namespace: opt($ns), verb: $verb, group: opt($group),
         resource: ($resource | split("/")[0]), subresource: ($resource | split("/")[1] // ""), name: opt($name)}}}' |
      kubectl create -f - -o json | jq -e '.status.allowed' >/dev/null ||
      fail "$sa may not $verb $resource.$group $name (namespace $ns)"
    checked=$((checked + 1))
  done <"$TMP/rules.tsv"
  [ "$checked" -gt 20 ] || fail "only $checked permissions checked"
  echo "$checked permissions granted"
}

snapshot() {
  local kind
  for kind in machines machinesets machinepools machineclaims machineinstancetypes machineclusterinstancetypes \
    machinepreferences machinequotas machinedisruptionbudgets machinenetworkpolicies networksecuritygroups \
    virtualnetworks migrationpolicies machinesnapshotschedules machineimages; do
    kubectl get "$kind.kairon.zyvor.dev" -A -o json |
      jq -S --arg k "$kind" '.items[] | {kind: $k, namespace: .metadata.namespace, name: .metadata.name, uid: .metadata.uid, spec: .spec}'
  done | jq -s -S 'sort_by(.kind, .namespace, .name)'
}

new_machine() { # ns, name, [nodeName]
  kubectl -n "$1" apply -f - <<YAML
apiVersion: kairon.zyvor.dev/v1
kind: Machine
metadata: {name: $2}
spec:
  ${3:+nodeName: $3}
  powerState: Running
  image: {path: /var/lib/fluxvm/images/test.qcow2}
  resources: {cpu: "1", memory: 128Mi}
YAML
}

# emulate STATUS: write what kairon-node would have reported for a real VM, and
# make sure it stays (kairon-node, finding no FluxVM, writes status too).
emulate() { # ns, name, phase, [runtimeID]
  for _ in $(seq 20); do
    kubectl -n "$1" patch machine "$2" --subresource=status --type=merge \
      -p "{\"status\":{\"phase\":\"$3\"${4:+,\"runtimeID\":\"$4\"}}}" >/dev/null
    sleep 7
    if [ -n "${4:-}" ]; then
      [ "$(mf "$1" "$2" .status.runtimeID)" = "$4" ] && return 0
    else
      [ "$(mf "$1" "$2" .status.phase)" = "$3" ] && return 0
    fi
  done
  fail "could not emulate status $3 on $1/$2"
}

# Machines for the restart checks, made with whatever release is installed now:
# cap-vm Stopped with a node; quota allows 2, held by run (emulated running)
# and off (emulated stopped).
seed_restart() {
  kubectl create namespace "$RNS"
  kubectl create namespace "$QNS"
  kubectl -n "$QNS" apply -f - <<YAML
apiVersion: kairon.zyvor.dev/v1
kind: MachineQuota
metadata: {name: quota}
spec: {maxMachines: 2}
YAML
  new_machine "$RNS" cap-vm
  new_machine "$QNS" run
  new_machine "$QNS" parked
  wait_for "cap-vm scheduled" scheduled "$RNS" cap-vm
  wait_for "quota/run scheduled" scheduled "$QNS" run
  wait_for "quota/parked scheduled" scheduled "$QNS" parked
  power "$RNS" cap-vm Stopped
  power "$QNS" parked Stopped
  sleep 10
  emulate "$RNS" cap-vm Stopped
  emulate "$QNS" parked Stopped
  emulate "$QNS" run Running emulated-run
}

check_quota_restart() {
  step "restart answer: MachineQuota"
  [ "$(mf "$QNS" run .status.runtimeID)" = emulated-run ] || fail "emulated runtime lost"
  if [ "$MODE" = upgrade ] && [ "$FROM" = 0.10.14 ]; then
    [ -z "$(mf "$QNS" run .status.restart)" ] || fail "a running Machine was given a restart answer"
  elif [ "$MODE" = upgrade ]; then
    admitted "$QNS" run || fail "the admission recorded by $FROM was lost"
  else
    admitted "$QNS" run || fail "a Machine placed by $TO is not admitted"
  fi
  # A third Machine takes the slot the stopped one gave up.
  new_machine "$QNS" third
  wait_for "quota/third scheduled" scheduled "$QNS" third
  wait_for "quota/third admitted" admitted "$QNS" third
  emulate "$QNS" parked Stopped
  power "$QNS" parked Running
  wait_for "the restart over quota to be held" ready_reason "$QNS" parked QuotaBlocked
  new_machine "$QNS" preassigned "$NODE"
  wait_for "the preassigned Machine over quota to be held" ready_reason "$QNS" preassigned QuotaBlocked
  sleep 20
  local n
  for n in parked preassigned; do
    ready_reason "$QNS" "$n" QuotaBlocked || fail "$n no longer held for quota"
    if admitted "$QNS" "$n"; then fail "$n admitted over quota"; fi
    if reserved_for "$QNS" "$n"; then fail "$n holds capacity while over quota"; fi
    echo "$n held: $(mf "$QNS" "$n" '.status.conditions[?(@.type=="Ready")].message') restart=$(mf "$QNS" "$n" .status.restart)"
  done
  kubectl -n "$QNS" patch machinequota quota --type=merge -p '{"spec":{"maxMachines":4}}'
  for n in parked preassigned; do
    wait_for "$n admitted once quota allows" admitted "$QNS" "$n"
    wait_for "a reservation for $n" reserved_for "$QNS" "$n"
    echo "$n admitted after the quota was raised"
  done
}

check_capacity_restart() {
  step "restart answer: node capacity"
  wait_for "the default ServiceAccount" kubectl -n "$RNS" get serviceaccount default
  sleep 10
  local millis alloc used free
  millis='def m: if . == null then 0 elif endswith("m") then (rtrimstr("m")|tonumber) else (tonumber*1000) end;'
  alloc=$(kubectl get node "$NODE" -o json | jq "$millis .status.allocatable.cpu | m")
  used=$(kubectl get pods -A -o json | jq "$millis [.items[] | select(.status.phase != \"Succeeded\" and .status.phase != \"Failed\") | .spec.containers[].resources.requests.cpu | m] | add")
  free=$((alloc - used))
  echo "node $NODE: allocatable ${alloc}m, requested ${used}m, free ${free}m"
  [ "$free" -ge 500 ] || fail "need 500m free CPU"
  # Leaves 50m; a 1-vCPU Machine counts 125m at overcommit ratio 8.
  kubectl -n "$RNS" apply -f - <<YAML
apiVersion: v1
kind: Pod
metadata: {name: hog}
spec:
  terminationGracePeriodSeconds: 1
  containers:
    - name: c
      image: registry.k8s.io/pause:3.10
      resources: {requests: {cpu: $((free - 50))m}}
YAML
  kubectl -n "$RNS" wait --for=condition=Ready pod/hog --timeout=120s
  emulate "$RNS" cap-vm Stopped
  power "$RNS" cap-vm Running
  held_for_cpu() { mf "$RNS" "$1" .status.restart.message | grep -q 'insufficient CPU'; }
  wait_for "the restart on a full node to be held" held_for_cpu cap-vm
  wait_for "kairon-node to report the hold" ready_reason "$RNS" cap-vm RestartNotAdmitted
  new_machine "$RNS" preassigned "$NODE"
  wait_for "the preassigned Machine on a full node to be held" held_for_cpu preassigned
  sleep 15
  local n
  for n in cap-vm preassigned; do
    if admitted "$RNS" "$n"; then fail "$n admitted on a full node"; fi
    if reserved_for "$RNS" "$n"; then fail "$n given capacity on a full node"; fi
    echo "$n status.restart=$(mf "$RNS" "$n" .status.restart)"
  done
  kubectl -n "$RNS" delete pod hog --wait
  for n in cap-vm preassigned; do
    wait_for "$n admitted once there is room" admitted "$RNS" "$n"
    wait_for "a reservation for $n" reserved_for "$RNS" "$n"
    echo "$n admitted after the Pod was removed"
  done
}

apply_crds_as_documented() {
  kubectl apply --server-side --force-conflicts -f "$CRD_URL" >"$TMP/apply.log" || { cat "$TMP/apply.log"; fail "documented CRD apply"; }
}

fetch_kaironctl() { # version, destination
  local d=$TMP/dl-$1
  mkdir -p "$d"
  curl -fsSL --retry 6 --retry-all-errors -o "$d/kaironctl-linux-amd64" "$REPO/releases/download/v$1/kaironctl-linux-amd64"
  curl -fsSL --retry 6 --retry-all-errors -o "$d/SHA256SUMS" "$REPO/releases/download/v$1/SHA256SUMS"
  (cd "$d" && grep ' kaironctl-linux-amd64$\| \*kaironctl-linux-amd64$' SHA256SUMS | sha256sum -c -) || fail "kaironctl $1 checksum"
  install -m 755 "$d/kaironctl-linux-amd64" "$2"
}

# The dashboard: page, one asset, sign-in (or token), a wrong one refused, and
# a Machine visible through the API.
check_ui() {
  step "web UI"
  kubectl -n "$KNS" rollout status deploy/kairon-ui --timeout=300s || fail "kairon-ui rollout"
  [ "$(kubectl -n "$KNS" get deploy kairon-ui -o jsonpath='{.spec.template.spec.containers[0].image}')" = "ghcr.io/zyvorai/kairon-ui:v$TO" ] || fail "kairon-ui image"
  kubectl -n "$KNS" port-forward deploy/kairon-ui 18082:18082 >"$TMP/pf.log" 2>&1 &
  PF_PID=$!
  local u=https://127.0.0.1:18082 asset token
  wait_for "the dashboard" curl -fsk "$u/healthz"
  curl -fsk "$u/" >"$TMP/index.html" || fail "dashboard index"
  grep -qi '<html' "$TMP/index.html" || fail "index is not HTML"
  asset=$(grep -oE '(src|href)="[^"]+\.(js|css)[^"]*"' "$TMP/index.html" | head -1 | cut -d'"' -f2)
  [ -n "$asset" ] || fail "no asset referenced by the index"
  curl -fsk -o "$TMP/asset" "$u/${asset#/}" || fail "asset $asset"
  [ "$(curl -sk -o /dev/null -w '%{http_code}' "$u/api/v1/machines?namespace=_all")" = 401 ] || fail "machines served without sign-in"
    local pw
    pw=$(kubectl -n "$KNS" get secret kairon-ui-session -o jsonpath='{.data.defaultAdminPassword}' | base64 -d)
    [ "${#pw}" -ge 20 ] || fail "no generated admin password"
    [ "$(curl -sk -o /dev/null -w '%{http_code}' -d '{"username":"admin","password":"Admin@321"}' "$u/api/v1/auth/login")" = 401 ] || fail "well-known password accepted"
    token=$(jq -n --arg p "$pw" '{username:"admin",password:$p}' | curl -fsk -d @- "$u/api/v1/auth/login" | jq -r .token)
  echo "::add-mask::$token"
  curl -fsk -H "Authorization: Bearer $token" "$u/api/v1/machines?namespace=_all" >"$TMP/machines.json" || fail "GET machines"
  grep -q cap-vm "$TMP/machines.json" || fail "the dashboard API does not list cap-vm"
  curl -fsk -H "Authorization: Bearer $token" "$u/api/v1/overview" >/dev/null || fail "GET overview"
  kill "$PF_PID"
  PF_PID=
  echo "dashboard: index, asset, sign-in, machines, overview OK"
}

health() {
  step "health and images"
  controller_healthy
  wait_for "kairon-node $TO" node_running "ghcr.io/zyvorai/kairon-node:v$TO"
  [ "$(kubectl -n "$KNS" get deploy kairon-controller -o jsonpath='{.spec.template.spec.containers[0].image}')" = "ghcr.io/zyvorai/kairon-controller:v$TO" ] || fail "controller image"
  kubectl -n "$KNS" get pods -o json | jq -r '.items[].status.containerStatuses[]? | "\(.image) \(.imageID)"' | sort -u
  sleep 60
  node_running "ghcr.io/zyvorai/kairon-node:v$TO" || fail "kairon-node is not running"
  probe kairon-controller 32301 /readyz || fail "controller /readyz"
  probe kairon-node 32302 /healthz || fail "kairon-node /healthz"
  no_restarts
}

crds_match() {
  step "CRDs match the v$TO deploy/crd.yaml"
  # Compare the way the CRDs were applied, or only the annotation differs.
  local how=(--server-side --force-conflicts)
  [ "$METHOD" != manifests ] || how=()
  kubectl diff "${how[@]}" -f "$TMP/crd-$TO.yaml" >"$TMP/crd.diff" || { head -60 "$TMP/crd.diff" >&2; fail "the CRDs differ from v$TO's"; }
  echo "no difference"
}

doctor() {
  step "kaironctl $TO doctor"
  "$TMP/kaironctl" doctor 2>&1 | tee "$TMP/doctor.log" || true
  if grep -qi 'missing fields' "$TMP/doctor.log"; then fail "doctor reports CRD drift"; fi
}

step "prepare"
helm version --short
curl -fsSL --retry 6 --retry-all-errors -o "$TMP/crd-$TO.yaml" "$CRD_URL"
fetch_kaironctl "$TO" "$TMP/kaironctl"
kubectl wait --for=condition=Ready node --all --timeout=180s
NODE=$(kubectl get nodes -o jsonpath='{.items[0].metadata.name}')
kubectl label node "$NODE" kairon.zyvor.dev/capable=true --overwrite
# 0.11.0 counts a vCPU as 1/8 CPU with this; 0.10.14 ignores it.
kubectl annotate node "$NODE" kairon.zyvor.dev/cpu-overcommit-ratio=8

# The dashboard with a shared token (ui.token, or deploy/ui.yaml): it starts
# without restarts or added flags, takes that token and refuses any other.
ui_serves_token() { # token
  local u=https://127.0.0.1:18082 code
  kubectl -n "$KNS" rollout status deploy/kairon-ui --timeout=300s || fail "kairon-ui rollout"
  kubectl -n "$KNS" get deploy kairon-ui -o json | jq -e --arg img "ghcr.io/zyvorai/kairon-ui:v$TO" \
    '.spec.template.spec.containers[0] | .image == $img and ([(.command // [])[], (.args // [])[] | select(test("^--?token"))] | length == 0)' >/dev/null ||
    fail "kairon-ui image, or a -token flag was added"
  kubectl -n "$KNS" port-forward deploy/kairon-ui 18082:18082 >"$TMP/pf.log" 2>&1 &
  PF_PID=$!
  wait_for "the dashboard" curl -fsk "$u/healthz"
  status() { curl -sk -o /dev/null -w '%{http_code}' "$@"; }
  local path
  for path in "/api/v1/machines?namespace=_all" /api/v1/overview; do
    code=$(status -H "Authorization: Bearer $1" "$u$path")
    echo "GET $path with the token: $code"
    [ "$code" = 200 ] || fail "$path refused the shared token"
    code=$(status "$u$path")
    echo "GET $path without a token: $code"
    [ "$code" = 401 ] || fail "$path served without a token"
    code=$(status -H "Authorization: Bearer wrong-$1" "$u$path")
    echo "GET $path with a wrong token: $code"
    [ "$code" = 401 ] || fail "$path served with a wrong token"
  done
  kill "$PF_PID"
  PF_PID=
  sleep 30
  pods kairon-ui | jq -e '[.items[] | select(.metadata.deletionTimestamp == null)] | length == 1 and (.[0].status.containerStatuses[0] | .ready and .restartCount == 0)' >/dev/null ||
    fail "kairon-ui is not ready, or restarted"
  kubectl -n "$KNS" get pods
  kubectl -n "$KNS" logs deploy/kairon-ui --tail=20
}

ui_token() {
  local token
  token=$(openssl rand -hex 24)
  echo "::add-mask::$token"
  step "dashboard with a shared token ($METHOD)"
  case "$METHOD" in
  helm)
    helm install kairon "$CHART" --version "$TO" -n "$KNS" --create-namespace --set ui.enabled=true --set "ui.token=$token"
    ;;
  kaironctl)
    "$TMP/kaironctl" install --set ui.enabled=true --set "ui.token=$token" >"$TMP/install.log" 2>&1 ||
      { sed 's/Password:.*/Password: ***/' "$TMP/install.log"; fail "kaironctl install"; }
    ;;
  manifests)
    curl -fsSL --retry 6 --retry-all-errors -o "$TMP/manifests.tgz" "$REPO/releases/download/v$TO/kairon-manifests-v$TO.tgz"
    tar -xzf "$TMP/manifests.tgz" -C "$TMP"
    sed -i "s/REPLACE_WITH_A_REAL_TOKEN/$token/" "$TMP/manifests/ui.yaml"
    kubectl create namespace "$KNS"
    for f in crd rbac ui; do kubectl apply -f "$TMP/manifests/$f.yaml" >/dev/null || fail "apply $f.yaml"; done
    ;;
  *) fail "unknown method" ;;
  esac
  ui_serves_token "$token"
}

# The same token, set on $FROM (where kairon-ui does not read it) and carried
# over by the upgrade.
ui_token_upgrade() {
  local token
  token=$(openssl rand -hex 24)
  echo "::add-mask::$token"
  step "install $FROM with a shared token"
  helm install kairon "$CHART" --version "$FROM" -n "$KNS" --create-namespace --set ui.enabled=true --set "ui.token=$token"
  sleep 60
  kubectl -n "$KNS" get pods
  kubectl -n "$KNS" logs deploy/kairon-ui --tail=5 || true
  step "upgrade $FROM -> $TO"
  apply_crds_as_documented
  helm upgrade kairon "$CHART" --version "$TO" -n "$KNS" --reset-then-reuse-values
  ui_serves_token "$token"
}

case "$MODE" in
ui-token)
  ui_token
  echo "ui-token $METHOD ($TO): OK"
  exit 0
  ;;
ui-token-upgrade)
  [ "$METHOD" = helm ] || fail "unknown method"
  ui_token_upgrade
  echo "ui-token-upgrade $METHOD ($FROM -> $TO): OK"
  exit 0
  ;;
fresh)
  step "fresh install of $TO ($METHOD)"
  case "$METHOD" in
  helm)
    helm install kairon "$CHART" --version "$TO" -n "$KNS" --create-namespace --set controller.interval=3s --set ui.enabled=true
    ;;
  kaironctl)
    # The chart embedded in the released binary. Output holds the throwaway
    # dashboard password, so it is not printed.
    "$TMP/kaironctl" install --set controller.interval=3s --set ui.enabled=true >"$TMP/install.log" 2>&1 ||
      { sed 's/Password:.*/Password: ***/' "$TMP/install.log"; fail "kaironctl install"; }
    ;;
  manifests)
    curl -fsSL --retry 6 --retry-all-errors -o "$TMP/manifests.tgz" "$REPO/releases/download/v$TO/kairon-manifests-v$TO.tgz"
    tar -xzf "$TMP/manifests.tgz" -C "$TMP"
    sed -i 's/"--interval=[0-9a-z]*"/"--interval=3s"/' "$TMP/manifests/controller.yaml"
    kubectl create namespace "$KNS"
    # The documented commands (docs/getting-started.md). The dashboard with a
    # shared token is the ui-token mode.
    for f in crd rbac controller node; do kubectl apply -f "$TMP/manifests/$f.yaml" >/dev/null || fail "apply $f.yaml"; done
    ;;
  *) fail "unknown method" ;;
  esac
  health
  crds_match
  step "permissions"
  check_permissions
  step "a new Machine is scheduled, admitted and reserved"
  kubectl create namespace "$NS"
  kubectl apply -f scripts/testdata/upgrade-resources.yaml
  new_machine "$NS" vm
  wait_for "Machine vm scheduled" scheduled "$NS" vm
  wait_for "Machine vm admitted" admitted "$NS" vm
  wait_for "a reservation for vm" reserved_for "$NS" vm
  seed_restart
  ;;
upgrade)
  step "install the published chart $FROM"
  helm install kairon "$CHART" --version "$FROM" -n "$KNS" --create-namespace --set controller.interval=3s
  controller_healthy
  wait_for "kairon-node $FROM" node_running "ghcr.io/zyvorai/kairon-node:v$FROM"
  step "create resources on $FROM"
  kubectl create namespace "$NS"
  kubectl apply -f scripts/testdata/upgrade-resources.yaml
  new_machine "$NS" vm
  wait_for "Machine vm scheduled by $FROM" scheduled "$NS" vm
  seed_restart
  sleep 10
  snapshot >"$TMP/before.json"
  jq -r '.[] | "\(.kind) \(.namespace // "-")/\(.name)"' "$TMP/before.json"

  step "upgrade $FROM -> $TO ($METHOD)"
  case "$METHOD" in
  helm)
    apply_crds_as_documented
    helm upgrade kairon "$CHART" --version "$TO" -n "$KNS" --reset-then-reuse-values
    ;;
  helm-crds-late)
    helm upgrade kairon "$CHART" --version "$TO" -n "$KNS" --reset-then-reuse-values
    ;;
  kaironctl)
    "$TMP/kaironctl" upgrade --check | tee "$TMP/check.log"
    grep -q "$FROM -> $TO" "$TMP/check.log" || fail "upgrade --check did not offer $FROM -> $TO"
    "$TMP/kaironctl" upgrade
    ;;
  kaironctl-old)
    fetch_kaironctl "$FROM" "$TMP/kaironctl-old"
    "$TMP/kaironctl-old" upgrade --chart "$CHART" --version "$TO"
    ;;
  *) fail "unknown method" ;;
  esac
  health

  if [ "$METHOD" = helm-crds-late ]; then
    step "without the new CRDs a stopped Machine does not start"
    power "$RNS" cap-vm Running
    wait_for "kairon-node to hold the start" ready_reason "$RNS" cap-vm RestartNotAdmitted
    sleep 45
    ready_reason "$RNS" cap-vm RestartNotAdmitted || fail "hold lifted without the CRDs"
    [ -z "$(mf "$RNS" cap-vm .status.restart)" ] || fail "status.restart stored by the old CRD"
    mf "$RNS" cap-vm .status.message; echo
    step "applying the CRDs afterwards recovers"
    apply_crds_as_documented
    wait_for "cap-vm admitted after the CRDs" admitted "$RNS" cap-vm
    wait_for "a reservation for cap-vm" reserved_for "$RNS" cap-vm
    power "$RNS" cap-vm Stopped
    no_answer() { [ -z "$(mf "$RNS" cap-vm .status.restart)" ] && ! reserved_for "$RNS" cap-vm; }
    wait_for "cap-vm powered off again" no_answer
    # The only spec change since the snapshot was cap-vm's powerState.
  fi

  step "settings and CRDs"
  [ "$(helm get values kairon -n "$KNS" -o json | jq -r .controller.interval)" = 3s ] || fail "controller.interval was not kept"
  kubectl -n "$KNS" get deploy kairon-controller -o json | jq -e '.spec.template.spec.containers[0].args | index("--interval=3s")' >/dev/null ||
    fail "the controller does not run with the kept interval"
  [ "$(helm list -n "$KNS" -o json | jq -r '.[0].chart')" = "kairon-$TO" ] || fail "release is not kairon-$TO"
  crds_match
  step "permissions"
  check_permissions
  step "resources survived"
  snapshot >"$TMP/after.json"
  diff -u "$TMP/before.json" "$TMP/after.json" || fail "objects changed across the upgrade"
  for kind in $(jq -r '[.[].kind] | unique[]' "$TMP/after.json"); do
    kubectl get "$kind.kairon.zyvor.dev" -A -o json | kubectl replace --dry-run=server -f - >/dev/null || fail "a stored $kind is refused by the new CRD"
  done
  step "a Machine placed by $FROM that never ran is answered"
  wait_for "Machine vm admitted" admitted "$NS" vm
  step "the upgraded controller schedules and reserves"
  new_machine "$NS" vm-after
  wait_for "a new Machine to be scheduled" scheduled "$NS" vm-after
  wait_for "a capacity reservation Pod" any_reservation
  ;;
*) fail "unknown mode" ;;
esac

check_quota_restart
check_capacity_restart
doctor
if [ "$MODE" = upgrade ]; then
  "$TMP/kaironctl" upgrade --check | tee "$TMP/check.log" || true
  grep -q 'Up to date' "$TMP/check.log" || fail "upgrade --check does not say up to date"
fi
if [ "$MODE" = fresh ] && [ "$METHOD" != manifests ]; then check_ui; fi
no_forbidden
no_restarts

echo
[ "$MODE" != upgrade ] || TO="$FROM -> $TO"
echo "$MODE $METHOD ($TO): OK"

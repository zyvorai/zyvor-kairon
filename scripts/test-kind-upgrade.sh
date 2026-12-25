#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
#
# Upgrade test: install a published chart on a fresh single-node kind cluster,
# create resources, upgrade to the chart in this tree, then check that the
# control plane is healthy, has its permissions and kept every object. No VM is
# started (kind has no FluxVM). See docs/guides/upgrade-testing.md.
#
#   KIND_CLUSTER=name scripts/test-kind-upgrade.sh 0.10.14 [helm|kaironctl]
#
# Needs docker, kind, kubectl, helm 3.14 or later and jq (and go for the
# kaironctl method). The kube context must be kind-$KIND_CLUSTER.
set -euo pipefail

FROM=${1:?usage: test-kind-upgrade.sh FROM_CHART_VERSION [helm|kaironctl]}
METHOD=${2:-helm}
: "${KIND_CLUSTER:?set KIND_CLUSTER to the kind cluster to use}"
case "$METHOD" in helm | kaironctl) ;; *) echo "unknown method: $METHOD" >&2; exit 2 ;; esac

cd "$(dirname "$0")/.."
NS=upgrade-test
KNS=kairon-system
TAG="upgrade-$KIND_CLUSTER"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

step() { echo; echo "== $*"; }
diagnose() {
  kubectl -n "$KNS" get pods -o wide >&2 || true
  kubectl -n "$KNS" logs deploy/kairon-controller --tail=60 >&2 || true
  kubectl -n "$KNS" logs daemonset/kairon-node --tail=30 >&2 || true
  kubectl -n "$NS" get machines -o yaml >&2 || true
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

scheduled() { [ -n "$(kubectl -n "$NS" get machine "$1" -o jsonpath='{.status.nodeName}')" ]; }
pods() { kubectl -n "$KNS" get pods -l "app.kubernetes.io/name=$1" -o json; }

controller_healthy() {
  kubectl -n "$KNS" rollout status deploy/kairon-controller --timeout=300s || fail "controller rollout"
}
# kairon-node's readiness follows FluxVM's /readyz, which kind does not have, so
# "rollout status" would never finish: require the pod of the current template
# to be Running and answering /healthz instead.
node_running() {
  local ds gen
  ds=$(kubectl -n "$KNS" get daemonset kairon-node -o json)
  gen=$(jq .metadata.generation <<<"$ds")
  jq -e --argjson g "$gen" '.status | .observedGeneration >= $g and .updatedNumberScheduled == .desiredNumberScheduled and .desiredNumberScheduled == 1' <<<"$ds" >/dev/null &&
    pods kairon-node | jq -e --arg img "$1" '[.items[] | select(.metadata.deletionTimestamp == null)] | length == 1 and .[0].status.phase == "Running" and .[0].spec.containers[0].image == $img and (.[0].status.containerStatuses[0].state.running != null)' >/dev/null
}
probe() { # app, path
  local pod port=32301
  [ "$1" = kairon-node ] && port=32302 # values.yaml node.healthPort
  pod=$(pods "$1" | jq -r '[.items[] | select(.metadata.deletionTimestamp == null)][0].metadata.name')
  kubectl get --raw "/api/v1/namespaces/$KNS/pods/$pod:$port/proxy$2"
}
no_restarts() {
  local n
  n=$(kubectl -n "$KNS" get pods -o json | jq '[.items[] | select(.metadata.labels["kairon.zyvor.dev/capacity-reservation"] == null) | .status.containerStatuses[]?.restartCount] | add // 0')
  [ "$n" = 0 ] || fail "$n container restarts in $KNS"
}

# uid and spec of every Kairon object the test (or the controller, on its
# behalf) created.
snapshot() {
  local kind
  for kind in machines machinesets machinepools machineclaims machineinstancetypes machineclusterinstancetypes \
    machinepreferences machinequotas machinedisruptionbudgets machinenetworkpolicies networksecuritygroups \
    virtualnetworks migrationpolicies machinesnapshotschedules machineimages; do
    kubectl get "$kind.kairon.zyvor.dev" -A -o json |
      jq -S --arg k "$kind" '.items[] | {kind: $k, namespace: .metadata.namespace, name: .metadata.name, uid: .metadata.uid, spec: .spec}'
  done | jq -s -S 'sort_by(.kind, .namespace, .name)'
}

# Every rule the installed release binds to a ServiceAccount must be granted.
check_permissions() {
  local checked=0 sa ns verb group resource name
  helm get manifest kairon -n "$KNS" | kubectl create --dry-run=client -o json -f - | jq -s '[.[] | if .kind == "List" then .items[] else . end]' >"$TMP/manifest.json"
  jq -r '
    . as $all
    | $all[] | select(.kind | endswith("RoleBinding")) | . as $b
    | $all[] | select(.kind == $b.roleRef.kind and .metadata.name == $b.roleRef.name) | . as $role
    | $b.subjects[] | select(.kind == "ServiceAccount") | . as $s
    | $role.rules[] | . as $r
    | $r.verbs[] as $v | $r.apiGroups[] as $g | $r.resources[] as $res | ($r.resourceNames // ["-"])[] as $n
    | [$s.name, (if $b.kind == "RoleBinding" then $b.metadata.namespace else "-" end), $v,
       (if $g == "" then "-" else $g end), $res, $n] | @tsv
  ' "$TMP/manifest.json" | sort -u >"$TMP/rules.tsv"
  # A SubjectAccessReview takes group and resource as they are, so it also works
  # for rules about CRDs that are not installed (VolumeSnapshots, Cilium).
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

new_machine() { # name
  kubectl -n "$NS" apply -f - <<YAML
apiVersion: kairon.zyvor.dev/v1
kind: Machine
metadata: {name: $1}
spec:
  image: {path: /var/lib/fluxvm/images/test.qcow2}
  resources: {cpu: "1", memory: 128Mi}
YAML
}

step "build the images from this tree"
for target in controller node; do
  docker build -q --target "$target" -t "kairon-$target:$TAG" .
  kind load docker-image --name "$KIND_CLUSTER" "kairon-$target:$TAG"
done

step "install the published chart $FROM"
kubectl wait --for=condition=Ready node --all --timeout=180s
kubectl label node --all kairon.zyvor.dev/capable=true --overwrite
# controller.interval stands for an operator's own setting: it must survive.
helm install kairon oci://ghcr.io/zyvorai/charts/kairon --version "$FROM" -n "$KNS" --create-namespace \
  --set controller.interval=3s
old_node_image=$(kubectl -n "$KNS" get daemonset kairon-node -o jsonpath='{.spec.template.spec.containers[0].image}')
controller_healthy
wait_for "kairon-node from $FROM" node_running "$old_node_image"

step "create resources"
kubectl create namespace "$NS"
kubectl apply -f scripts/testdata/upgrade-resources.yaml
new_machine vm
wait_for "Machine vm to be scheduled by $FROM" scheduled vm
# Let the controller finish creating the MachineSet's and pool's Machines.
sleep 20
snapshot >"$TMP/before.json"
jq -r '.[] | "\(.kind) \(.namespace // "-")/\(.name)"' "$TMP/before.json"
node_of_vm=$(kubectl -n "$NS" get machine vm -o jsonpath='{.status.nodeName}')

step "upgrade to the tree's chart ($METHOD)"
images=(--set "controller.image.repository=kairon-controller" --set "controller.image.tag=$TAG"
  --set "node.image.repository=kairon-node" --set "node.image.tag=$TAG")
if [ "$METHOD" = helm ]; then
  # CRDs first. --force-conflicts: helm install owns the CRDs' fields, so a
  # server-side apply without it is refused as soon as a schema changed.
  kubectl apply --server-side --force-conflicts -f deploy/crd.yaml >/dev/null
  helm upgrade kairon charts/kairon -n "$KNS" --reset-then-reuse-values "${images[@]}"
else
  go build -o "$TMP/kaironctl" ./cmd/kaironctl
  "$TMP/kaironctl" upgrade --chart "$PWD/charts/kairon" "${images[@]}"
fi

step "health"
controller_healthy
wait_for "the upgraded kairon-node" node_running "kairon-node:$TAG"
# Long enough for several reconcile ticks and for a crash loop to show.
sleep 60
node_running "kairon-node:$TAG" || fail "kairon-node is not running"
probe kairon-controller /readyz || fail "controller /readyz"
probe kairon-node /healthz || fail "kairon-node /healthz"
no_restarts

step "settings and CRDs"
[ "$(helm get values kairon -n "$KNS" -o json | jq -r .controller.interval)" = 3s ] || fail "controller.interval was not kept"
kubectl -n "$KNS" get deploy kairon-controller -o json | jq -e '.spec.template.spec.containers[0].args | index("--interval=3s")' >/dev/null ||
  fail "the controller does not run with the kept interval"
kubectl diff --server-side --force-conflicts -f deploy/crd.yaml >"$TMP/crd.diff" || { head -40 "$TMP/crd.diff" >&2; fail "the CRDs differ from this tree's"; }

step "permissions"
check_permissions

step "resources survived"
snapshot >"$TMP/after.json"
diff -u "$TMP/before.json" "$TMP/after.json" || fail "objects changed across the upgrade"
[ "$(kubectl -n "$NS" get machine vm -o jsonpath='{.status.nodeName}')" = "$node_of_vm" ] || fail "Machine vm moved"
# Existing objects must still pass the new schema and its rules.
for kind in $(jq -r '[.[].kind] | unique[]' "$TMP/after.json"); do
  kubectl get "$kind.kairon.zyvor.dev" -A -o json | kubectl replace --dry-run=server -f - >/dev/null || fail "a stored $kind is refused by the new CRD"
done

step "the upgraded controller reconciles"
new_machine vm-after
wait_for "a new Machine to be scheduled" scheduled vm-after
reservation() {
  kubectl -n "$KNS" get pods -l kairon.zyvor.dev/capacity-reservation -o json |
    jq -e '[.items[] | select(.metadata.deletionTimestamp == null and .status.phase == "Running")] | length > 0'
}
wait_for "a capacity reservation Pod (new in 0.11.0, needs the new Role)" reservation
no_forbidden
no_restarts

echo
echo "upgrade $FROM -> tree ($METHOD): OK"

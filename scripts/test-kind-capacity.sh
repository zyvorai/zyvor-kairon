#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
#
# Pods and Machines share one node's capacity, checked against a real
# kube-scheduler and kubelet. Scheduling only: no VM is started, so no KVM.
# Needs a single-node cluster with Kairon installed (kairon-controller running,
# capacity reservation on), kubectl and jq. See docs/guides/node-capacity.md.
set -euo pipefail

NS=capacity-test
KNS=kairon-system
SELECTOR=kairon.zyvor.dev/capacity-reservation
NODE=$(kubectl get nodes -o jsonpath='{.items[0].metadata.name}')

fail() {
  echo "FAIL: $*" >&2
  kubectl get pods -A -o wide >&2 || true
  kubectl -n "$NS" get machines -o yaml >&2 || true
  kubectl -n "$KNS" logs deploy/kairon-controller --tail=50 >&2 || true
  exit 1
}

wait_for() { # description, command...
  local what=$1
  shift
  for _ in $(seq 60); do
    if "$@" >/dev/null 2>&1; then return 0; fi
    sleep 2
  done
  fail "timed out waiting for $what"
}

machine_field() { kubectl -n "$NS" get machine vm -o jsonpath="{$1}"; }
reservations() { kubectl -n "$KNS" get pods -l "$SELECTOR" -o json | jq -r '.items[] | select(.metadata.deletionTimestamp == null)'; }
reserved_cpu() { [ "$(reservations | jq -r '.spec.containers[0].resources.requests.cpu' )" = "$1" ] && [ "$(reservations | jq -r .status.phase)" = Running ]; }
no_reservation() { [ -z "$(reservations)" ]; }

hog() { # name, millicores
  kubectl -n "$NS" apply -f - <<YAML
apiVersion: v1
kind: Pod
metadata: {name: $1}
spec:
  terminationGracePeriodSeconds: 1
  containers:
    - name: c
      image: registry.k8s.io/pause:3.10
      resources: {requests: {cpu: ${2}m}}
YAML
}
scheduled() { [ "$(kubectl -n "$NS" get pod "$1" -o jsonpath='{.status.conditions[?(@.type=="PodScheduled")].status}')" = "$2" ]; }

kubectl label node "$NODE" kairon.zyvor.dev/capable=true --overwrite
kubectl create namespace "$NS"
# Pods are refused until the namespace's default ServiceAccount exists.
wait_for "the default ServiceAccount" kubectl -n "$NS" get serviceaccount default

# The sizes below come from one snapshot of the requests, so a Pod that is on
# its way out (kairon-node after its DaemonSet is deleted, the controller's old
# replica) would leave more room later than the test expects.
nothing_terminating() {
  local pods
  pods=$(kubectl get pods -A -o json) && jq -e 'all(.items[]; .metadata.deletionTimestamp == null)' <<<"$pods"
}
wait_for "terminating Pods to be gone" nothing_terminating

millis='def m: if . == null then 0 elif endswith("m") then (rtrimstr("m")|tonumber) else (tonumber*1000) end;'
alloc=$(kubectl get node "$NODE" -o json | jq "$millis .status.allocatable.cpu | m")
used=$(kubectl get pods -A -o json | jq "$millis [.items[] | select(.status.phase != \"Succeeded\" and .status.phase != \"Failed\") | .spec.containers[].resources.requests.cpu | m] | add")
free=$((alloc - used))
echo "node $NODE: allocatable ${alloc}m, requested ${used}m, free ${free}m"
[ "$free" -ge 1500 ] || fail "need 1500m free CPU"
# Leaves 500m: enough for nothing that needs a whole CPU.
big=$((free - 500))

echo "== 1. Kairon counts Pods"
hog hog "$big"
wait_for "hog to be scheduled" scheduled hog True
kubectl -n "$NS" apply -f - <<YAML
apiVersion: kairon.zyvor.dev/v1
kind: Machine
metadata: {name: vm}
spec:
  powerState: Running
  image: {path: /var/lib/fluxvm/images/none.qcow2}
  resources: {cpu: "1", memory: 512Mi}
YAML
pending_for_cpu() { machine_field .status.message | grep -q 'insufficient CPU'; }
wait_for "the Machine to be refused for CPU" pending_for_cpu
[ -z "$(machine_field .spec.nodeName)" ] || fail "Machine placed on a full node"

echo "== 2. the Machine is placed once there is room, and reserved"
kubectl -n "$NS" delete pod hog --wait
assigned() { [ "$(machine_field .spec.nodeName)" = "$NODE" ]; }
wait_for "the Machine to be scheduled" assigned
wait_for "a Running 1-CPU placeholder" reserved_cpu 1

echo "== 3. kube-scheduler counts the Machine"
hog late "$big"
wait_for "the Pod to be refused" scheduled late False
sleep 10
scheduled late False || fail "a Pod was scheduled into the Machine's capacity"

echo "== 4. drain evicts placeholders without --force and they stay gone while cordoned"
kubectl drain "$NODE" --pod-selector="$SELECTOR" --timeout=60s
sleep 15
no_reservation || fail "placeholder recreated on a cordoned node"
kubectl -n "$NS" delete pod late --wait
kubectl uncordon "$NODE"
wait_for "the placeholder to come back" reserved_cpu 1

echo "== 5. a stopped Machine releases its capacity"
kubectl -n "$NS" patch machine vm --type=merge -p '{"spec":{"powerState":"Stopped"}}'
wait_for "the placeholder to go" no_reservation
hog after "$big"
wait_for "the Pod to be scheduled" scheduled after True

echo "== 6. a stopped Machine does not start on a full node"
kubectl -n "$NS" patch machine vm --type=merge -p '{"spec":{"powerState":"Running"}}'
held_for_cpu() { machine_field .status.restart.message | grep -q 'insufficient CPU'; }
wait_for "the restart to be held for CPU" held_for_cpu
sleep 10
[ "$(machine_field .status.restart.admitted)" != true ] || fail "restart admitted on a full node"
no_reservation || fail "a held Machine was given capacity"
scheduled after True || fail "a workload Pod was removed"
kubectl -n "$NS" delete pod after --wait
admitted() { [ "$(machine_field .status.restart.admitted)" = true ]; }
wait_for "the restart to be admitted once there is room" admitted
wait_for "a Running 1-CPU placeholder" reserved_cpu 1

echo "== 7. a Machine already on a full node is never stopped, only partly reserved"
# Fill the node while the controller is away and the placeholder is gone.
kubectl -n "$KNS" scale deploy/kairon-controller --replicas=0
controller_gone() { nothing_terminating && [ "$(kubectl -n "$KNS" get deploy kairon-controller -o jsonpath='{.status.replicas}')" = "" ]; }
wait_for "the controller to stop" controller_gone
kubectl -n "$KNS" delete pods -l "$SELECTOR" --wait
hog full "$big"
wait_for "the Pod to be scheduled" scheduled full True
kubectl -n "$KNS" scale deploy/kairon-controller --replicas=1
partial() { [ "$(reservations | jq -r '.spec.containers[0].resources.requests.cpu')" = 500m ]; }
wait_for "a placeholder for what is left" partial
[ "$(machine_field .spec.powerState)" = Running ] || fail "Machine power state changed"
scheduled full True || fail "a workload Pod was removed"
kubectl -n "$NS" delete pod full --wait
rest_reserved() { [ "$(reservations | jq -rs '[.[].spec.containers[0].resources.requests.cpu] | sort | join(",")')" = "500m,500m" ]; }
wait_for "the rest to be reserved once room frees up" rest_reserved

kubectl delete namespace "$NS" --wait=false
echo "kind capacity: OK"

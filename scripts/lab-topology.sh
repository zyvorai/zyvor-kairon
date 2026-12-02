#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

# Topology-aware placement drill (experimental feature; see
# docs/guides/machine-topology.md). On --node, it checks:
#
#   nodetopology   kairon-node published a NodeTopology with numaBinding
#   single-numa    a single-numa-node Machine runs with one guest NUMA node
#                  whose memory policy is bind and whose vCPU threads run
#                  only on the allocated CPUs (status.appliedTopology)
#   unsatisfiable  a single-numa-node Machine no NUMA node can hold stays
#                  Pending with reason TopologyUnsatisfiable: more vCPUs
#                  than any NUMA node has (two or more NUMA nodes), or a GPU
#                  the node does not offer (one NUMA node, where the plain
#                  CPU capacity check would refuse first)
#   multi-numa     a restricted Machine larger than one NUMA node spans
#                  two, both bound (needs a host with two NUMA nodes)
#   gpu-nic        a GPU and a NIC under one PCIe root, samePcieRoot
#                  (needs both allowlisted in KAIRON_VFIO_ALLOWLIST)
#   sriov          an SR-IOV VF on the Machine's NUMA node (needs an
#                  allowlisted VF)
#   nic-same-numa  the VF's NUMA node is the node the Machine's CPUs and
#                  memory were placed on, and FluxVM reports the VF applied
#                  (needs an allowlisted VF with a known NUMA node)
#   cross-numa-refused
#                  a single-numa-node Machine whose VF is on a NUMA node
#                  that cannot hold its CPUs stays Pending with
#                  TopologyUnsatisfiable (needs two NUMA nodes and a VF whose
#                  node is the only one with a VF that could hold it)
#   hugepage-1g    a Machine on 1Gi hugepages is given them (allocation, and
#                  the node's free 1Gi pages drop by that many), and one
#                  asking for more than the node has free stays Pending
#                  rather than falling back (needs free 1Gi pages)
#   no-double-allocation
#                  with all allocatable VFs taken by one Machine, a second
#                  one stays Pending; once the first is deleted the second
#                  runs (needs 1 to 8 allocatable VFs)
#
# and prints COMPATIBILITY.md rows. Cases the node's hardware cannot run
# are reported "not run" with the reason.
#
# Usage:
#   lab-topology.sh --node=NAME --image=PATH [--namespace=ns] [--timeout=600]
#
# Needs KAIRON_KUBE_* (lib/lab.sh). The node needs the
# kairon.zyvor.dev/pinnable-cpus label (or discovery) and a FluxVM that
# reports host.topology. The Machines it creates are deleted on exit.
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib/lab.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lab.sh"

NAMESPACE="${KAIRON_HW_NAMESPACE:-default}"
NODE=""; IMAGE=""; TIMEOUT=600
for arg in "$@"; do
  case "$arg" in
    --namespace=*) NAMESPACE="${arg#*=}" ;;
    --node=*) NODE="${arg#*=}" ;;
    --image=*) IMAGE="${arg#*=}" ;;
    --timeout=*) TIMEOUT="${arg#*=}" ;;
    *) echo "unknown flag $arg" >&2; exit 1 ;;
  esac
done
[[ -n "$NODE" && -n "$IMAGE" ]] || { echo "usage: $0 --node=NAME --image=PATH" >&2; exit 1; }

STAMP="$(date -u +%m%d%H%M%S)"
CREATED=()
declare -A RESULT NOTE
result() { RESULT[$1]="$2"; NOTE[$1]="$3"; lab_log "$1: $2 -- $3"; }

cleanup() {
  local m
  for m in "${CREATED[@]}"; do kube_curl DELETE "$(machine_path "$NAMESPACE" "$m")" >/dev/null 2>&1 || true; done
}
trap cleanup EXIT

topology() { kube_curl GET "$LAB_API/nodetopologies/$NODE"; }

# create_machine NAME CPU MEMORY POLICY [DEVICES_JSON [EXTRA_JSON]]
# EXTRA_JSON is merged into spec.resources and spec.topology, for example
# {"resources":{"hugepages":true},"topology":{"hugepageSize":"1Gi"}}.
create_machine() {
  local body devices="${5:-}" extra="${6:-}"
  [[ -n "$devices" ]] || devices='[]'
  [[ -n "$extra" ]] || extra='{}'
  body="$(python3 - "$1" "$2" "$3" "$4" "$NODE" "$IMAGE" "$devices" "$extra" <<'EOF'
import json, sys
name, cpu, mem, policy, node, image, devices, extra = sys.argv[1:9]
spec = {
    "image": {"path": image},
    "resources": {"cpu": cpu, "memory": mem, "cpuPinning": True},
    "topology": {"policy": policy},
    "runtime": {"backend": "qemu"},
    "placement": {"nodeSelector": {"kubernetes.io/hostname": node}},
    "powerState": "Running",
}
if json.loads(devices):
    spec["devices"] = json.loads(devices)
for key, val in json.loads(extra).items():
    spec.setdefault(key, {}).update(val)
print(json.dumps({"apiVersion": "kairon.zyvor.dev/v1", "kind": "Machine",
                  "metadata": {"name": name, "labels": {"kairon.zyvor.dev/lab": "topology"}}, "spec": spec}))
EOF
)"
  kube_curl POST "$LAB_API/namespaces/$NAMESPACE/machines" "$body" >/dev/null
  CREATED+=("$1")
}

applied() { machine_field "$NAMESPACE" "$1" 'json.dumps((o.get("status") or {}).get("appliedTopology") or {})'; }
has_applied() { [[ "$(machine_field "$NAMESPACE" "$1" 'len(((o.get("status") or {}).get("appliedTopology") or {}).get("numaNodes") or [])' 2>/dev/null)" -gt 0 ]]; }
scheduled_reason() {
  machine_field "$NAMESPACE" "$1" 'next(((c.get("reason") or "") for c in ((o.get("status") or {}).get("conditions") or []) if c.get("type") == "Scheduled"), "")'
}
is_unsatisfiable() { [[ "$(scheduled_reason "$1" 2>/dev/null)" == TopologyUnsatisfiable ]]; }

# check_bound MACHINE WANT_NODES -- appliedTopology has WANT_NODES guest
# nodes, each policy bind, each vCPU thread confined to its allocated CPUs.
check_bound() {
  local m="$1" want="$2" alloc got
  alloc="$(machine_field "$NAMESPACE" "$m" 'json.dumps((o.get("spec") or {}).get("topologyAllocation") or {})')"
  got="$(applied "$m")"
  python3 - "$alloc" "$got" "$want" <<'EOF'
import json, sys
alloc, got, want = json.loads(sys.argv[1]), json.loads(sys.argv[2]), int(sys.argv[3])
a, g = alloc.get("numaNodes") or [], got.get("numaNodes") or []
if len(a) != want or len(g) != want:
    sys.exit(f"want {want} NUMA nodes, allocated {len(a)}, applied {len(g)}")
for i, (x, y) in enumerate(zip(a, g)):
    if y.get("policy") != "bind":
        sys.exit(f"guest node {i} memory policy {y.get('policy')!r}")
    if y.get("hostNode") != x.get("id") or y.get("hostCpus") != x.get("cpus"):
        sys.exit(f"guest node {i}: applied host node {y.get('hostNode')} cpus {y.get('hostCpus')}, allocated {x.get('id')} cpus {x.get('cpus')}")
if got.get("message"):
    sys.exit(got["message"])
print("; ".join(f"guest{i} -> numa{y['hostNode']} cpus {y['hostCpus']} {y['memoryMiB']}MiB bind" for i, y in enumerate(g)))
EOF
}

machine_gone() { local rc=0; kube_exists "$(machine_path "$NAMESPACE" "$1")" || rc=$?; [[ $rc == 1 ]]; }
delete_machine() {
  kube_curl DELETE "$(machine_path "$NAMESPACE" "$1")" >/dev/null 2>&1 || true
  wait_until 300 "$1 deleted" machine_gone "$1" || true
}

# run_bound CASE NAME CPU MEMORY POLICY WANT_NODES [DEVICES_JSON]
run_bound() {
  local case="$1" name="$2" out
  create_machine "$name" "$3" "$4" "$5" "${7:-[]}"
  if ! wait_until "$TIMEOUT" "$name Running" machine_healthy "$NAMESPACE" "$name"; then
    result "$case" fail "$name never became healthy: $(machine_field "$NAMESPACE" "$name" '(o.get("status") or {}).get("message") or ""' 2>/dev/null)"
  else
    wait_until 120 "$name appliedTopology" has_applied "$name" || true
    if out="$(check_bound "$name" "$6" 2>&1)"; then
      result "$case" pass "$out"
    else
      result "$case" fail "$out"
    fi
  fi
  delete_machine "$name"
}

NT="$(topology 2>/dev/null || true)"
if [[ -z "$NT" ]]; then
  result nodetopology fail "no NodeTopology $NODE (kairon-node not publishing, or FluxVM without host.topology)"
else
  binding="$(json_eval '(o.get("status") or {}).get("numaBinding") or False' <<<"$NT")"
  numa="$(json_eval 'len((o.get("status") or {}).get("numaNodes") or [])' <<<"$NT")"
  devs="$(json_eval 'len((o.get("status") or {}).get("devices") or [])' <<<"$NT")"
  if [[ "$binding" == True && "$numa" -ge 1 ]]; then
    result nodetopology pass "$numa NUMA node(s), $devs PCI device(s), numaBinding true"
  else
    result nodetopology fail "numaBinding $binding, $numa NUMA node(s)"
  fi
fi

if [[ "${RESULT[nodetopology]}" == pass ]]; then
  # Largest number of pinnable CPUs on one NUMA node.
  pinnable="$(kube_curl GET "api/v1/nodes/$NODE" | json_eval '(o["metadata"].get("labels") or {}).get("kairon.zyvor.dev/pinnable-cpus") or ""')"
  read -r max_numa_cpus numa_nodes <<<"$(python3 - "$NT" "$pinnable" <<'EOF'
import json, sys
def cpus(s):
    out = set()
    for part in s.replace("_", ",").split(","):
        if not part:
            continue
        lo, _, hi = part.partition("-")
        out.update(range(int(lo), int(hi or lo) + 1))
    return out
nt, pin = json.loads(sys.argv[1]), cpus(sys.argv[2])
per = [len(cpus(n["cpus"]) & pin) for n in nt["status"].get("numaNodes") or []]
print(max(per or [0]), len(per))
EOF
)"
  lab_log "node $NODE: $numa_nodes NUMA node(s), at most $max_numa_cpus pinnable CPUs on one"

  if (( max_numa_cpus >= 2 )); then
    run_bound single-numa "topo-lab-single-$STAMP" 2 1Gi single-numa-node 1
  else
    result single-numa fail "fewer than 2 pinnable CPUs on any NUMA node (label kairon.zyvor.dev/pinnable-cpus: '${pinnable}')"
  fi

  big="topo-lab-unsat-$STAMP"
  if (( numa_nodes >= 2 )); then
    what="$((max_numa_cpus + 1)) vCPUs"
    create_machine "$big" "$((max_numa_cpus + 1))" 1Gi single-numa-node
  else
    what="2 vCPUs and an NVIDIA GPU"
    create_machine "$big" 2 1Gi single-numa-node '[{"name":"gpu","class":"gpu","vendor":"nvidia"}]'
  fi
  if wait_until 120 "$big TopologyUnsatisfiable" is_unsatisfiable "$big"; then
    msg="$(machine_field "$NAMESPACE" "$big" '(o.get("status") or {}).get("message") or ""')"
    phase="$(machine_phase "$NAMESPACE" "$big")"
    if [[ "$phase" == Pending && -z "$(machine_node "$NAMESPACE" "$big")" ]]; then
      result unsatisfiable pass "$what: Pending, $msg"
    else
      result unsatisfiable fail "reason TopologyUnsatisfiable but phase $phase, node $(machine_node "$NAMESPACE" "$big")"
    fi
  else
    result unsatisfiable fail "Scheduled reason $(scheduled_reason "$big" 2>/dev/null || echo '?'): $(machine_field "$NAMESPACE" "$big" '(o.get("status") or {}).get("message") or ""' 2>/dev/null)"
  fi
  delete_machine "$big"

  if (( numa_nodes >= 2 )); then
    run_bound multi-numa "topo-lab-multi-$STAMP" "$((max_numa_cpus + 2))" 2Gi restricted 2
  else
    result multi-numa "not run" "host has $numa_nodes NUMA node"
  fi

  pair="$(python3 - "$NT" <<'EOF'
import json, sys
devs = json.loads(sys.argv[1])["status"].get("devices") or []
ok = lambda d: d.get("allocatable") and not d.get("allocated")
gpus = {d["pcieRoot"] for d in devs if d["class"] == "gpu" and ok(d) and not d.get("physfn")}
nics = {d["pcieRoot"] for d in devs if d["class"] == "nic" and ok(d)}
print("yes" if gpus & nics else "")
EOF
)"
  if [[ -n "$pair" ]]; then
    run_bound gpu-nic "topo-lab-gpunic-$STAMP" 2 2Gi single-numa-node 1 \
      '[{"name":"gpu","class":"gpu","alignment":["samePcieRoot"]},{"name":"nic","class":"nic","alignment":["samePcieRoot"]}]'
  else
    result gpu-nic "not run" "no allocatable GPU and NIC under one PCIe root"
  fi

  vf="$(json_eval 'next((d["bdf"] for d in (o.get("status") or {}).get("devices") or [] if d.get("physfn") and d.get("allocatable") and not d.get("allocated")), "")' <<<"$NT")"
  if [[ -n "$vf" ]]; then
    run_bound sriov "topo-lab-sriov-$STAMP" 2 2Gi single-numa-node 1 '[{"name":"vf","class":"nic","virtualFunction":true,"alignment":["sameNuma"]}]'
  else
    result sriov "not run" "no allocatable SR-IOV VF"
  fi

  # --- cases added for telecom qualification (docs/telecom-qualification.md, phase 1) ---

  # pending_refused NAME -- the scheduler refused: Pending, no node, and a
  # Scheduled condition with a reason.
  pending_refused() {
    [[ "$(machine_phase "$NAMESPACE" "$1" 2>/dev/null)" == Pending && -z "$(machine_node "$NAMESPACE" "$1" 2>/dev/null)" && -n "$(scheduled_reason "$1" 2>/dev/null)" ]]
  }
  VF_DEV='[{"name":"vf","class":"nic","virtualFunction":true,"alignment":["sameNuma"]}]'

  # nic-same-numa: the VF, the CPUs and the memory share one NUMA node.
  read -r vf_bdf _ <<<"$(python3 - "$NT" <<'EOF'
import json, sys
for d in json.loads(sys.argv[1])["status"].get("devices") or []:
    if d.get("physfn") and d.get("allocatable") and not d.get("allocated") and d.get("numaNode") is not None:
        print(d["bdf"], d["numaNode"]); break
EOF
)"
  if [[ -z "${vf_bdf:-}" ]]; then
    result nic-same-numa "not run" "no allocatable SR-IOV VF with a known NUMA node"
  elif (( max_numa_cpus < 2 )); then
    result nic-same-numa "not run" "fewer than 2 pinnable CPUs on any NUMA node"
  else
    nn="topo-lab-nicnuma-$STAMP"
    create_machine "$nn" 2 2Gi single-numa-node "$VF_DEV"
    if ! wait_until "$TIMEOUT" "$nn Running" machine_healthy "$NAMESPACE" "$nn"; then
      result nic-same-numa fail "$nn never became healthy: $(machine_field "$NAMESPACE" "$nn" '(o.get("status") or {}).get("message") or ""' 2>/dev/null)"
    else
      wait_until 120 "$nn appliedTopology" has_applied "$nn" || true
      alloc="$(machine_field "$NAMESPACE" "$nn" 'json.dumps((o.get("spec") or {}).get("topologyAllocation") or {})')"
      if out="$(python3 - "$alloc" "$(applied "$nn")" <<'EOF' 2>&1
import json, sys
alloc, got = json.loads(sys.argv[1]), json.loads(sys.argv[2])
nodes, devs = alloc.get("numaNodes") or [], alloc.get("devices") or []
if len(nodes) != 1 or len(devs) != 1:
    sys.exit(f"want 1 NUMA node and 1 device, allocated {len(nodes)} and {len(devs)}")
node, dev = nodes[0]["id"], devs[0]
if dev.get("numaNode") != node:
    sys.exit(f"VF {dev['bdf']} is on NUMA node {dev.get('numaNode')}, CPUs and memory on node {node}")
if dev["bdf"] not in (got.get("devices") or []):
    sys.exit(f"FluxVM did not report VF {dev['bdf']} applied (applied devices {got.get('devices')})")
applied = [n.get("hostNode") for n in got.get("numaNodes") or []]
if applied != [node]:
    sys.exit(f"applied host NUMA nodes {applied}, allocated {node}")
print(f"VF {dev['bdf']}, CPUs {nodes[0]['cpus']} and {nodes[0]['memoryMiB']}MiB all on numa{node}")
EOF
)"; then
        result nic-same-numa pass "$out"
      else
        result nic-same-numa fail "$out"
      fi
    fi
    delete_machine "$nn"
  fi

  # cross-numa-refused: ask for one more CPU than the VF's NUMA node can give,
  # when no other NUMA node with a VF could hold it.
  read -r x_cpus x_numa x_bdf <<<"$(python3 - "$NT" "$pinnable" <<'EOF'
import json, sys
def cpus(s):
    out = set()
    for part in s.replace("_", ",").split(","):
        if part:
            lo, _, hi = part.partition("-")
            out.update(range(int(lo), int(hi or lo) + 1))
    return out
nt, pin = json.loads(sys.argv[1])["status"], cpus(sys.argv[2])
free = {n["id"]: len(cpus(n["cpus"]) & pin) for n in nt.get("numaNodes") or []}
vfs = [d for d in nt.get("devices") or [] if d.get("physfn") and d.get("allocatable") and not d.get("allocated") and d.get("numaNode") is not None]
for d in vfs:
    n, want = d["numaNode"], free.get(d["numaNode"], 0) + 1
    if not any(o["numaNode"] != n and free.get(o["numaNode"], 0) >= want for o in vfs):
        print(want, n, d["bdf"]); break
EOF
)"
  if (( numa_nodes < 2 )); then
    result cross-numa-refused "not run" "host has $numa_nodes NUMA node"
  elif [[ -z "${x_bdf:-}" ]]; then
    result cross-numa-refused "not run" "no allocatable VF on a NUMA node whose CPUs another VF-holding node could not cover"
  else
    xn="topo-lab-xnuma-$STAMP"
    create_machine "$xn" "$x_cpus" 2Gi single-numa-node "$VF_DEV"
    if wait_until 120 "$xn TopologyUnsatisfiable" is_unsatisfiable "$xn" && pending_refused "$xn"; then
      result cross-numa-refused pass "$x_cpus vCPUs with VF $x_bdf on numa$x_numa: Pending, $(machine_field "$NAMESPACE" "$xn" '(o.get("status") or {}).get("message") or ""')"
    else
      result cross-numa-refused fail "phase $(machine_phase "$NAMESPACE" "$xn" 2>/dev/null), node '$(machine_node "$NAMESPACE" "$xn" 2>/dev/null)', Scheduled reason '$(scheduled_reason "$xn" 2>/dev/null)'"
    fi
    delete_machine "$xn"
  fi

  # hugepage-1g: 1Gi pages are allocated and used, and a request for more than
  # the node has free is refused, not served from ordinary memory.
  hp_free() { # NODE_ID -> free 1Gi pages on that NUMA node
    topology | python3 -c '
import json, sys
nid = int(sys.argv[1])
for n in json.load(sys.stdin)["status"].get("numaNodes") or []:
    if n["id"] == nid:
        print(sum(h["free"] for h in n.get("hugepages") or [] if h["size"] == "1Gi"))
        break
else:
    print(0)' "$1"
  }
  read -r hp_node hp_before <<<"$(python3 - "$NT" <<'EOF'
import json, sys
best = None
for n in json.loads(sys.argv[1])["status"].get("numaNodes") or []:
    free = sum(h["free"] for h in n.get("hugepages") or [] if h["size"] == "1Gi")
    if best is None or free > best[1]:
        best = (n["id"], free)
if best:
    print(*best)
EOF
)"
  HP_EXTRA='{"resources":{"hugepages":true},"topology":{"hugepageSize":"1Gi"}}'
  if [[ -z "${hp_node:-}" ]] || (( hp_before < 2 )); then
    result hugepage-1g "not run" "fewer than 2 free 1Gi hugepages on any NUMA node (reserve them at boot: hugepagesz=1G hugepages=N)"
  elif (( max_numa_cpus < 2 )); then
    result hugepage-1g "not run" "fewer than 2 pinnable CPUs on any NUMA node"
  else
    hn="topo-lab-hp-$STAMP"
    create_machine "$hn" 2 2Gi single-numa-node '[]' "$HP_EXTRA"
    if ! wait_until "$TIMEOUT" "$hn Running" machine_healthy "$NAMESPACE" "$hn"; then
      result hugepage-1g fail "$hn never became healthy: $(machine_field "$NAMESPACE" "$hn" '(o.get("status") or {}).get("message") or ""' 2>/dev/null)"
    else
      alloc_pages="$(machine_field "$NAMESPACE" "$hn" 'sum(n.get("hugepages", 0) for n in ((o.get("spec") or {}).get("topologyAllocation") or {}).get("numaNodes") or [])')"
      used_node="$(machine_field "$NAMESPACE" "$hn" '(((o.get("spec") or {}).get("topologyAllocation") or {}).get("numaNodes") or [{}])[0].get("id", -1)')"
      # Free pages on that NUMA node in the topology taken before the Machine
      # started; the node republishes its pools on an interval, so poll.
      before="$(python3 - "$NT" "$used_node" <<'EOF'
import json, sys
for n in json.loads(sys.argv[1])["status"].get("numaNodes") or []:
    if n["id"] == int(sys.argv[2]):
        print(sum(h["free"] for h in n.get("hugepages") or [] if h["size"] == "1Gi"))
        break
else:
    print(0)
EOF
)"
      host_dropped() { (( $(hp_free "$used_node") <= before - 2 )); }
      if [[ "$alloc_pages" != 2 ]]; then
        result hugepage-1g fail "allocated $alloc_pages 1Gi pages for 2Gi of memory, want 2"
      elif ! wait_until 120 "free 1Gi pages on numa$used_node drop by 2" host_dropped; then
        result hugepage-1g fail "2 pages allocated, but free 1Gi pages on numa$used_node stayed at $(hp_free "$used_node") (was $before): the VM may not be on hugepages"
      else
        delete_machine "$hn"
        # Ask for one page more than is free on every node: must not run.
        most="$(python3 - "$(topology)" <<'EOF'
import json, sys
print(max((sum(h["free"] for h in n.get("hugepages") or [] if h["size"] == "1Gi") for n in json.loads(sys.argv[1])["status"].get("numaNodes") or []), default=0))
EOF
)"
        hb="topo-lab-hpbig-$STAMP"
        create_machine "$hb" 2 "$((most + 1))Gi" single-numa-node '[]' "$HP_EXTRA"
        if wait_until 120 "$hb refused" pending_refused "$hb" && [[ "$(machine_phase "$NAMESPACE" "$hb")" != Running ]]; then
          result hugepage-1g pass "2 x 1Gi pages allocated on numa$used_node and free pages dropped $before -> $(hp_free "$used_node"); $((most + 1))Gi against $most free 1Gi pages: Pending, $(machine_field "$NAMESPACE" "$hb" '(o.get("status") or {}).get("message") or ""')"
        else
          result hugepage-1g fail "a $((most + 1))Gi request with $most 1Gi pages free was not refused: phase $(machine_phase "$NAMESPACE" "$hb" 2>/dev/null), node '$(machine_node "$NAMESPACE" "$hb" 2>/dev/null)'"
        fi
        delete_machine "$hb"
      fi
    fi
    delete_machine "$hn"
  fi

  # no-double-allocation: one Machine takes every allocatable VF; a second one
  # must wait, and run once the first is gone.
  nvf="$(python3 - "$NT" <<'EOF'
import json, sys
print(sum(1 for d in json.loads(sys.argv[1])["status"].get("devices") or [] if d.get("physfn") and d.get("allocatable") and not d.get("allocated")))
EOF
)"
  if (( nvf < 1 )); then
    result no-double-allocation "not run" "no allocatable SR-IOV VF"
  elif (( nvf > 8 )); then
    result no-double-allocation "not run" "$nvf allocatable VFs; narrow --vfio-allowlist to 8 or fewer so one Machine can take them all"
  else
    da="topo-lab-dbla-$STAMP"; db="topo-lab-dblb-$STAMP"
    create_machine "$da" 2 1Gi none "[{\"name\":\"vf\",\"class\":\"nic\",\"virtualFunction\":true,\"count\":$nvf}]"
    if ! wait_until "$TIMEOUT" "$da Running" machine_healthy "$NAMESPACE" "$da"; then
      result no-double-allocation fail "$da (all $nvf VFs) never became healthy: $(machine_field "$NAMESPACE" "$da" '(o.get("status") or {}).get("message") or ""' 2>/dev/null)"
    else
      create_machine "$db" 2 1Gi none '[{"name":"vf","class":"nic","virtualFunction":true}]'
      if ! wait_until 120 "$db refused while $da holds all VFs" pending_refused "$db"; then
        result no-double-allocation fail "$db was not refused with all $nvf VFs in $da: phase $(machine_phase "$NAMESPACE" "$db" 2>/dev/null), node '$(machine_node "$NAMESPACE" "$db" 2>/dev/null)'"
      else
        sleep 20
        if [[ "$(machine_phase "$NAMESPACE" "$db" 2>/dev/null)" == Running ]]; then
          result no-double-allocation fail "$db started while $da still held all VFs"
        else
          delete_machine "$da"
          if wait_until "$TIMEOUT" "$db Running after $da is deleted" machine_healthy "$NAMESPACE" "$db"; then
            result no-double-allocation pass "$nvf VF(s): $da took all, $db stayed Pending ($(machine_field "$NAMESPACE" "$db" '(o.get("status") or {}).get("message") or ""' 2>/dev/null | cut -c1-80)); after deleting $da, $db ran"
          else
            result no-double-allocation fail "$db did not run after $da was deleted: the VF was not released"
          fi
        fi
      fi
    fi
    delete_machine "$db"; delete_machine "$da"
  fi
fi

today="$(date -u +%Y-%m-%d)"
rc=0
echo
for c in nodetopology single-numa unsatisfiable multi-numa gpu-nic sriov nic-same-numa cross-numa-refused hugepage-1g no-double-allocation; do
  r="${RESULT[$c]:-not run}"
  [[ "$r" == fail ]] && rc=1
  echo "| Topology: $c | $r | $today | Node $NODE, ${NOTE[$c]:-earlier step failed} |"
done
exit "$rc"

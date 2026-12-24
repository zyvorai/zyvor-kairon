# Pods and Machines on the same node

A Machine runs under FluxVM, outside any Pod. Both schedulers therefore have
to be told about the other's workloads, or a busy node is filled twice.

## Kairon counts Pods

Placement, migration and evacuation targets, hibernation resume, DRS, fleet
balancing and autoscaling, the dashboard's capacity views and `kaironctl drs
plan` all subtract Pod requests from a node's allocatable CPU and memory,
computed as kube-scheduler does: containers and sidecars, the largest init
step, pod-level requests and Pod overhead. Finished Pods are ignored; a Pod
bound to a node counts even while Pending. This is always on.

If `kairon-controller` cannot list Pods (usually missing RBAC after a manual
upgrade), it places and migrates nothing and says so in the Machine's status.
Running Machines are not touched.

## kube-scheduler counts Machines

For every Machine holding a VM, `kairon-controller` keeps a placeholder Pod in
its own namespace, bound to the Machine's node, requesting the same CPU and
memory:

```sh
kubectl -n kairon-system get pods -l kairon.zyvor.dev/capacity-reservation -o wide
```

The `kairon.zyvor.dev/reservation-for` annotation names the Machine as
`node/kind/namespace/name`.

On by default in the Helm chart (`controller.capacityReservation.enabled`) and
in `deploy/controller.yaml`, because without it the node can be filled twice.
The `-capacity-reservation` flag of the binary defaults to off: it needs the
chart's ConfigMap, PriorityClass and Role. A controller run outside the
cluster from `deploy/rbac.yaml` needs the flag, `KAIRON_CONTROLLER_NAMESPACE`
and the two objects at the end of `deploy/controller.yaml`.

| Situation | Placeholder |
|---|---|
| Running or Paused Machine, agent session | one, on its node |
| Being stopped | kept until the VM is gone |
| Stopped, Halted, Hibernated | removed |
| Migration in flight | one on the source and one on the target |
| Resize | topped up, or replaced by a smaller one |
| Cordoned or drained node | existing ones stay; evicted ones are not recreated until uncordon |

**Priority.** `kairon-machine-reservation` (1000000000) stops ordinary
workloads from preempting a placeholder. Only the `system-*` critical classes
outrank it: if one takes its room, the VM keeps running and the controller
reserves what is left. It is deliberately not a critical class, because
kubelet evicts other Pods to admit a critical one.

**Drain.** `kubectl drain` evicts placeholders like any managed Pod, without
`--force`. That stops no VM. To make drain wait for Machines, use
[drain protection](node-drain.md); its guard Pod requests nothing.

**Other objects.** Placeholders satisfy the `restricted` Pod Security level.
They are charged to the `ResourceQuota` of Kairon's namespace, not the
tenant's (use `MachineQuota` for tenants). A quota or `LimitRange` there that
rejects them leaves kube-scheduler blind: see the controller log and the
node's `CapacityNotReserved` Event. Cluster autoscaler is told not to remove a
node that holds one.

## Hypervisor memory overhead

Each Machine is counted as its guest memory plus `256Mi`
(`controller.machineMemoryOverhead`), in both directions. It is a fixed
estimate, not a measurement. `"0"` counts guest memory only.

With a memory overcommit ratio on the node, a placeholder for an elastic
Machine asks for its memory divided by the ratio, never below its minimum.

## Upgrading a node that is already full

Nothing running is stopped or evicted. kubelet refuses a Pod that does not
fit, so the placeholder asks only for what is left; kube-scheduler then sees
the node as full. The remainder is reserved as Pods finish. New Machines and
migrations to the node are refused until there is room.

## Limits

- A Pod bound between a Machine being scheduled and its placeholder appearing
  (normally seconds) can still overcommit the node.
- Restarting a Stopped Machine, or resizing a running one, is not checked
  against free capacity.
- A hugepages Machine is charged ordinary memory, so it is over-counted, and
  its hugepages are not reserved toward kube-scheduler.
- FluxVM's own processes, sandboxes and warm pools outside Pods are not
  counted; give them `system-reserved` on the kubelet.
- No CPU overcommit: a vCPU is one CPU.
- The controller lists all Pods each reconcile pass.

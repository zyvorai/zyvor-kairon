# Draining a node with Machines on it

`kubectl drain` only sees Pods. A Machine is not a Pod, so by default a drain
succeeds while VMs are still running on the node, and the reboot or
replacement that follows kills them. **Drain protection** makes the drain wait.

Experimental and **off by default**. Tested against a fake API server only: it
has not been run against a real cluster or a real `kubectl drain`.

The [capacity placeholder Pods](node-capacity.md) are not the guard: drain
evicts them and no VM stops.

## Enable it

```sh
helm upgrade kairon charts/kairon -n kairon-system --reuse-values \
  --set controller.drainProtection.enabled=true
kubectl annotate machine web-1 kairon.zyvor.dev/eviction-strategy=block
```

Enabling it changes nothing until a Machine has a strategy, either its own or
`controller.drainProtection.defaultStrategy`.

## Eviction strategy

Set `kairon.zyvor.dev/eviction-strategy` on a Machine, as an annotation or a
label. The annotation wins. A MachineSet template carries labels only, so use
the label there.

| Value | Drain | When the node is cordoned |
|---|---|---|
| `none` (default) | Not held. | Nothing, as before. |
| `block` | Waits. | Nothing. You stop or move the Machine. |
| `cold` | Waits. | Cold migration to another node. The guest goes down for the move. |
| `live` | Waits. | Live migration. Never falls back to cold: a Machine that cannot live-migrate holds the drain. |

An unknown value counts as `block`. Live migration is experimental (see
[`COMPATIBILITY.md`](../COMPATIBILITY.md)); do not make it the default.
Cold migration has its own requirements on storage and nodes; check that
`kaironctl migrate` works for a Machine before relying on it during an upgrade.

Migration starts on **cordon**, not only on drain: Kubernetes gives no signal
that distinguishes them until the eviction is refused. `kubectl uncordon` stops
new migrations; ones already created carry on.

## How it works

For each node holding a protected Machine, kairon-controller creates in the
release namespace a guard Pod bound to that node and a PodDisruptionBudget with
`minAvailable: 1`. The API server refuses to evict the Pod, so `kubectl drain`
retries. Once no protected Machine is left there (migrated, stopped,
hibernated, deleted or fenced), the controller deletes both and the drain
finishes. `--ignore-daemonsets` does not skip the guard, `--force` is not
needed for it, and `--force` does not get past it. FluxVM and `kairon-node`
(a DaemonSet) keep running throughout.

A Machine counts as on a node while its desired power state is Running or
Paused, or it has not yet reached Stopped or Hibernated, and at both ends of a
migration in flight.

See what is holding a node:

```sh
kubectl get pods -n kairon-system -l kairon.zyvor.dev/drain-guard \
  -o custom-columns='NODE:.metadata.annotations.kairon\.zyvor\.dev/drain-node,STATUS:.metadata.annotations.kairon\.zyvor\.dev/drain-status'
kubectl get events --field-selector reason=DrainWaiting
```

`MachineDisruptionBudget`s are honored, and at most
`controller.drainProtection.maxParallel` (2) drain migrations run per node. A
failed migration is retried after `minRetryInterval` (2m).

## Escape hatches

A protected Machine that cannot move holds the drain, and with it any node or
cluster upgrade, until you act. From gentlest to bluntest:

```sh
# Stop the Machine, or drop its protection.
kubectl patch machine web-1 --type merge -p '{"spec":{"powerState":"Stopped"}}'
kubectl annotate machine web-1 kairon.zyvor.dev/eviction-strategy=none --overwrite

# Release one node, whatever its Machines ask for.
kubectl annotate node worker-2 kairon.zyvor.dev/drain-protection=disabled

# kairon-controller is down: delete the budgets, or bypass budgets entirely
# (this also skips every other PodDisruptionBudget on the node).
kubectl delete pdb -n kairon-system -l kairon.zyvor.dev/drain-guard
kubectl drain worker-2 --ignore-daemonsets --disable-eviction
```

The last two leave the Machines running on a node you are about to take away.
While the controller is up it recreates a deleted budget, so use the node
annotation then. Disabling the feature (`drainProtection.enabled=false`) or
`helm uninstall` removes every guard: they are owned by the
`kairon-drain-guard` ConfigMap, so Kubernetes garbage-collects them.

## When kairon-controller is down

Guards that exist stay, and the API server keeps refusing evictions, so
drains of those nodes wait: protection fails closed. Nothing migrates, and a
guard is not removed after you stop its Machines; delete the budgets as above.
A Machine that started while the controller was down has no guard.

## Cluster upgrades and single-node clusters

- A single-node cluster has nowhere to migrate to. `cold` and `live` then
  behave like `block`: stop the Machines before draining.
- Managed upgrades differ. Some wait for budgets indefinitely; some force the
  eviction after a timeout, which kills the Machines. Check your provider's.
- The chart's own `kairon-controller` PodDisruptionBudget
  (`controller.podDisruptionBudget.enabled`, on by default,
  `maxUnavailable: 0`) already blocks draining the node the controller runs on,
  with or without drain protection. To drain that node, move the controller
  first (`kubectl rollout restart` after cordoning) and delete or disable that
  budget, or the drain waits on it. While the controller is not running,
  nothing migrates.

## Limits

- Protection starts when the controller sees the Machine on its node, up to one
  reconcile interval (5s) after scheduling.
- The API server does not apply budgets to a Pending Pod. If the guard image
  cannot be pulled the node is **not** protected; the guard status says so
  after a minute. Mirror `controller.drainProtection.image` for air-gapped
  clusters.
- A ResourceQuota or admission policy that rejects the guard Pod (for example
  its `system-node-critical` priority class) leaves the node unprotected, with
  a `DrainUnprotected` Event.
- Only eviction is stopped. Deleting the Node, `--disable-eviction`, a
  forced delete or powering the host off bypasses it.
- A dead node's guard is not Ready, so it cannot be evicted either. Fence or
  delete the node ([machine-fencing.md](machine-fencing.md)).
- [Node maintenance](node-maintenance-drs.md) moves Machines by its own rules,
  including `block` ones: entering maintenance is an explicit request. So do
  DRS and memory-pressure evacuation. With cordon evacuation also on, it leaves
  Machines that have a strategy other than `none` to drain protection.
- With the feature on, the controller may create Pods in the release
  namespace.

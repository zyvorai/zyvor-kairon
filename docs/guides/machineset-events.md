# MachineSet events

The MachineSet controller emits Kubernetes events when the desired replica
count changes and when a MachineSet is paused or resumed.

- `ScaledUp` when the desired count increases
- `ScaledDown` when the desired count decreases, including to zero

Each change is announced once, when `spec.replicas` differs from
`status.desiredReplicas`, even while a rollout or a disruption budget keeps
the observed count behind. Creating a MachineSet records neither event. The
field needs the current MachineSet CRD; apply the CRDs when upgrading.

- `Paused` when `spec.paused` becomes `true`, including on a MachineSet created paused
- `Resumed` when it becomes `false` again

Each is announced once, after `status.paused` records the change.

Events appear in `kubectl describe machineset NAME` under Events. They are observational and do not change rollout behavior.

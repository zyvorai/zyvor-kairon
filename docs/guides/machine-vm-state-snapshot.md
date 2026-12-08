# VM-state snapshot and restore (hibernate/checkpoint)

How to checkpoint a running Machine's full hypervisor state -- RAM, CPU,
and device state -- and restore it later, in place. Use the dashboard (a
Machine's **Backups** tab), `kaironctl guest vm-snapshot` / `vm-restore`, or
the HTTP API. All three need the console relay (`console.enabled`) and an
administrator.

## What this is, and what it isn't

This is **not** [`MachineSnapshot`](machine-snapshot-restore.md) --
that one is Kairon's CSI-backed, disk-**content**-only snapshot (a
point-in-time copy of the backing disk file, restored into a brand-new
PVC/Machine). This feature is a full **hypervisor-level checkpoint** of a
Machine's *running* state via FluxVM's own real QEMU `savevm` (or a Cloud
Hypervisor snapshot directory) -- everything CSI's snapshot can't capture:
RAM contents, CPU register state, and device state, restored back into the
*same* Machine, in place.

The REST endpoints are admin-gated (the same posture as
[guest exec](machine-guest-exec.md) and
[guest file access](machine-guest-agent-files.md) -- this is at least as
disruptive as either):

- **`POST /api/v1/machines/{ns}/{name}/vm-snapshot`** (body:
  `{"tag": "before-upgrade"}`) -- saves a checkpoint tagged `tag`. The
  Machine must be `Running` or `Paused`; it keeps running (or stays
  paused) throughout -- this never stops or restarts anything by itself.
- **`POST /api/v1/machines/{ns}/{name}/vm-restore-snapshot`** (body:
  `{"tag": "before-upgrade"}`) -- restores the Machine to exactly that
  checkpoint. **This always stops the Machine and starts it back up from
  the snapshot**, whatever state it was in going in -- FluxVM's own
  `start-from-snapshot` silently ignores the tag entirely on an
  already-running VM, so Kairon orchestrates a real stop, then
  start-from-snapshot, itself. Expect a genuine (brief) interruption, not
  a live in-place swap.

- **`GET /api/v1/machines/{ns}/{name}/vm-snapshots`** -- lists the saved
  tags: `{"snapshots":[{"tag":"before-upgrade","created_at":"2026-12-07T10:00:00Z","size_bytes":1048576,"has_memory":true}]}`
  (`created_at` and `has_memory` may be absent; `size_bytes` is the saved
  VM-state size, 0 for a disk-only snapshot). Admin-gated.
- **`DELETE /api/v1/machines/{ns}/{name}/vm-snapshots/{tag}`** -- drops one
  tag (`{"status":"ok"}`). Admin-gated. Does not touch the running VM.

The CLI wraps all four:

```bash
kaironctl guest vm-snapshot MACHINE TAG
kaironctl guest vm-restore MACHINE TAG
kaironctl guest vm-snapshots MACHINE
kaironctl guest vm-snapshot-delete MACHINE TAG
```

Under the hood: `browser/API client -> kairon-ui -> kairon-node
(internal/consoleproxy) -> FluxVM's own POST /v1/vms/{id}/snapshot`,
`/start-from-snapshot`, and `/stop`. No new `spec` field -- eligibility is
based on the Machine's current `status.phase`/`status.runtimeID`, not
anything declared up front.

## While a restore runs

Between the stop and the start-from-snapshot the runtime is stopped although
`spec.powerState` is `Running`. kairon-node must not start it then:

- kairon-ui sets the `kairon.zyvor.dev/runtime-hold` annotation on the Machine
  before the restore and removes it when the node answers. If the answer never
  arrives, the annotation expires by itself (about 8 minutes).
- The restore and the reconcile loop in kairon-node also exclude each other.

Until then the dashboard shows the Machine as `Restoring`, and saving,
restoring or deleting its checkpoints answers `409`. A power-state change or
restart request is applied afterwards; deleting the Machine is not held back by
the annotation. Both kairon-ui and kairon-node need this version.

FluxVM's own temporary snapshots (`fluxvm-before-restore-*`) are not listed, and
that prefix cannot be used for a checkpoint.

### Other tools that stop and start a Machine's VM

A tool that calls FluxVM's `stop` and `start` (or `start-from-snapshot`) itself
must set the annotation first, and remove it when done:

```
kairon.zyvor.dev/runtime-hold: {"operation":"restore","id":"<unique>","expiresAt":"2026-01-01T12:05:00Z"}
```

`expiresAt` is RFC 3339 and at most 15 minutes ahead (a later one is ignored);
renew it for a longer operation. kairon-node also does not start a VM while a
`MachineBackupRestore` is writing its disks.

## Real limits today (first cut)

- **Firecracker doesn't support this at all.** FluxVM's own clear error
  ("snapshot not supported for backend Firecracker") surfaces unmodified;
  Kairon doesn't pre-check `spec.runtime.backend` before asking.
- **In the dashboard**, a Machine's **Backups** tab saves, lists, restores and
  deletes checkpoints (administrators, with the console relay enabled).
- **Restoring genuinely stops the Machine first**, even if it's currently
  `Running` -- there is no live, zero-interruption path back to a
  checkpoint. If the restore's own `start-from-snapshot` step fails after
  the stop already succeeded, the Machine is left FluxVM-stopped with its
  disk/record intact (not deleted) -- Kairon's own reconcile loop notices
  the mismatch against `spec.powerState` on its next tick and starts the
  Machine back up from its plain last-known-good disk state (**not** a
  second automatic restore attempt) as a safety net. Retry the restore
  call yourself if you actually wanted the snapshot back.
- **No admission-time guard against snapshotting/restoring mid-migration**
  -- the same posture [pause/resume](machine-pause-resume.md) documents
  for the same reason: `spec.powerState`-driven operations and
  `MachineMigration` are reconciled independently.

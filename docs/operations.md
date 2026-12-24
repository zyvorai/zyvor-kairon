---
title: Everyday operations
description: Power, delete, scale, checkpoint, export and check Machines.
---

# Everyday operations

The tasks you repeat, with the command and the dashboard control for each. Which of them have been run on a
live node is listed in [Status](STATUS.md#tested-live); the rest are covered by unit tests or older runs.

> This page follows `main`. The latest release is v0.10.14; what changed since is under **Unreleased** in the
> [release notes](https://github.com/zyvorai/zyvor-kairon/blob/main/RELEASE_NOTES.md) and needs a build from `main`, including **Deleting…**, `Restoring`, the Machine page tabs, checkpoint listing and `node.usageRefreshInterval`.

Commands marked **dashboard API** go through `kairon-ui`: set `KAIRON_UI_URL` and, when it authenticates,
`KAIRON_UI_TOKEN`.

## Look

```bash
kaironctl get machines
kaironctl describe machine web
kaironctl top machines
kaironctl events -n default --warnings
```

CPU and memory usage comes from `status.resourceUsage`, refreshed every `node.usageRefreshInterval`
(default 1 minute) and hidden when older than 3 minutes or the Machine is halted or hibernated. The memory
figure is the VM's host footprint, not usage inside the guest
([resource usage](guides/machine-resource-limits.md#watching-live-usage-statusresourceusage)).

## Power

| Action | Command | Guest RAM | Disk without `spec.volumes` |
|---|---|---|---|
| Start or resume | `kaironctl start web` | | |
| Pause | `kaironctl pause web`, then `kaironctl resume web` | kept | kept |
| Halt (power off) | `kaironctl halt web` | lost | kept |
| Stop | `kaironctl stop web` | lost | kept (discarded with `spec.image.onStop: Discard`) |
| Power-cycle | `kaironctl restart web` | lost | kept |

A disk booted from `spec.image` stays on its node until the Machine is deleted ([details](guides/machine-halt.md#the-disk-across-stop)).

`halt` and `stop` cut power at once unless you give `--grace-period N` and the Machine has a guest agent.

The dashboard shows `Starting…`, `Stopping…` and so on and disables the power buttons until the node reports
the new phase. **Power actions can take tens of seconds** ([known issue](troubleshooting.md#known-issues)).

More: [halt](guides/machine-halt.md), [pause and resume](guides/machine-pause-resume.md),
[hibernate](guides/machine-hibernate.md) (experimental).

## Delete

```bash
kaironctl delete machine web
kaironctl wait web --for delete
```

Deleting removes the VM runtime and, for a Machine without `spec.volumes`, its disk. Disks on
PersistentVolumeClaims are kept. A delete finishes when the node has cleaned up, which can take minutes;
until then the dashboard shows **Deleting…** and disables the other actions.

## Groups of Machines

```bash
kubectl apply -f examples/machineset.yaml
kaironctl machineset status web
kaironctl scale machineset web --replicas 5
kaironctl delete machineset web        # also deletes every Machine it created
```

In the dashboard, **Compute > Machine sets** scales, pauses and deletes. Scaling down asks first. Creating or
editing a MachineSet needs `kubectl` or `kaironctl`. See [MachineSets](guides/machine-sets.md).

## Checkpoints

A VM-state checkpoint saves memory and device state under a tag and rolls the **same** Machine back to it.
It is not an off-node backup. It needs `console.enabled`, an administrator account and a `Running` or
`Paused` Machine; Firecracker does not support it.

- Dashboard: the Machine's page, **Backups** tab: **Save checkpoint**, **Restore**, **Delete**.
- Dashboard API:

```bash
kaironctl guest vm-snapshot web before-upgrade
kaironctl guest vm-snapshots web
kaironctl guest vm-restore web before-upgrade       # stops the VM and starts it from the checkpoint
kaironctl guest vm-snapshot-delete web before-upgrade
```

While a restore runs the Machine shows `Restoring`, other checkpoint actions answer `409`, and a power
change you request is applied afterwards. Details: [VM-state snapshots](guides/machine-vm-state-snapshot.md).

For other kinds of copy, see [CSI snapshots](guides/machine-snapshot-restore.md) and
[backups](guides/machine-backup.md).

## Export a disk

Halt the Machine, then download its boot disk (**dashboard API**):

```bash
kaironctl halt web
kaironctl export machine web --file web.qcow2 --format qcow2
```

On a Helm install the node must be able to read the disks and the console relay must be on:

```bash
kaironctl config set console.enabled=true
kaironctl config set 'node.diskDirs={/var/lib/fluxvm/instances,/var/lib/fluxvm/images}'
```

Converted copies are written to a scratch volume of up to the disk's full size. See the
[export runbook](runbook-vm-export.md) before exporting large disks. The dashboard's **Exports** page offers
the same flow and says why a Machine cannot be exported or will wait.

## Check the installation

```bash
kaironctl doctor                    # read-only checks with a hint per problem
kaironctl selftest                  # boots a CirrOS VM: standard profile
kaironctl diagnose machine web      # ranked likely causes for one Machine
```

In the dashboard: **Operations > Self-test**, and **Diagnose** on a Machine that needs attention.
See [self-test](guides/selftest.md) and [troubleshooting](troubleshooting.md).

## Upgrade, roll back, uninstall

[Upgrade, rollback and node drains](getting-started.md#upgrade-rollback-and-node-drains) and
[Uninstall](getting-started.md#uninstall). Apply the new release's CRDs first: `helm upgrade` does not.

## Next

Moving and protecting Machines: [relocating](guides/relocating-a-machine.md),
[node maintenance](guides/node-maintenance-drs.md) (experimental), [observability](guides/observability.md).

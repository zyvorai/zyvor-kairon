<!-- Copyright 2026 Zyvor · https://zyvor.dev -->
<!-- SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0 -->

# What the dashboard can do, and how it handles failures

Two rules apply throughout. The dashboard offers a button only where
`kairon-ui` already has a route and a Kubernetes permission that carry the
action out; everything else is written out as steps. Nothing is fixed
automatically. The server enforces roles and namespace scoping on every
action, and actions that interrupt a guest or lose data ask first.

## Failed, blocked and unavailable states

| State | What the dashboard offers |
|---|---|
| FluxVM reports a lost QEMU control socket (condition `RuntimeControllable=False`, reason `ControlSocketMissing`) | Power-cycle (confirmed: power is cut) for a Running Machine, Halt then Resume for a Paused one; the host setting that prevents it |
| Any other FluxVM error on a running VM (reason `RuntimeError`) | Diagnose, Power-cycle (confirmed) |
| Node unreachable | Explanation and fencing steps. No button: no node write permission |
| Machine `Error` | The message and Diagnose. kairon-node retries by itself, so there is no retry button |
| Machine `Error` that never got a VM (creation failed) | Also **Delete and recreate…** and **Delete…**. The first opens the New machine form filled in from it and lists what the form cannot carry over; nothing is deleted until confirmed there. Keep the tab open while the old Machine is deleted. Not offered once a VM was recorded; only **Delete…** for MachineSet or pool members, forks and clones |
| Machine or MachineSet being deleted | **Deleting…**, other actions disabled, and a notice when it is gone |
| Machine `Halted` | Resume |
| Hibernated state cannot be resumed (`ResumeBlocked`) | Discard saved memory and boot from disk (type the name) |
| Migrated VM missing (`IncomingRuntimeMissing`) | Explanation and the Migrations page. No button: starting a second copy could corrupt disks |
| Hibernation refused or failed | Cancel hibernation; for a Running VM also cancel and power-cycle, or Halt (confirmed) |
| Automatic restarts exhausted | Allow automatic restarts again |
| Disk, NIC or resource change not applied | Message, Disks and Network tabs (detach or remove) |
| Waiting for placement, quota blocked | Message, Quotas or Nodes, Diagnose |
| Container sandbox setup failed | The message and Diagnose |
| Invalid definition, gateway not ready, forwards pending, storage paths degraded | Explanation only |
| Snapshot Failed | Machine without PVC volumes: save a VM-state checkpoint instead (administrator, console relay, Running or Paused). Otherwise Retry. Delete. CSI steps |
| Snapshot form | Lists the Machines, marks those that cannot be disk-snapshotted, disables Create for them |
| Snapshot schedule error or skipped Machines | Message, Run now |
| Backup Failed | Retry, Retry without requiring freeze (confirmed), Delete. No retry for Atlas or directly targeted S3 backups |
| Backup restore Failed | Restore again (same confirmation as the first time), Delete record |
| Backup restore waiting for a running Machine | Halt (confirmed) |
| Snapshot restore Failed | Try again (fills the form), Delete |
| Export Failed or Expired | Export again, Delete |
| Export waiting for a running Machine | Halt (confirmed) |
| Migration Failed, Blocked, Cancelled | Try again or try cold (opens the checked form). Records cannot be deleted (audit trail). No retry where the message asks for host inspection |
| Migration NeedsRecovery | The existing diagnosis and recovery panel |
| Migration unavailable | What it needs |
| Image store, fleet operations, Atlas, console relay, assistant model not enabled | Full setup steps; the assistant's Ask is disabled |
| Guest agent missing, packet capture unavailable | Which setting or relay is missing |
| Control-plane pod unhealthy | Copyable `kubectl logs` and restart commands |
| Unknown address | "Page not found" |

## Steps that need an administrator

These are shown in the dashboard and deliberately not automated.

| Remedy | Why the dashboard does not do it |
|---|---|
| Install a CSI snapshot driver, set `console.enabled`, `ui.imageStore.enabled`, `fleet.enabled`, `ui.atlas.*`, a model endpoint | It would need permission to change its own deployment and cluster-wide components |
| Set `RuntimeDirectoryPreserve=yes` in `fluxvm.service` | Root on the host |
| Label, cordon, fence or maintain nodes | A wrong fence runs one VM twice |
| Pod logs and restarts | `pods/log` would expose control-plane logs; restart needs `patch` on workloads |
| Create or change quotas | Any operator could raise their own limit |
| Create or change disruption budgets, network policies, security groups, virtual networks | They protect against, or confine, the same operators |
| Create MachineSets and snapshot schedules; change instance types, preferences, migration policies, pools, claims, images | `kairon-ui` has no `create` (or no write) verb on them |

## Coverage: Kairon resources and kaironctl

**UI** = in the dashboard. **New** = added with this page. **Privilege** =
needs a permission or host change (owner decision). **No UI** = possible but
not built (mostly needs a new API route and its own safety design).
**N/A** = a command-line or installer matter.

| Operation | Status |
|---|---|
| Machine create, delete, start, stop, pause, resume, halt, hibernate, priority, fork | UI |
| `restart`, `soft-reboot`, discard hibernation, re-arm health restarts | New |
| Disk and NIC hot-plug; console, text console, exec, files, logs; guest agent tools, guest filesystem freeze/thaw, VM process suspend/thaw; VM-state checkpoints; packet capture; diagnostics | UI (console relay) |
| Migrate, evacuate (cold), cancel, recover | UI |
| MachineSnapshot, MachineSnapshotRestore, MachineExport: create, delete | UI |
| MachineBackup create, restore, delete | UI |
| MachineBackupRestore delete (finished only) | New |
| MachineBackupPolicy suspend, delete | UI |
| MachineBackupPolicy create (selector, interval, S3 target, encryption, daily retention) | New; mode, Object Lock, quiesce and other tiers stay CLI/YAML |
| MachineSet scale, delete | UI |
| MachineSet pause, resume | New |
| MachineSet create, edit, rollback; MachineSnapshotSchedule create, delete | Privilege |
| MachineSnapshotSchedule run now, suspend | UI |
| Fleet resources list, create | UI (needs `fleet.enabled`) |
| Fleet resource delete (administrator) | New |
| Fleet action approval | N/A: needs the approver's own Kubernetes identity |
| Agent sessions, self-test, node templates/catalog/pools/egress check, uploaded images, account passwords | UI |
| Quotas, budgets, instance types, preferences, migration and network policies, security groups, pools, claims | Listed; writes are Privilege |
| MachineImage, accelerator profiles, node topology, MAC networks, protection plans, claims (`claim`) | Privilege (read-only or not granted) |
| Port forwards of an existing user-mode Machine: add, remove (confirmed) | New |
| Edit Machine CPU, memory or other spec; `clone`; stop with `--grace-period`/`--force` | No UI (`patch`/`create` is granted) |
| `cdrom`, `guestfs`, `credentials` (SSH keys, password), `memory-dump`, VM screenshot outside sessions | No UI; credentials and guest filesystem access need an explicit decision |
| `port-forward`, `ssh`, `scp`, `vnc` proxying | N/A in a browser |
| `expose`, `access` | Privilege (Services, RBAC) |
| `maintenance`, `node fence`, `drs` apply | Privilege (node writes) |
| `rehearsal`, `changeplan`, `recovery`, `incident`, `placement`, `audit`, `history`, `objectgraph`, `permitted-devices`, `container`, `mac` operations, `import` | No UI |
| `diagnose` | UI |
| `install`, `upgrade`, `rollback`, `uninstall`, `config`, `preflight`, `doctor`, `sysdump`, `connectivity`, `adm`, `network` installer commands, `completion`, `version`, `mcp`, `wait`, `open`, `new`, `explain` | N/A |

## Coverage: FluxVM API

The dashboard never calls FluxVM directly; it goes through kairon-node's relay
or through Kairon resources. By route group of the FluxVM API:

| FluxVM routes | Status |
|---|---|
| `vms` lifecycle, pause/resume, hibernate, fork, disks, NIC hot-plug, snapshots, freeze/thaw, pressure, cpuset, network status/flows/drops/effective/capture, diagnostics, logs, console, agent files, qga | UI |
| `vms` backup, restore-backup, cbt-backup, cbt-restore, migration | UI through MachineBackup and MachineMigration |
| `vms` restart, stop | UI through the Machine's power state |
| `vms` network forwards | UI through the Machine's `spec.network.forwards` |
| `vms` kill, resources, cpu/memory/share hot-plug, balloon, disk throttle, cdrom eject, network policy/egress | Declared on the Machine (kubectl) or No UI |
| `vms` guest ssh-keys, password, time-sync; screenshot, input, signin | No UI (credential and guest control) |
| `vms` attest, secrets release, guard, `vz/*` | No UI |
| `vms` clone, branches; `branches`, `vm-templates`, `stack-templates`, `up` | No UI |
| `sandboxes`, `templates`, `images/catalog`, `pools`, `egress/check`, `runtime/capabilities` | UI (node tools; sandbox detail operations No UI) |
| `images` build and import, `oci`, `volumes`, `instancetypes`, `preferences`, `backups` listing | No UI (Kairon has its own resources) |
| `agents/sessions` | Partly UI (the Agent sessions page); the other session routes have no UI |
| `host/*` (GPU, mdev and PCI bind/release, topology, memory) | Privilege: host changes; topology is shown |
| `network/*` (vnets, services, groups, cnp, ipam, hubble) | Declared as Kairon resources or No UI |
| `doctor`, `support-bundle`, `audit`, `alerts`, `usage`, `stats`, `quotas`, `events`, `netobs` | No UI |
| `k3s`, `kube`, `docker` compatibility, `containers`, `networks`, `macos-pool`, `mac`, `mac-fleet`, `migration/receivers` | N/A to the Kairon dashboard |

## Show the command

On a Machine, **Show the command for each action** lists what each button does as a `kaironctl` or `kubectl` command
with a copy button. The New machine, migration, recovery, evacuate, snapshot and port forward forms have **Show
command** for what is in the form. Words in capitals (`NAME`, `TAG`) are yours to fill in.

- A command runs with your kubeconfig, not your dashboard account. It does not ask what the dashboard asks first
  unless the note says so.
- Commands that go through `kairon-ui` (soft reboot, process suspend, checkpoints) need `KAIRON_UI_URL` and an
  administrator's `KAIRON_UI_TOKEN`. No token is ever printed.
- **Not exact** marks a command that differs from the button: port forwards (`kubectl patch` replaces the whole list
  and skips the dashboard's checks).
- There is no command for a Machine created from an uploaded image, because the server fills in its URL and digest.
- First-boot commands and anything that is not a public SSH key are left out, so that a secret is not copied around.

## Blast radius preview

The question asked before stop, halt, power-cycle, delete, snapshot delete and **Evacuate a node** lists what the
action would affect. `kaironctl` prints the same:

```
kaironctl stop NAME --dry-run        # also halt, restart
kaironctl delete machine NAME --dry-run    # also before the delete question
kaironctl delete snapshot NAME --dry-run
kaironctl evacuate NODE --dry-run    # also before the evacuate question
```

It covers, where the action touches them: the local root disk (kept or lost), PersistentVolumeClaims and Atlas
volumes (kept or deleted) and other Machines and Pods using them, port forwards, Services that select or expose the
Machine, its MachineSet, MachinePool and MachineClaim, matching disruption budgets, snapshots, backups, exports and
migrations, and for a snapshot its VolumeSnapshots, Atlas snapshots and unfinished restores.

- It reads only, and states only what it read. A read that fails or is forbidden is listed as **could not check**;
  it never means nothing is affected.
- It is a preview of the moment it was asked, not a lock: the cluster can change before you confirm.
- It does not read what a PersistentVolume's or VolumeSnapshotClass's deletion policy does, whether
  `kairon-controller` is set to retain VolumeSnapshots, or what outside the cluster uses a Service.
- `kaironctl` reads with your own permissions. The dashboard reads as `kairon-ui`, within your namespace scope.
- The dashboard previews the first five Machines of a bulk stop and says the rest were not checked.

API: `GET /api/v1/machines/{namespace}/{name}/blast-radius?action=stop|halt|restart|delete`,
`GET /api/v1/snapshots/{namespace}/{name}/blast-radius` and
`GET /api/v1/migrations/evacuate/blast-radius?node=NODE`.

## Why is it stuck?

A Machine, migration or snapshot that is not where it was asked to be shows one sentence, what to do and the evidence:
status phase, message and conditions, up to three Warning events and, for a Machine, its node. `kaironctl describe`
prints the same under `why:`.

- When nothing read names a cause, the sentence says it is **unknown** and the evidence is shown open.
- A read that fails is listed (`could not read events`); it never counts as healthy.
- With namespace scoping, only an administrator's answer uses the node. Others are told node state was not checked.
  `kaironctl` reads the node with your own permissions.

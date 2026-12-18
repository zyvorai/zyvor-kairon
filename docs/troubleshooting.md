---
title: Troubleshooting
description: Where to look first, what the states mean, and the known issues.
---

# Troubleshooting

> This page follows `main`. The latest release is v0.10.13; what changed since is under **Unreleased** in the
> [release notes](https://github.com/zyvorai/zyvor-kairon/blob/main/RELEASE_NOTES.md) and needs a build from `main`, including `Restoring`, **Deleting…**, **Delete and recreate…** and slow creates showing `Starting`.

## Look first

```bash
kaironctl doctor                       # install-level problems, with hints
kaironctl diagnose machine NAME        # ranked causes for one Machine
kaironctl describe machine NAME        # phase, message, conditions
kaironctl events -n NAMESPACE --warnings
kaironctl logs node                    # or: controller, ui
kaironctl sysdump                      # support bundle; review it before sharing
```

`diagnose machine NAME --deep` writes an incident bundle (experimental, needs the dashboard API and an
administrator): [incident bundles](guides/machine-incident-bundle.md).

## Known issues

| Issue | What you see | What to do |
|---|---|---|
| Power actions are slow (fix in progress) | Start, halt, pause and the like take tens of seconds to take effect | Wait. One cause, a guest agent that never answers, is fixed in v0.10.12 and later, not in v0.10.11; builds from v0.10.12 also log `slow reconcile pass` and `slow FluxVM request` warnings (`kaironctl logs node`). The fix has not been re-tested on a host |
| Firecracker and agent sandboxes need a guest kernel | A `backend: firecracker` Machine, or an agent sandbox, does not boot on a default install, which may not provide one | Use `backend: qemu` (the default), or put a guest kernel on the node and name it in `spec.runtime.kernel` ([example](https://github.com/zyvorai/zyvor-kairon/blob/main/examples/firecracker-machine.yaml)) |
| Host memory is under-reported after a restore | After a checkpoint restore, the Machine's host memory figure is lower than real use | Do not size nodes or alert from that figure for a restored Machine ([why](guides/machine-resource-limits.md#watching-live-usage-statusresourceusage)) |
| Backing up a running VM can hang the guest | A backup fails and the guest stops responding while the Machine still shows `Running` and `Ready` | Check that the guest answers; `kaironctl restart NAME` recovered it ([release notes](https://github.com/zyvorai/zyvor-kairon/blob/main/RELEASE_NOTES.md#known-issues-in-v01011)) |
| The default `user` network blocks outbound traffic | cloud-init package installs fail while the Machine shows `Running`; forwarded ports answer only on the node | Set an [egress policy](guides/machine-egress.md) |

The full list for the current release is in the
[release notes](https://github.com/zyvorai/zyvor-kairon/blob/main/RELEASE_NOTES.md#known-issues-in-v01011).

## States

| State | Meaning | What to do |
|---|---|---|
| `Pending` | Not placed, or waiting on an image, instance type, quota or volume | Read the message; check [quotas](guides/machine-quotas.md) and node capacity |
| `Starting`, Ready reason `Creating` | FluxVM is still creating the VM | Wait; no second create is made |
| `Restoring` (dashboard) | A checkpoint restore is stopping and starting the VM | Wait. If the answer is lost, the hold expires by itself after about 8 minutes |
| `Deleting` | Delete accepted, node still cleaning up | Wait, then check `kaironctl logs node` if it does not finish |
| `Error` | The last attempt failed; kairon-node retries | `kaironctl diagnose machine NAME` |
| `RuntimeControllable=False` | FluxVM can no longer control a running VM | Power-cycle (cuts power); see [dashboard operations](guides/dashboard-operations.md) |

## A Machine that could not be created

A Machine in `Error` that never got a VM offers **Delete and recreate…** and **Delete…** in the dashboard.
Delete and recreate opens the New machine form filled in from it and lists what the form cannot carry over.
Nothing is deleted until you confirm; keep the tab open until the new Machine is created. It is not offered
once a VM was recorded, and MachineSet or pool members, forks and clones offer only Delete.

From the command line, delete it, fix the manifest and apply it again.

## Usual causes

| Symptom | Check |
|---|---|
| No Machine is ever placed | `kubectl get nodes -l kairon.zyvor.dev/capable=true` returns a node |
| `no image cache configured` | Set `node.imageCacheDir` to a directory owned by UID 65532 |
| Export fails with `permission denied` or cannot read the disk | `node.diskDirs` and file permissions ([export runbook](runbook-vm-export.md)) |
| No usage figures after an upgrade | Apply the new CRDs and upgrade kairon-node as well as kairon-ui |
| Graphical console will not connect | [VNC node setup](getting-started.md#vnc-console) |
| `helm upgrade` lost settings | Use `kaironctl upgrade`, or `--reset-then-reuse-values` |

## Runbooks

[Migration failures and `NeedsRecovery`](runbook-migration-failures.md) ·
[Fencing a dead node](runbook-node-fence.md) ·
[Backing up Kairon's state](runbook-backup-restore.md) ·
[Dashboard failure states](guides/dashboard-operations.md)

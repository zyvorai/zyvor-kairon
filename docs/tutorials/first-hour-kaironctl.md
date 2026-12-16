# Tutorial: your first hour with `kaironctl`

[Getting started](../getting-started.md) installs Kairon and boots a first Machine, and
[the lifecycle tutorial](machine-lifecycle.md) follows one Machine through migration and snapshots. This page is the
short version for someone sitting down at `kaironctl` for the first time: how to start, how to check that things work,
how to look after a Machine, and what to do when something does not.

## Before you start

- A Kubernetes cluster with Kairon installed ([getting started](../getting-started.md)), and a kubeconfig that reaches it.
- `kaironctl` on your `PATH`. Release binaries are on the
  [releases page](https://github.com/zyvorai/zyvor-kairon/releases); check the download against `SHA256SUMS`.
- An image file on the node that will run the Machine (the `--image` path is a path on the node, not on your laptop).

Namespaces: `kaironctl status` and `doctor` look in `kairon-system`, where Kairon is installed. Machines are created in
`default` unless you pass `-n`. Both defaults are what the help prints, so if a command shows nothing, look at `-n` first.

## 1. Start: is the install healthy?

```bash
kaironctl version
kaironctl doctor          # read-only; exits non-zero when a check fails (--strict: also on warnings)
kaironctl status          # controller, node DaemonSet, CRDs, Machine counts by phase
kaironctl status --wait --timeout 2m     # right after an install
```

`doctor` checks the API server, the CRDs (present, and whether they have every field this `kaironctl` knows: Helm does
not upgrade CRDs), the controller and node workloads, capable nodes, the admission webhook and the Helm release.
Before an install, `kaironctl doctor --pre-install` runs only the checks that make sense without Kairon. Fix anything
`doctor` marks as failed before you test further; the rest of this page assumes it is clean.

Nodes only take Machines when they carry the label `kairon.zyvor.dev/capable=true` (`doctor` lists capable nodes).

## 2. Test: create a Machine and prove it works

```bash
kaironctl create web-1 --image /var/lib/fluxvm/images/ubuntu-24.04.qcow2 --dry-run   # print the object, create nothing
kaironctl create web-1 --image /var/lib/fluxvm/images/ubuntu-24.04.qcow2 --cpu 2
kaironctl wait web-1 --for phase=Running --timeout 5m
kaironctl get machines
kaironctl describe web-1
```

`--backend` chooses the hypervisor: `qemu` (the default), `cloud-hypervisor`, `firecracker`, `flux-vm` or `auto`. Add
`--forward 2222:22` style port forwards only for user-mode networking; the full flag list is `kaironctl create --help`.

`wait` is how you script "until it is ready". Conditions: `phase=PHASE`, `ip`, `agent`, `ssh[=PORT]`, `port=PORT` and
`delete`. It exits non-zero on timeout, and straight away if you wait for a phase and the Machine goes `Failed`.
`agent`, `ssh` and `port` go through the Kairon UI, so they need `KAIRON_UI_URL`:

```bash
export KAIRON_UI_URL=http://<node-ip>:<ui-node-port>     # kaironctl prints a hint when it is missing
kaironctl wait web-1 --for ssh --timeout 10m
kaironctl ssh ubuntu@web-1                                # or: kaironctl ssh cloud@web-1 -- uname -a
```

A Machine created with an SSH key and no `--user` has the cloud-init user `cloud`.

Reaching it from inside the cluster:

```bash
kaironctl expose web-1 --port 80 --dry-run -o yaml        # look first
kaironctl expose web-1 --port 80
```

`expose` needs a guest IP that cluster nodes can route to (bridged or routed networks). A user-mode (NAT) guest is not
reachable this way, and `expose` says so.

## 3. Manage

```bash
kaironctl stop web-1          # also: start, restart, halt, pause, resume, soft-reboot
kaironctl events -n default --limit 20       # core/v1 events, oldest first; --warnings, -w to watch
kaironctl top                 # usage
kaironctl snapshot web-1 --name before-upgrade --class csi-snapclass    # needs a CSI driver with VolumeSnapshots
kaironctl fork base --count 4 --prefix trial # live copies of a running Machine
kaironctl delete machine web-1 --yes && kaironctl wait web-1 --for delete   # --yes: delete asks [y/N] on a terminal and refuses without one
```

Notes that save a first-timer an hour:

- **Snapshots** need a CSI driver whose `StorageClass` supports `VolumeSnapshot`. The common `local-path` provisioner does
  not; the tutorial on [the lifecycle](machine-lifecycle.md) explains the prerequisites.
- **Freeze and guest exec** need a guest agent. `--guest-agent` attaches a QEMU guest agent channel, and the image must
  run `qemu-guest-agent`. The option is for the qemu and cloud-hypervisor backends; it is refused for `flux-vm`. A freeze
  thaws by itself after `--unfreeze-timeout` (5 minutes by default), so a forgotten freeze cannot wedge a guest.
- **Fork** on the `flux-vm` backend needs FluxVM's in-tree KVM engine and a guest that runs the FluxVM agent; see the
  FluxVM [fork chapter](https://github.com/zyvorai/zyvor-fluxvm/blob/main/docs/tutorials/linux/15-fork-in-practice.md).
- A CLI that is newer than the CRDs in the cluster is the usual cause of odd field errors: `doctor` reports it.

## 4. Troubleshoot

Work from the outside in.

1. **`kaironctl doctor`**: the cluster and the install.
2. **`kaironctl events -n default --warnings`**: what Kubernetes and the controller said.
3. **`kaironctl describe MACHINE`**: the Machine's own status and conditions.
4. **`kaironctl diagnose machine MACHINE`** ranks likely causes; add `--deep` to write an incident bundle (tar.gz) you can
   attach to a report.
5. **`kaironctl logs`** streams the logs of a Kairon component (controller, node agent); `--node` or `--pod` narrows it.

| Symptom | Likely cause | What to do |
|---|---|---|
| `get machines` is empty | Wrong namespace. | `kaironctl get machines -n NAMESPACE`. |
| `status` shows no controller | Kairon is not installed, or is in another namespace. | `kaironctl doctor --pre-install`; `-n` for the install namespace. |
| Machine stays `Pending` | No capable node, or the image path is not on the node. | `doctor` for capable nodes; check the `--image` path exists on that node. |
| Machine goes `Failed` | The backend could not start it. | `describe`, then `events --warnings`, then `diagnose machine`. |
| `wait --for ssh` or `agent` reports a missing UI URL | These conditions go through the UI. | Set `KAIRON_UI_URL`. |
| `wait --for ip` times out | The Machine has no guest IP: user-mode networking, or no guest agent. | Use a bridged network, or check `describe` for the IP field. |
| `expose` warns about NAT | A user-mode guest cannot be reached from the cluster. | Use a routable network, or `--forward` plus `kaironctl ssh`. |
| A `flux-vm` Machine goes to `Error` with `ip failed ... argument "vmbr0" is wrong: Device does not exist` | `--network tap` without `--netns` attaches the tap to the bridge `vmbr0`, and the node has none. | Create the bridge (`scripts/bootstrap-host.sh vmbr0`, see the install guide; not tried here) or create the Machine with `--netns`. |
| `freeze` is refused | No guest agent on this Machine or backend. | Create with `--guest-agent` on qemu or cloud-hypervisor. |
| `snapshot` never completes | No snapshot-capable CSI driver. | Install one, or use a Machine backup instead; see the lifecycle tutorial. |

For anything longer, see [troubleshooting](../troubleshooting.md) and the runbooks it links.

## How this page was checked

Command names, flags and help text were read from `kaironctl` 0.10.12 built from `main`. The install checks, `create`,
`wait`, the `ssh`/`agent` wait conditions, `freeze`, `fork` and `events` behaviour were exercised on a single-node k3s demo
cluster during release testing. Sample output is not shown, because it was not captured for this page: run the commands
and trust what your build prints. The table's causes come from the help text and the messages the CLI prints, not from
a fresh failure of each one.

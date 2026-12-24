---
title: In-cluster FluxVM install
---

# Installing FluxVM from inside the cluster (experimental)

Kairon can put its VM runtime on your nodes itself: set one chart value, label
the nodes, and a DaemonSet installs FluxVM as a host systemd service. Without
it, you install FluxVM on every VM node by hand, as before.

It is **off by default** and **experimental**. No `kairon-runtime` image is
published yet, so today you build and push your own.

> `kairon-runtime` pods are root on their node: privileged, host PID and network
> namespaces, and the host's `/etc` mounted. Whoever can change that DaemonSet or
> its image reference has root on every node you opt in, and whoever can label a
> Node can cause software to be installed on it. Treat `patch` on nodes and
> write access to the release namespace accordingly.

## Install

```bash
docker buildx build -f docker/runtime/Dockerfile --platform linux/amd64 \
  -t REGISTRY/kairon-runtime:0.4.36 --push .

helm upgrade --install kairon charts/kairon -n kairon-system --create-namespace \
  --set runtime.managed.enabled=true \
  --set runtime.managed.image.repository=REGISTRY/kairon-runtime \
  --set runtime.managed.image.digest=sha256:...   # required; tags are refused

kubectl label node worker-1 kairon.zyvor.dev/capable=true kairon.zyvor.dev/runtime=managed
kubectl -n kairon-system rollout status ds/kairon-runtime
```

The image, `kairon-node` and the chart must come from the same release:
`kairon-node` needs `--fluxvm-managed-token-file`, which older releases lack.

`capable=true` still means "schedule Machines here"; `runtime=managed` means
"Kairon may install FluxVM here".

## What a node needs

x86-64, systemd, `/dev/kvm`, cgroup v2, kernel 5.15 or later, about 1.5 GB free
under `/var/lib/kairon`, and port 7788 free. FluxVM's default eBPF dataplane
must be able to attach, or set `runtime.managed.dataplaneRequired=false`. The
installer checks these first and reports every failure at once; no host package
manager is used.

amd64 only: FluxVM 0.4.36 starts QEMU with `-machine q35`, which aarch64 QEMU
does not have, so no QEMU VM can boot on arm64.

## What it does on the node

| Path | Content |
|---|---|
| `/var/lib/kairon/runtime/<version>-<digest>/root` | FluxVM, QEMU, firmware and helpers; the service's root directory |
| `/var/lib/kairon/runtime/shared/` | `status.json`, and the node's API token (`root:65532`, `0640`) |
| `/etc/systemd/system/fluxvm.service` | Marked `Managed by kairon-runtime`. Add local settings as drop-ins |
| `/etc/fluxvm.toml` | Generated; the API **requires** the node's token |
| `/etc/modules-load.d/`, `/etc/modprobe.d/` `kairon-runtime.conf` | `kvm`, `nbd`, `tun`, `vhost_net` |
| `/var/lib/fluxvm` | FluxVM state and disks, as on any host |

`kairon-node` uses the node's token automatically, and on other nodes keeps
using `fluxvm.tokenSecretName`. For `fluxctl` on a managed node, pass the same
token.

The image build pins the base images by digest and the FluxVM release tarball
by SHA-256. The installer checks every file it copies against a manifest built
into the image. **There is no signature** beyond that: trust rests on the image
digest you set. Ubuntu packages (QEMU, OVMF and others) are whatever the archive
serves when you build, so rebuild to get their security fixes.

## A node that already has FluxVM

The installer changes nothing and reports `external` if it finds a
`fluxvm.service` or `/etc/fluxvm.toml` it did not write, `fluxctl` in `/usr/bin`
or `/usr/local/bin`, a masked unit, something answering on port 7788, or a host
`kairon-node.service`. The pod is ready, so a rollout continues. `kairon-node`
works with the existing FluxVM as before. Adopting such an install is not built.

## Upgrade and rollback

Change the image digest. The DaemonSet updates one node at a time. On each node
the installer stages the new tree, restarts FluxVM, and checks that the API is
ready, requires the token, runs from the new tree, and that every VM process
that was running is still the same process. Otherwise it restores the previous
unit and config, remembers that image so it is not retried, and stays unready,
which stops the rollout.

```bash
kubectl -n kairon-system get pods -l app.kubernetes.io/name=kairon-runtime
kubectl -n kairon-system logs POD
```

Roll back on purpose by setting the old digest. No downgrade compatibility of
FluxVM's state files is promised by FluxVM, so stay within one version.

A running VM keeps its old QEMU until it is restarted or migrated; its tree is
kept on disk as long as a process runs from it. The FluxVM API is unavailable
for a few seconds during the restart, which can cut a migration, backup or image
import in progress: do not upgrade while one runs.

## Uninstall

```bash
kubectl label node worker-1 kairon.zyvor.dev/runtime=remove --overwrite
```

Refused while FluxVM has any VM record, so delete or move the Machines first.
It removes the unit, config, token, module files and trees, and keeps
`/var/lib/fluxvm`.

Removing the label, deleting the DaemonSet or `helm uninstall` leaves FluxVM and
its VMs running. To remove FluxVM, relabel **before** uninstalling the chart.

## Limits

- **AppArmor.** Where the node has it, FluxVM and its VMs run under the
  `kairon-fluxvm` profile (`/etc/apparmor.d/kairon-runtime`, removed with the
  runtime). A file there without the `# Managed by kairon-runtime.` first line is
  yours and is never changed. Add local rules in
  `/etc/apparmor.d/local/kairon-runtime`. On a node without AppArmor FluxVM runs
  unconfined and the installer's status says so;
  `runtime.managed.apparmor=false` turns confinement off. SELinux enforcing hosts
  have not been tried.
- **Network namespaces.** A `tap` + `netns` Machine's namespace is mounted on the
  host by the installer, within one `--interval` of the VM starting, so
  `ip netns exec` keeps working after a FluxVM restart. A restart sooner than
  that still loses the handle until the next pass.
- **Native Linux containers** use `fluxvm-container-run`, built into the runtime
  image from the pinned FluxVM source and installed at
  `/var/lib/kairon/runtime/bin`; the host's systemd runs each container. Each
  container's own confinement is FluxVM's, not the profile above. Rootless mode
  is not set up. Container published ports and bind mounts need a newer FluxVM
  than 0.4.36 or `mount_roots`, which the managed configuration does not set.
- No Cloud Hypervisor or Firecracker binaries: QEMU backend only.
- Not combinable with `migration.adapter.enabled` (the adapter does not read the
  node token). Live migration between a managed and a hand-installed node is
  untested.
- No install.yaml, adoption of existing installs, air-gap bundle, Node
  condition for the installer's status, or interlock with operations in flight.

## What has been tested

One arm64 Ubuntu 24.04 virtual machine with nested KVM and k3s 1.37, on
2026-12-24, with a **test-only QEMU wrapper** that rewrites `-machine q35` to
`virt`: install by applying the rendered chart and labelling the node, a Machine
running, installer restart with the same QEMU process, and removal refused and
then completed by relabelling. Running the image directly, as the DaemonSet
does: reboot, upgrade and forced rollback with running VMs, and leaving a
foreign `/etc/fluxvm.toml` alone.
[`scripts/test-managed-runtime.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/test-managed-runtime.sh)
repeats install, upgrade, rollback and removal on a disposable machine, and the
`managed-runtime` workflow runs it on amd64 with KVM, where it also checks a
native container before and after a FluxVM restart, `ip netns exec` after two
restarts, and that FluxVM and the VM are AppArmor-enforced with no denials.

Not tested: a multi-node rollout, a physical server, any distribution other than
Ubuntu 24.04, Kubeza, SELinux, CSI or Ceph disks under a managed FluxVM, and an
upgrade between two different FluxVM versions (the drill changes the tree, not
FluxVM).

<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/social/kairon-banner-dark.png">
  <img src="docs/social/kairon-banner-light.png" width="840" alt="Kairon: virtual machines on Kubernetes. Real VMs on KVM, without a pod per VM.">
</picture>

[![CI](https://github.com/zyvorai/zyvor-kairon/actions/workflows/ci.yml/badge.svg)](https://github.com/zyvorai/zyvor-kairon/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/zyvorai/zyvor-kairon?label=release&color=0071e3)](https://github.com/zyvorai/zyvor-kairon/releases)
[![License: Zyvor Production Licence v2.0](https://img.shields.io/badge/license-Zyvor_Production_Licence_v2.0-0071e3)](LICENSE)

[Quickstart](#quickstart) &nbsp;·&nbsp; [Guide](docs/GUIDE.md) &nbsp;·&nbsp; [Features](#features) &nbsp;·&nbsp; [Maturity](#maturity) &nbsp;·&nbsp; [Website](https://zyvorai.github.io/zyvor-kairon/)

</div>

<a id="the-dashboard"></a>

![The Kairon dashboard: overview, machines, migrations, snapshots, nodes and network policies, on sample data](docs/ux/anim/hero.gif)

Kairon runs real virtual machines on KVM and lets Kubernetes decide where they go. A `Machine` is desired state in the Kubernetes API, `kairon-controller` places it, and `kairon-node` on each host runs it through [FluxVM](https://github.com/zyvorai/zyvor-fluxvm). There is no `virt-launcher` pod per VM and no libvirt in the hot path. The tour uses a local sample-data stack, not a production cluster.

> **Licence: an Order comes first.** Kairon is source-available under the [Zyvor Production Licence v2.0](LICENSE).
> Under the [Free Use Addendum](FREE-USE-ADDENDUM.md), you may evaluate for 60 days on any number of nodes
> (no production use) and use up to 3 nodes, production included, without an Order; beyond that, subject to its
> terms (section 2), a paid Order is required. FluxVM is covered by the same licence. See [NOTICE](NOTICE).

## Quickstart

You need a Kubernetes cluster whose VM hosts are Linux with `/dev/kvm` and run [FluxVM](https://github.com/zyvorai/zyvor-fluxvm), plus `helm` and a kubeconfig. Prepare each host first: [FluxVM install, image cache and tokens](docs/GUIDE.md#quickstart).

```bash
kubectl label node worker-1 kairon.zyvor.dev/capable=true

helm upgrade --install kairon oci://ghcr.io/zyvorai/charts/kairon \
  --version 0.10.14 -n kairon-system --create-namespace \
  --set node.imageCacheDir=/var/lib/kairon-node/image-cache
```

With `kaironctl` installed ([steps](docs/GUIDE.md#quickstart)) and a cloud image on the VM host:

```bash
kaironctl create demo --image /var/lib/fluxvm/images/ubuntu-24.04.qcow2 --cpu 2 --memory 2Gi \
  --ssh-key "$(cat ~/.ssh/id_ed25519.pub)" --forward=2222:22
kaironctl get machines
```

`kaironctl install` does the Helm step without a `helm` binary. The chart's defaults are the evaluation profile; see the [production profile](docs/GUIDE.md#production-profile).

## Features

**Stable:** `Machine` and `MachineSet` (instance types, NUMA and CPU pinning, Windows guests, PVC and CSI boot, virtiofs volumes, cloud-init, port forwards, CPU and memory hotplug, pause and halt), capacity-aware scheduling, quotas and disruption budgets, cold migration and evacuation, CSI snapshots with guest quiesce, controller HA, and the dashboard with SSO and VNC console. [What ships →](docs/WHAT_SHIPS.md)

**Preview:** secure live migration over mutual TLS with `NeedsRecovery`, the eBPF VM edge (`MachineNetworkPolicy`, `NetworkSecurityGroup`), and the MCP server. [Maturity and evidence →](#maturity)

**Experimental** (shipped, but not yet through hardware qualification):

| | |
|---|---|
| **Agent sessions (experimental)** | An `AgentSession` is a sandbox VM with a git workspace, a compiled egress, filesystem and process policy, budgets, checkpoints, live forks and an event ledger. Commands can wait for an admin's approval; credentials are granted without the guest seeing them. Mac nodes on FluxVM 0.4.8+. [Guide →](docs/guides/agent-sessions.md) |
| **Agent sandboxes (experimental)** | Not working on a default install ([known issues](#known-issues)). `spec.lifecycle` pauses idle Machines, wakes them on connect and deletes them after a maximum lifetime; paused warm pools, per-claim usage, `Sandbox` classes in both SDKs. [Guide →](docs/guides/agent-sandboxes.md) |
| **Cross-cluster DR (experimental)** | A `MachineProtectionPlan` replicates a group of Machines to S3 and keeps their specs and restore points on a second cluster with RPO and RTO objectives. `kaironctl dr failover` brings them up in dependency order, `--planned` with nothing lost; `kaironctl dr test` restores copies into an isolated network. [Guide →](docs/guides/cross-cluster-dr.md) |
| **Node maintenance and DRS (experimental)** | `kaironctl node maintenance enter NODE` cordons a node and migrates its Machines away. DRS (`-drs-mode recommend\|automatic`) balances reserved CPU and memory, or moves Machines off nodes under measured pressure; `kaironctl drs plan` previews it. [Guide →](docs/guides/node-maintenance-drs.md) |
| **Virtual networks (experimental)** | `VirtualNetwork`: isolated IPv4 networks routed in eBPF with a Geneve overlay, per-network gateway, egress SNAT and floating IPs. [Guide →](docs/guides/virtual-networks.md) |
| **Elastic memory (experimental)** | Run more Machine memory than the node has: guaranteed minimums, a virtio-balloon reclaim loop and a `KaironMemoryPressure` signal the scheduler respects. [Guide →](docs/guides/machine-elastic-memory.md) |
| **Hibernate (experimental)** | `spec.powerState: Hibernated` saves RAM and device state to disk and frees the node; resume continues the same boot. [Guide →](docs/guides/machine-hibernate.md) |
| **Topology-aware placement (experimental)** | NUMA, GPU, NIC and NVMe locality: the scheduler picks the node, exact CPUs, NUMA memory and PCI devices together. [Guide →](docs/guides/machine-topology.md) |
| **vGPU profiles and GPU health (experimental)** | `spec.devices[].profile` gives a Machine a slice of a GPU (NVIDIA vGPU or MIG-backed), scheduled by free instances and GPU memory; unhealthy GPUs are skipped. [Guide →](docs/guides/gpu-vgpu.md) |
| **Accelerator profiles (experimental)** | A `MachineAcceleratorProfile` names an accelerator shape (count, vendor or vGPU profile, memory, one PCIe root, one NUMA node, an RDMA NIC); Machines ask for it with `spec.accelerators`. [Guide →](docs/guides/accelerator-profiles.md) |
| **NVMe-oF storage (experimental)** | Kairon's CSI driver provisions `nvme-tcp` and `nvme-rdma` volumes with native multipath; raw Block volumes boot Machines in place. [Guide →](docs/guides/machine-storage-nvmeof.md) |
| **Incident bundles (experimental)** | `kaironctl diagnose machine --deep`: one redacted tar.gz with the Machine's cluster state plus QMP, cgroup, console, dataplane and pcap from its node. [Guide →](docs/guides/machine-incident-bundle.md) |
| **Mac Fabric (experimental)** | Several Macs as one pool: `spec.apple` places `vz` Machines by chip, macOS, Rosetta, nested virtualization and Thunderbolt Bridge, and a `MacNetwork` joins Machines on different Macs. Run against simulated Macs so far. [Guide →](docs/guides/mac-fabric.md) |
| **Fleet automation (experimental)** | Opt-in Redfish fencing, balancing, autoscaling, backup and recovery plans, template claims, usage CSV and a Fleet dashboard. [Guide →](docs/guides/enterprise-fleet.md) |

**Also included:**

- **Images and import:** a `MachineImage` catalog (disk or ISO, pinned by digest), OCI containerDisk, `spec.cdroms` install media, and `kaironctl import ova` / `import kubevirt` with `preflight` ([VMware guide](docs/guides/migrate-from-vmware.md)).
- **Pools and claims:** `MachinePool` keeps booted Machines ready and a `MachineClaim` binds one in a single reconcile tick ([guide](docs/guides/machine-pools.md)); `kaironctl fork` forks a running Machine ([guide](docs/guides/machine-fork.md)).
- **Backups and snapshots:** `MachineBackup` with guest freeze, incremental S3 backups with GFS retention (experimental), and `MachineSnapshotSchedule` with daily times and retention ([backup](docs/guides/machine-backup.md) · [schedules](docs/guides/machine-snapshot-schedules.md)).
- **Live changes:** hot-attach PVC disks and hot-add NICs ([guide](docs/guides/machine-hotplug.md)), per-disk IOPS and bandwidth limits ([guide](docs/guides/disk-qos.md)), preemption by Halt ([guide](docs/guides/preemption.md)), tenant fence ([guide](docs/guides/tenant-fence.md)).
- **Operations:** `kaironctl doctor`, `connectivity test`, `logs`, `events`, `sysdump`, `explain`, `audit`, `history` and `rollback`; Prometheus metrics and alerts, opt-in OpenTelemetry ([observability](docs/guides/observability.md)).
- **SDKs and automation:** Python and TypeScript SDKs, digest-pinned recipes, disposable-VM GitHub Actions and Terraform composition ([ecosystem kit](ecosystem/README.md)). Experimental operations: [Rehearsal](docs/guides/rehearsal.md) and [advanced operations](docs/guides/advanced-operations.md).

What changed in each version: [RELEASE_NOTES.md](RELEASE_NOTES.md).

## Maturity

Parts marked Preview or Experimental above are not through qualification. **Telecom workloads: not telecom-ready.** What was tested, the status of each area and what was actually run: [Maturity and evidence](docs/MATURITY.md).

### Known issues

| Issue | State |
|---|---|
| Agent sandboxes and Firecracker fail on a default install: no guest kernel is present | Open |
| A slow create is cancelled | Fixed on `main` here ([#440](https://github.com/zyvorai/zyvor-kairon/pull/440)) and in FluxVM ([#1082](https://github.com/zyvorai/zyvor-fluxvm/pull/1082)), both needed; not yet re-tested on a host |
| Power actions can take tens of seconds | One cause, a silent guest agent, is fixed on `main` ([#439](https://github.com/zyvorai/zyvor-kairon/pull/439)); not yet re-tested on a host |
| Memory use is under-reported after a checkpoint restore | Open ([details](docs/guides/machine-resource-limits.md)) |

## Documentation

| Topic | Pages |
|---|---|
| Start | [Guide](docs/GUIDE.md) · [Getting started](docs/getting-started.md) · [What ships](docs/WHAT_SHIPS.md) |
| Reference | [CLI](docs/CLI.md) · [Architecture](ARCHITECTURE.md) · [AI agents and MCP](docs/ai-agents.md) · [SDKs](ecosystem/README.md) |
| Evidence | [Maturity](docs/MATURITY.md) · [Status](docs/STATUS.md) · [Compatibility](docs/COMPATIBILITY.md) |
| Project | [Release notes](RELEASE_NOTES.md) · [Roadmap](ROADMAP.md) · [Security](SECURITY.md) · [Contributing](CONTRIBUTING.md) |

## License and support

**Free, with no order** ([Kairon Free Use Addendum](FREE-USE-ADDENDUM.md)): evaluate on any number of nodes for 60 days (no production use), or run up to 3 nodes, production included. This applies where other text here says a paid order is needed.

Kairon is source-available under the **[Zyvor Production Licence v2.0](LICENSE)** (SPDX `LicenseRef-Zyvor-Production-2.0`, also in [LICENSES/](LICENSES/LicenseRef-Zyvor-Production-2.0.txt); see [NOTICE](NOTICE)). Production and any other use needs a commercial licence beyond the free grants of the [Free Use Addendum](FREE-USE-ADDENDUM.md) from Zyvor AI Labs Private Limited: [zyvor.dev/buy](https://zyvor.dev/buy) · [sales@zyvor.dev](mailto:sales@zyvor.dev). Evaluation is free for 60 days, and up to 3 nodes are free, under the [Free Use Addendum](FREE-USE-ADDENDUM.md).

**Price:** INR 29,699 per node per year incl. 18% GST in India; US$300 per node per year excl. tax elsewhere. Orders of USD 5,000 or more and quotes are invoiced in USD through Skydo.

**Zyvor Enterprise** adds supported releases, deployment and upgrade guidance, priority incident triage, a named technical contact and 24x7 critical intake, on one Zyvor Support meter per worker node per year: Supported INR 59,999 in India / USD 600 elsewhere, Supported Plus INR 119,999 in India / USD 1,200 elsewhere (INR incl. 18% GST in India; US dollars excl. tax elsewhere). Plans and terms: [docs/SUBSCRIPTION-MODEL.md](docs/SUBSCRIPTION-MODEL.md) · [Pricing](https://zyvor.dev/pricing?utm_source=github&utm_medium=kairon&utm_campaign=readme_license) · [sales@zyvor.dev](mailto:sales@zyvor.dev).

If it helps you, you can donate any amount you like: <https://rzp.io/rzp/utwdYh3>. A donation is voluntary and supports development and maintenance. It is not a purchase: it buys no support, SLA, features, priority or licence, and it is not tax-deductible (Zyvor AI Labs Private Limited is a company, not a charity).

Bugs and feature requests: [GitHub Issues](https://github.com/zyvorai/zyvor-kairon/issues). Report vulnerabilities privately to **security@zyvor.dev** or through [GitHub private vulnerability reporting](https://github.com/zyvorai/zyvor-kairon/security/advisories/new); see [SECURITY.md](SECURITY.md). Contributions: [CONTRIBUTING.md](CONTRIBUTING.md).

<a href="https://www.nvidia.com/en-us/startups/"><img src="https://raw.githubusercontent.com/zyvorai/.github/f6458e5588d4b470199fd32dc8a45fe785273d02/profile/assets/nvidia-inception.svg" width="180" alt="NVIDIA Inception Program"></a>

Zyvor AI Labs is a member of [NVIDIA Inception](https://www.nvidia.com/en-us/startups/).

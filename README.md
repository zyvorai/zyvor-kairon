<div align="center">

<img src="docs/assets/hero.svg" width="100%" alt="Kairon: virtual machines on Kubernetes. Real VMs on KVM, without a pod per VM.">

[![CI](https://github.com/zyvorai/zyvor-kairon/actions/workflows/ci.yml/badge.svg)](https://github.com/zyvorai/zyvor-kairon/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/zyvorai/zyvor-kairon?label=release&color=0071e3)](https://github.com/zyvorai/zyvor-kairon/releases)
[![License: Zyvor Production Licence v2.0](https://img.shields.io/badge/license-Zyvor_Production_Licence_v2.0-0071e3)](LICENSE)

[Quickstart](#quickstart) &nbsp;·&nbsp; [Guide](docs/GUIDE.md) &nbsp;·&nbsp; [Features](#features) &nbsp;·&nbsp; [Maturity](#maturity) &nbsp;·&nbsp; [Website](https://zyvorai.github.io/zyvor-kairon/)

</div>

**Kubernetes places the VM; KVM runs it. No pod wrapped around every machine.**

<a id="the-dashboard"></a>

![The Kairon dashboard: overview, machines, migrations, snapshots, nodes and network policies, on sample data](docs/ux/anim/hero.gif)

Kairon runs real virtual machines on KVM and lets Kubernetes decide where they go. A `Machine` is desired state in the Kubernetes API, `kairon-controller` places it, and `kairon-node` on each host runs it through [FluxVM](https://github.com/zyvorai/zyvor-fluxvm). There is no `virt-launcher` pod per VM and no libvirt in the hot path. The tour uses a local sample-data stack, not a production cluster.

## Quickstart

You need a Kubernetes cluster whose VM hosts are Linux with `/dev/kvm` and run [FluxVM](https://github.com/zyvorai/zyvor-fluxvm), plus `helm` and a kubeconfig. Prepare each host first: [FluxVM install, image cache and tokens](docs/GUIDE.md#quickstart).

```bash
kubectl label node worker-1 kairon.zyvor.dev/capable=true

helm upgrade --install kairon oci://ghcr.io/zyvorai/charts/kairon \
  --version 0.11.0 -n kairon-system --create-namespace \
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

<table>
<tr>
<td width="33%" valign="top">

**Machines**

`Machine` and `MachineSet`, instance types, NUMA and CPU pinning, Windows guests, hotplug.

</td>
<td width="33%" valign="top">

**Scheduling**

Capacity-aware placement, quotas, disruption budgets and controller HA.

</td>
<td width="33%" valign="top">

**Storage**

PVC and CSI boot, virtiofs volumes and CSI snapshots with guest quiesce.

</td>
</tr>
<tr>
<td width="33%" valign="top">

**Moving**

Cold migration and evacuation. Secure live migration over mutual TLS is in preview.

</td>
<td width="33%" valign="top">

**Guests**

Cloud-init, port forwards, pause and halt.

</td>
<td width="33%" valign="top">

**Dashboard**

Web dashboard with SSO and a VNC console.

</td>
</tr>
</table>

**Stable:** `Machine` and `MachineSet` (instance types, NUMA and CPU pinning, Windows guests, PVC and CSI boot, virtiofs volumes, cloud-init, port forwards, CPU and memory hotplug, pause and halt), capacity-aware scheduling, quotas and disruption budgets, cold migration and evacuation, CSI snapshots with guest quiesce, controller HA, and the dashboard with SSO and VNC console. [What ships →](docs/WHAT_SHIPS.md)

**Preview:** secure live migration over mutual TLS with `NeedsRecovery`, the eBPF VM edge (`MachineNetworkPolicy`, `NetworkSecurityGroup`), and the MCP server. [Maturity and evidence →](#maturity)

**Experimental** (shipped, but not yet through hardware qualification): agent sessions, agent sandboxes, cross-cluster DR, node maintenance and DRS, virtual networks, elastic memory, hibernate, topology-aware placement, vGPU profiles and GPU health, accelerator profiles, NVMe-oF storage, incident bundles, Mac Fabric, fleet automation. Agent sandboxes do not work on a default install ([known issues](#known-issues)).

**[Every feature, with its guide](docs/FEATURES-OVERVIEW.md)** · What changed in each version: [RELEASE_NOTES.md](RELEASE_NOTES.md).

## How it works

```mermaid
flowchart LR
  U([kubectl · kaironctl · dashboard]) --> API[Kubernetes API<br/>Machine = desired state]
  C[kairon-controller<br/>places the Machine] <--> API
  N[kairon-node<br/>one per VM host] <--> API
  N --> F[FluxVM]
  F --> V[KVM virtual machines]
```

## Maturity

Parts marked Preview or Experimental above are not through qualification. **Telecom workloads: not telecom-ready.** What was tested, the status of each area and what was actually run: [Maturity and evidence](docs/MATURITY.md).

### Known issues

| Issue | State |
|---|---|
| Agent sandboxes and Firecracker fail on a default install: no guest kernel is present | Open |
| A slow create is cancelled | Fixed in Kairon v0.10.12 ([#440](https://github.com/zyvorai/zyvor-kairon/pull/440)) and FluxVM 0.4.36 ([#1082](https://github.com/zyvorai/zyvor-fluxvm/pull/1082)), both needed; not yet re-tested on a host |
| Power actions can take tens of seconds | One cause, a silent guest agent, is fixed in v0.10.12 ([#439](https://github.com/zyvorai/zyvor-kairon/pull/439)); not yet re-tested on a host |
| Memory use is under-reported after a checkpoint restore | Open ([details](docs/guides/machine-resource-limits.md)) |

## Documentation

| Topic | Pages |
|---|---|
| Start | [Guide](docs/GUIDE.md) · [Getting started](docs/getting-started.md) · [What ships](docs/WHAT_SHIPS.md) |
| Reference | [CLI](docs/CLI.md) · [Architecture](ARCHITECTURE.md) · [AI agents and MCP](docs/ai-agents.md) · [SDKs](ecosystem/README.md) |
| Evidence | [Maturity](docs/MATURITY.md) · [Status](docs/STATUS.md) · [Compatibility](docs/COMPATIBILITY.md) |
| Project | [Release notes](RELEASE_NOTES.md) · [Roadmap](ROADMAP.md) · [Security](SECURITY.md) · [Contributing](CONTRIBUTING.md) |

## Licence

**Free** on up to 3 nodes for your own use, production included.\
**Free to evaluate** for 60 days on any number of nodes (not for production).\
**Anything else** needs a paid order: [pricing](https://zyvor.dev/pricing) · sales@zyvor.dev

Source-available under the [Zyvor Production Licence v2.0](LICENSE) with the
[Free Use Addendum](FREE-USE-ADDENDUM.md). Those files are the terms; this is a summary.
Earlier releases keep the licence they shipped with.

Bugs and feature requests: [GitHub Issues](https://github.com/zyvorai/zyvor-kairon/issues). Report vulnerabilities privately to **security@zyvor.dev** or through [GitHub private vulnerability reporting](https://github.com/zyvorai/zyvor-kairon/security/advisories/new); see [SECURITY.md](SECURITY.md). Contributions: [CONTRIBUTING.md](CONTRIBUTING.md).

<a href="https://www.nvidia.com/en-us/startups/"><img src="https://raw.githubusercontent.com/zyvorai/.github/f6458e5588d4b470199fd32dc8a45fe785273d02/profile/assets/nvidia-inception.svg" width="180" alt="NVIDIA Inception Program"></a>

Zyvor AI Labs is a member of [NVIDIA Inception](https://www.nvidia.com/en-us/startups/).

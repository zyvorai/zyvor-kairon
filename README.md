<div align="center">

# Kairon

[![CI](https://github.com/zyvorai/zyvor-kairon/actions/workflows/ci.yml/badge.svg)](https://github.com/zyvorai/zyvor-kairon/actions/workflows/ci.yml)
[![MCP](https://github.com/zyvorai/zyvor-kairon/actions/workflows/mcp.yml/badge.svg)](https://github.com/zyvorai/zyvor-kairon/actions/workflows/mcp.yml)
[![Release](https://img.shields.io/github/v/release/zyvorai/zyvor-kairon?display_name=tag&color=0071e3)](https://github.com/zyvorai/zyvor-kairon/releases/latest)
[![Go Report Card](https://goreportcard.com/badge/github.com/zyvorai/zyvor-kairon)](https://goreportcard.com/report/github.com/zyvorai/zyvor-kairon)
[![OpenSSF Scorecard](https://img.shields.io/ossf-scorecard/github.com/zyvorai/zyvor-kairon?label=OpenSSF%20Scorecard)](https://scorecard.dev/viewer/?uri=github.com/zyvorai/zyvor-kairon)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/15141/badge)](https://www.bestpractices.dev/projects/15141)
[![License: Zyvor Production Licence v2.0](https://img.shields.io/badge/License-Zyvor_Production_Licence_v2.0-1d1d1f.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-stdlib--only%20controller%20%C2%B7%20node-00ADD8?logo=go)](docs/DEPENDENCIES.md)

### Virtual machines on Kubernetes, without a pod per VM.

[Dashboard](#the-dashboard) · [Quickstart](#quickstart) · [Features](#features) · [Status](#maturity) · [Docs](#docs) · [Book a demo](https://zyvor.dev/schedule?utm_source=github&utm_medium=kairon&utm_campaign=readme_hero) · [30-day PoC](https://zyvor.dev/poc?utm_source=github&utm_medium=kairon&utm_campaign=readme_hero)

![Kairon: real VMs on Kubernetes, no pods pretending](docs/social/kairon-hero-dark.jpg)

</div>

Kairon runs real virtual machines straight on KVM and lets Kubernetes decide where they go. A `Machine` is desired state in the Kubernetes API, `kairon-controller` places it, and `kairon-node` on each host runs it through [FluxVM](https://github.com/zyvorai/zyvor-fluxvm) with QEMU, Cloud Hypervisor, Firecracker or FluxVM's own hypervisor. There is no `virt-launcher` pod per VM, no libvirt in the hot path and no operator zoo.

- **Nothing per VM but the VM.** `kairon-node` talks to FluxVM's REST API on the host, which talks to KVM.
- **One `Machine` CRD, four hypervisors.** Pick per Machine with `spec.backend`: microVMs for CI and agents, full VMs for databases and Windows.
- **Migration that refuses to guess.** An ambiguous commit puts the Machine in `NeedsRecovery` and waits for an operator; it never guesses and never runs two copies.
- **An eBPF edge on every VM tap.** Anti-spoofing, DNS and TLS-SNI policy, rate limits, flows, attributed drops and packet capture.
- **Small enough to read.** The controller and node use only the Go standard library ([dependency policy](docs/DEPENDENCIES.md)).
- **Built for AI agents.** `kaironctl mcp serve` exposes the fleet over MCP; writes are off unless you pass `--allow-write`, and each one is audited first.

<div align="center">
<img src="docs/ux/anim/hero.gif" alt="The Kairon dashboard: overview, machines, migrations, snapshots, nodes, network policies and the all-namespaces view" width="100%">

<sub>Dashboard tour captured against the local sample-data stack (<a href="docs/ux/README.md">how</a>), not a production cluster.</sub>
</div>

---

## The dashboard

<div align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/ux/night-01-machines.png">
  <img src="docs/ux/day-01-machines.png" alt="Kairon dashboard: Machines table with the inspector open" width="880">
</picture>
</div>

<table>
<tr>
<td width="33%"><img src="docs/ux/day-00-overview.png" alt="Overview"><br><sub>Overview: what needs attention comes first</sub></td>
<td width="33%"><img src="docs/ux/day-02-migrations.png" alt="Migrations"><br><sub>Migrations, with NeedsRecovery surfaced</sub></td>
<td width="33%"><img src="docs/ux/day-09-machines-all-namespaces.png" alt="All-namespaces Machines with bulk actions"><br><sub>All namespaces, bulk Start/Stop</sub></td>
</tr>
<tr>
<td width="33%"><img src="docs/ux/day-04-nodes.png" alt="Nodes"><br><sub>Nodes: reserved CPU and memory, and "Will it fit?"</sub></td>
<td width="33%"><img src="docs/ux/day-03-snapshots.png" alt="Snapshots"><br><sub>Snapshots</sub></td>
<td width="33%"><img src="docs/ux/day-10-restores.png" alt="Restores"><br><sub>Restores: a snapshot into a new volume</sub></td>
</tr>
</table>

<div align="center">
<img src="docs/ux/clips/pause-undo.gif" alt="Pausing a Machine from the inspector, then pressing Undo" width="720">

<sub>Pause a Machine from the inspector, then take it back with Undo.</sub>
</div>

What it is good at:

- **What needs attention comes first.** The Overview lists failed Machines and migrations waiting in `NeedsRecovery` above the totals.
- **Power actions you can take back.** Pause, Resume, and Stop on a Machine that keeps its disk show an Undo for a few seconds. A Machine without a volume loses what the guest wrote to disk when it stops, so Stop asks first and offers no Undo there; Halt keeps the disk.
- **"Will it fit?"** On Nodes, enter vCPUs and memory to see which nodes can take a Machine. A size it cannot read is explained beside the question and the reserved columns stay.
- **Errors that name the field.** The scheduling priority, an agent session's TTL and the backup-policy fields say what is wrong in the form's own words, not as a decoding error.
- **Everything else you operate:** Machines, migrations, snapshots, restores, Storage (Atlas), pools and claims, images, backups, the Network panel, a self-test page and an in-browser VNC console, over HTTPS with SSO or per-operator accounts.

[Dashboard guide](docs/guides/kairon-ui-dashboard.md) · [gallery](https://zyvorai.github.io/zyvor-kairon/gallery). Screenshots and clips come from the sample-data stack in [`docs/ux`](docs/ux/README.md), not a lab cluster.

---

> **Licence: an Order comes first.** Kairon is source-available under the [Zyvor Production Licence v2.0](LICENSE).
> Subject to its terms (section 2), a paid Order is required before the first local copy, build, installation, execution,
> modification or deployment, including for learning, development and evaluation. A 30-day trial is available on request from
> sales@zyvor.dev (a paid evaluation Order at no charge). FluxVM is covered by the same licence. See [NOTICE](NOTICE).

## Quickstart

**Install the dependencies in one step** (Debian or Ubuntu; uses `sudo`):

```bash
git clone https://github.com/zyvorai/zyvor-kairon.git && cd zyvor-kairon
./scripts/install-deps.sh
```

It installs git, openssl, make, gcc, Python 3, Go, Node 22, Helm and kubectl; tools that are already new enough are left alone, and downloads are checked against their published SHA-256. It does not create a Kubernetes cluster or install FluxVM. Installing more than one Zyvor product? See [Install the whole stack](docs/guides/install-the-stack.md).

You need a Kubernetes cluster whose VM hosts are Linux with `/dev/kvm` and run [FluxVM](https://github.com/zyvorai/zyvor-fluxvm) (default `127.0.0.1:7788`), plus `helm` and a kubeconfig where you run these commands (on a k3s server: `export KUBECONFIG=/etc/rancher/k3s/k3s.yaml`, run as root).

On each VM host, install FluxVM if it is not there yet (x86_64, glibc 2.35 or newer; options in [FluxVM's install guide](https://github.com/zyvorai/zyvor-fluxvm/blob/main/docs/install.md)):

```bash
sudo apt-get update
curl -fsSL https://raw.githubusercontent.com/zyvorai/zyvor-fluxvm/main/website/static/install.sh | sudo bash -s -- --service --yes --version 0.4.36
```

Then check that FluxVM is ready and create the image cache. `kairon-node` stays NotReady until `/readyz` answers 200 (its log says why), and the self-test needs the cache to download its test image; `kairon-node` runs as UID 65532, so it must own the directory:

```bash
curl -i http://127.0.0.1:7788/readyz
sudo install -d -o 65532 -g 65532 /var/lib/kairon-node/image-cache
```

**FluxVM authentication.** A fresh FluxVM with no token or user needs no extra step. If it has any `[[auth.tokens]]`, `[[auth.users]]` (Studio sign-in) or OIDC entry, every request needs a credential and Kairon needs a token (Kairon 0.10.14; `fluxctl token` needs FluxVM 0.4.36). On a single host where `kubectl` run as root reaches the cluster (for example k3s):

```bash
kubectl create namespace kairon-system --dry-run=client -o yaml | kubectl apply -f -
sudo fluxctl --config /etc/fluxvm.toml token create kairon --role admin \
  --kube-secret kairon-system/fluxvm-token > /dev/null
sudo systemctl restart fluxvm                 # tokens are read at start
```

Then add `--set fluxvm.tokenSecretName=fluxvm-token` to the install command below. Without it, FluxVM answers `401` and Machines get the reason `FluxVMAuthRequired`. Several VM hosts, or `kubectl` elsewhere: [FluxVM authentication](docs/guides/fluxvm-authentication.md).

Then install. The chart's defaults are the **evaluation** profile:

```bash
kubectl label node worker-1 kairon.zyvor.dev/capable=true

helm upgrade --install kairon oci://ghcr.io/zyvorai/charts/kairon \
  --version 0.11.0 -n kairon-system --create-namespace \
  --set node.imageCacheDir=/var/lib/kairon-node/image-cache

# kaironctl, checked against the release's checksums (x86_64 Linux)
V=v0.11.0
BASE=https://github.com/zyvorai/zyvor-kairon/releases/download/$V
curl -fsSLO $BASE/kaironctl-linux-amd64
curl -fsSLO $BASE/SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS      # must print: kaironctl-linux-amd64: OK
sudo install -m 0755 kaironctl-linux-amd64 /usr/local/bin/kaironctl
```

`--image` names a file that already exists on the VM host. To get one, run this on the host:

```bash
sudo mkdir -p /var/lib/fluxvm/images
sudo curl -fL -o /var/lib/fluxvm/images/ubuntu-24.04.qcow2 \
  https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img
```

Then create a Machine. The command passes your SSH public key; if you have none yet (a fresh server usually has not), make one with `ssh-keygen -t ed25519`:

```bash
kaironctl create demo --image /var/lib/fluxvm/images/ubuntu-24.04.qcow2 --cpu 2 --memory 2Gi \
  --ssh-key "$(cat ~/.ssh/id_ed25519.pub)" --forward=2222:22
kaironctl get machines
```

A cloud image has no password: without `--ssh-key` (or other cloud-init settings) there is nothing to log in with. The key goes to a user named `cloud` unless you pass `--user`, so on the VM host: `ssh -p 2222 cloud@127.0.0.1` (a first boot can take a minute before SSH answers). With current FluxVM a user-mode guest has no outbound network, and its forwarded ports answer only on the node itself, until you set an [egress policy](docs/guides/machine-egress.md).

Then check it:

```bash
kaironctl doctor      # control plane, nodes, CRDs, Helm release; it does not call FluxVM, so a bad token shows on Machines, not here
kaironctl selftest    # boots a tiny CirrOS VM and checks power, pause, CPU hot-add and more
                      # --profile full adds disk and NIC hot-add, snapshot restore, fork and cold migration
```

`kaironctl install --set node.imageCacheDir=/var/lib/kairon-node/image-cache` does the Helm step without a `helm` binary (add the same `fluxvm.tokenSecretName` setting if you made a token). Without Helm or a laptop toolchain, `./scripts/deploy-remote.sh user@host --remote-build --with-controller --with-ui --with-console` builds on the host and installs systemd services. It does not set up their cluster access: also pass `--apply-crds --apply-rbac` and `--kube-url`, `--kube-token` and `--kube-ca`, or the services keep restarting and `--self-test` fails ([all flags](docs/getting-started.md#fastest-path)).

**Other platforms.** `kaironctl-linux-arm64` and `kairon_darwin_{amd64,arm64}.tar.gz` (the `kubectl kairon` plugin) are on the [release page](https://github.com/zyvorai/zyvor-kairon/releases/tag/v0.11.0); verify downloads against the release's `SHA256SUMS`. To build from source instead, run `go build -o kaironctl ./cmd/kaironctl` in a checkout. `kubectl krew install kairon` is not available until a manifest is merged into the public Krew index; see [CLI](docs/CLI.md#install-via-krew) for the custom-index and release-manifest routes. Images are `ghcr.io/zyvorai/kairon-{controller,node,ui,csi-node,csi-controller,mcp}`, signed with cosign, with SBOM attestations.

**Dashboard login.** The dashboard is off by default (`ui.enabled=false`). From `0.10.11` enabling it seeds `admin` with a random password (charts `0.9.0` to `0.10.6` seed the well-known `Admin@321` unless `ui.auth.wellKnownDefault=false`, and an upgrade keeps the stored password):

```bash
helm upgrade kairon oci://ghcr.io/zyvorai/charts/kairon --version 0.11.0 -n kairon-system \
  --reset-then-reuse-values --set ui.enabled=true
```

Read the password (user name `admin`):

```bash
kubectl -n kairon-system get secret kairon-ui-session -o jsonpath='{.data.defaultAdminPassword}' | base64 -d; echo
```

Reach the dashboard with `kubectl -n kairon-system port-forward svc/kairon-ui 18082:18082` and open `https://127.0.0.1:18082`. With `scripts/deploy-remote.sh --with-ui` (no Helm) the password is random too; on that host run `sudo grep '^KAIRON_UI_DEFAULT_ADMIN_PASSWORD=' /etc/kairon/kairon-ui.env`. Use your own namespace and Secret names if you changed them. [More on reading and rotating the password](docs/getting-started.md#dashboard-password).

### Production profile

Add `-f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v0.11.0/charts/kairon/values-production.yaml` (or `kaironctl install --profile production`) only after creating its prerequisites. Without them the install stops with a message (webhook values) or `kairon-node` pods stay in `ContainerCreating` (migration Secret).

1. **Webhook TLS Secret and CA.** `webhook.tlsSecretName` (a `kubernetes.io/tls` Secret in `kairon-system`) and `webhook.caBundle` (the base64 CA). `scripts/gen-webhook-tls-certs.sh` writes both for a lab; use cert-manager or your own CA with rotation in production, because an expired certificate blocks every Machine write under `failurePolicy: Fail`.
2. **`kairon-migration-tls` Secret** (`ca.crt`, `tls.crt`, `tls.key`; `scripts/gen-migration-mtls-certs.sh`), because the profile sets `migration.enabled: true`. It also sets `migration.dataplaneTls: true`, which only stages certificates for a host-level migration adapter when `migration.adapterHostPath` is set; it does not install the adapter.
3. **CRDs before every upgrade.** Helm applies `crds/` only on first install. `kaironctl upgrade` applies them for you; with plain Helm run `kubectl apply --server-side --force-conflicts -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v0.11.0/deploy/crd.yaml` first and keep your values (`--reset-then-reuse-values`, Helm 3.14 or later).

Run this from a clone of this repository:

```bash
kubectl create namespace kairon-system --dry-run=client -o yaml | kubectl apply -f -
scripts/gen-webhook-tls-certs.sh ./webhook-certs && kubectl apply -f ./webhook-certs/kairon-webhook-tls.secret.yaml
# every VM host as KUBERNETES_NODE_NAME=INTERNAL_IP
scripts/gen-migration-mtls-certs.sh ./migration-certs worker-1=192.0.2.11 worker-2=192.0.2.12
kubectl -n kairon-system create secret generic kairon-migration-tls \
  --from-file=ca.crt=./migration-certs/control-plane/ca.pem \
  --from-file=tls.crt=./migration-certs/control-plane/cert.pem \
  --from-file=tls.key=./migration-certs/control-plane/key.pem
helm upgrade --install kairon oci://ghcr.io/zyvorai/charts/kairon \
  --version 0.11.0 -n kairon-system \
  -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v0.11.0/charts/kairon/values-production.yaml \
  --set node.imageCacheDir=/var/lib/kairon-node/image-cache \
  --set webhook.tlsSecretName=kairon-webhook-tls --set webhook.caBundle="$(cat ./webhook-certs/ca-bundle.b64)"
```

The production profile also turns on namespace isolation and network default-deny. Full steps, including per-node data-plane certificates, upgrade and rollback: [getting started](docs/getting-started.md#evaluation-vs-production) · [upgrade](docs/getting-started.md#upgrade-rollback-and-node-drains).

<details>
<summary><strong>From source, kind, or raw manifests</strong></summary>

```bash
git clone https://github.com/zyvorai/zyvor-kairon.git && cd zyvor-kairon
make docker-build
helm upgrade --install kairon ./charts/kairon -n kairon-system --create-namespace
# or: kaironctl install   (embedded Helm SDK, no helm binary needed)
```

The chart in a checkout asks for images tagged with its own version (`appVersion` in `charts/kairon/Chart.yaml`). If that version is not released yet, the pods stay in `ImagePullBackOff` unless you set the image values. `make docker-build` (needs Docker) builds `ghcr.io/zyvorai/kairon-{controller,node}:dev` locally; to run them, load or push them where your nodes can pull and set `controller.image.*` and `node.image.*`.

Raw manifests (they use the `:latest` images): `kubectl create namespace kairon-system`, then `kubectl apply -f deploy/crd.yaml -f deploy/rbac.yaml -f deploy/controller.yaml -f deploy/node.yaml`, plus `deploy/ui.yaml` for the dashboard and `deploy/rbac-cbt-backup.yaml` only if you enable [incremental S3 backups](docs/guides/machine-backup-incremental.md).

</details>

For the eBPF edge you also need a kernel with BTF and cgroup v2, and `dataplaneMode: ebpf`.

---

## Everyday use

```bash
# Machines
kaironctl create demo2 --image /var/lib/fluxvm/images/ubuntu-24.04.qcow2 --cpu 2 --memory 2Gi --backend qemu
kaironctl console demo               # serial console; `kaironctl vnc demo` for graphics
                                     # both go through the dashboard: set KAIRON_UI_URL (and KAIRON_UI_TOKEN);
                                     # console also needs spec.guestAgent.console on the Machine
kaironctl snapshot demo              # CSI snapshot, filesystem frozen through the guest agent;
                                     # needs PVC-backed spec.volumes (the Quickstart Machine has none)

# Relocate (needs a second node; pick cold or live)
kaironctl migrate demo --strategy cold --target-node worker-2
kaironctl migrate demo --strategy live --target-node worker-2 --mode pre-copy
kaironctl evacuate worker-1 --wait   # add --yes when there is no terminal (scripts, CI)

# See the network from the VM's point of view
# these go through the dashboard: set KAIRON_UI_URL (and KAIRON_UI_TOKEN)
kaironctl network flows demo --limit 20
kaironctl network drops demo
kaironctl network capture demo --seconds 15 --file demo.pcap

# Hand the fleet to an AI agent
kaironctl mcp serve                     # add --allow-write for power, snapshot, capture and claims (audited)
kaironctl agent diagnose machine/demo   # ranked causes; adds a model summary when KAIRON_LLM_URL is set

# Dashboard (HTTPS; self-signed unless ui.tls.secretName is set)
kaironctl ui                            # through the API server, no port-forward
```

Every command: [CLI reference](docs/CLI.md).

---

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

---

## How it fits together

<img src="docs/ux/anim/how-it-works.svg" alt="Animated: clients talk to the Kubernetes API, kairon-controller places Machines, kairon-node reconciles them into FluxVM" width="100%">

```mermaid
flowchart TB
  subgraph clients["Clients"]
    cli["kaironctl / kubectl kairon"]
    dash["Dashboard (HTTPS)"]
    agent["AI agents via MCP"]
  end
  clients --> api["Kubernetes API<br/>Machine, MachineMigration, VirtualNetwork, ..."]
  api <--> ctl["kairon-controller<br/>placement, migration state machine,<br/>quota, IPAM, backup policy"]
  api <--> ui["kairon-ui"]
  api <--> node["kairon-node<br/>one per VM host"]
  node -->|"REST on 127.0.0.1"| flux["FluxVM<br/>QEMU, Cloud Hypervisor,<br/>Firecracker, FluxVM"]
  flux --> kvm["KVM + eBPF edge"]
  node <-->|"mTLS peer"| node2["kairon-node on another host"]
  flux --> s3[("S3 backups")]
```

| Component | Port | Role |
|---|---|---|
| `kairon-controller` | `:32301` health, `:8443` webhook | Placement, migration state machine, fencing, snapshots, quotas and budgets |
| `kairon-node` | `:32302` health, `:9443` mTLS peer, `:8090` console | Per-host agent: FluxVM lifecycle, eBPF policy, live-migration peer, edge Warning events, confidential-capability label |
| `kairon-ui` | `:18082` (HTTPS) | Optional dashboard |
| `kaironctl` | none | CLI and `kubectl kairon` plugin, embedded Helm installer, MCP server |
| FluxVM | `127.0.0.1:7788` | The VMM layer on each host |

Full write-up: [ARCHITECTURE.md](ARCHITECTURE.md) · [docs/architecture.md](docs/architecture.md) · [VM edge](docs/ebpf-edge.md) · [network fabric](docs/network-fabric.md).

---

## Maturity

### Tested in December 2026

One node (k3s, Ubuntu 26.04, KVM), running a build of `main`. It is not a production or multi-node certification, and it is the code released as v0.10.13 ([release notes](RELEASE_NOTES.md)).

| Status | What |
|---|---|
| **Works** | Create a Machine from an OCI image · halt, start, pause, resume, delete · MachineSet scale and delete · VM-state checkpoint save and restore, repeated · disk export of a Halted image-booted Machine (qcow2; the file was not downloaded or checked) · self-test `standard` profile: boot, serial console, stop/start, pause/resume, CPU hot-add, usage and events (network check skipped) · Diagnose · dashboard New machine form and pickers |
| **Experimental** | Everything marked experimental under [Features](#features), plus adaptive live migration and incremental S3 backups. This test promoted none of them |
| **Not yet covered** | Live migration · multi-node and HA · S3 backups and changed-block tracking · CSI disk snapshots · fleet operations · image store · AI assistant and model serving · guest filesystem freeze · packet capture download · SSH and RDP exposure · user roles and SSO · GPU · DR · live fork · backends other than QEMU |

"Not yet covered" means this test did not exercise it. The table under [Overall status](#overall-status) records the project's labels and their earlier evidence.

### Known issues

| Issue | State |
|---|---|
| Agent sandboxes and Firecracker fail on a default install: no guest kernel is present | Open |
| A slow create is cancelled | Fixed on `main` here ([#440](https://github.com/zyvorai/zyvor-kairon/pull/440)) and in FluxVM ([#1082](https://github.com/zyvorai/zyvor-fluxvm/pull/1082)), both needed; not yet re-tested on a host |
| Power actions can take tens of seconds | One cause, a silent guest agent, is fixed on `main` ([#439](https://github.com/zyvorai/zyvor-kairon/pull/439)); not yet re-tested on a host |
| Memory use is under-reported after a checkpoint restore | Open ([details](docs/guides/machine-resource-limits.md)) |

### Overall status

| Area | Status |
|---|---|
| `Machine` lifecycle, MachineSet, instance types, quotas, budgets | Stable |
| Capacity-aware scheduling, node-scoped watches, controller HA | Stable |
| Cold migration and evacuation | Stable |
| Secure live migration and `NeedsRecovery` | Preview, two-host lab run 2026-10-14, both directions on matched QEMU; `NeedsRecovery` drill passed 5 of 6 runs, one unexplained failure; not yet in nightly CI ([COMPATIBILITY](docs/COMPATIBILITY.md)) |
| Adaptive live migration (auto-converge, post-copy switch, zstd) | Experimental, adaptive lab cases passed on a two-host lab 2026-10-14, nightly workflow not yet ([COMPATIBILITY](docs/COMPATIBILITY.md)) |
| eBPF VM edge, flows, drops, capture | Preview, single-host lab green |
| CSI snapshots with guest quiesce | Stable |
| `kairon-ui` with SSO and VNC console | Stable |
| MCP server for AI agents | Preview, CI end-to-end with the official SDK |
| CPU/memory hotplug | Grow-only (QEMU) |

<details>
<summary><strong>Telecom workloads: not telecom-ready.</strong></summary>

The pieces exist (NUMA and CPU pinning, hugepages, topology-aware placement with `spec.topology` and `spec.devices`, VFIO and SR-IOV passthrough on the QEMU backend) and there is tooling around them: `kaironctl create --topology-policy/--hugepage-size/--device`, `kaironctl node topology`, `kaironctl doctor --telecom` (with `--node-ssh` to read the host's isolation, IOMMU, hugepages, governor and PTP devices), the dashboard Machine form's "CPU pinning, hugepages and devices" section and `kaironctl import preflight --audit`. None of it has run on telecom hardware: the only lab host has one socket, no SR-IOV VF and no 1Gi hugepages, so the multi-NUMA, SR-IOV, data-plane, network and upgrade rows are "not run" and the one real-time host check failed on that untuned host. There is no `vhost-user` or multi-queue virtio-net NIC ([gap and design](docs/telecom-dpdk-gap.md)). The plan, drill status and exit criteria are in [docs/telecom-qualification.md](docs/telecom-qualification.md); evidence is in [COMPATIBILITY](docs/COMPATIBILITY.md).

</details>

<details>
<summary><strong>What was actually run.</strong></summary>

Two-host live migration ran on a real lab on 2026-10-14: cold, source failure, controller failover, all three adaptive cases and post-copy source failure pass in both directions on matched QEMU 10.2.1. Plain pre-copy under a heavy write load did not converge, and the `NeedsRecovery` drill passed 5 of 6 runs with one unexplained failure that left a migration in `Adopting`. There is no live + eBPF run and no nightly CI yet, so it stays Preview. v0.10.4 and later were verified by unit tests and CI; see [TEST_REPORT.md](TEST_REPORT.md) for what was run on real hosts. Honest gaps live in [docs/STATUS.md](docs/STATUS.md); what comes next is in [ROADMAP.md](ROADMAP.md).

</details>

**Latest: v0.11.0.** See the [release notes](RELEASE_NOTES.md) for its behaviour changes, upgrade steps and known issues. The published v0.11.0 chart and images have not been installed on a host yet. The v0.10.12 chart and `kaironctl` were installed on a fresh single-node K3s VM and passed `kaironctl selftest --profile standard` (6 passed, 2 skipped). v0.10.13 and v0.10.14 were also installed and passed the `quick` self-test ([what was run](docs/getting-started.md#tested-with-not-minimums)); the `standard` and `full` profiles are not recorded for them. A fresh 0.10.6 install upgraded with `kaironctl upgrade`, with no Machines carried across, passed the `quick` self-test afterwards. Versions 0.10.7 to 0.10.10 were skipped. v0.10.3 fixed the install and upgrade path. v0.10.2's default `helm install` cannot pull its images (it asks for `0.10.2`, the images are tagged `v0.10.2`); upgrade to v0.10.3 or later, or pin the image tags as the [release notes](RELEASE_NOTES.md) describe.

---

## Native macOS

Kairon builds and runs natively on Apple silicon and can schedule Machines onto a Mac through FluxVM's `vz` backend: a Mac registers as a Kubernetes Node, Kairon places Machines by allocatable unified memory, and FluxVM runs them. [Velora](https://github.com/zyvorai/velora) can serve private OpenAI-compatible LLM endpoints on the same hardware.

**Verified** on an Apple M4, macOS 27.2: a Mac registered as a Ready Node, a `vz` Machine scheduled, booted, reached over SSH and deleted. **Not yet verified:** multi-Mac clusters and Thunderbolt RDMA. [macOS guide](docs/macos.md) · [Mac cluster guide](docs/macos-cluster.md) with a multi-Mac example ([`examples/macos-fleet.yaml`](examples/macos-fleet.yaml)).

![A private LLM cluster made of Macs](docs/assets/macos/readme-home-cluster.jpg)

---

## Docs

| Goal | Document |
|---|---|
| Getting started | [docs/getting-started.md](docs/getting-started.md) |
| What ships | [docs/WHAT_SHIPS.md](docs/WHAT_SHIPS.md) |
| CLI | [docs/CLI.md](docs/CLI.md) |
| Architecture | [ARCHITECTURE.md](ARCHITECTURE.md) · [docs/architecture.md](docs/architecture.md) |
| AI agents and MCP | [docs/ai-agents.md](docs/ai-agents.md) · [MCP Registry install](docs/guides/hermes-mcp.md#install-from-the-mcp-registry-oci) |
| Developer ecosystem | [SDKs, templates, CI and integrations](ecosystem/README.md) |
| Status and gaps | [docs/STATUS.md](docs/STATUS.md) |
| Hardware matrix | [docs/COMPATIBILITY.md](docs/COMPATIBILITY.md) |
| Telecom qualification | [docs/telecom-qualification.md](docs/telecom-qualification.md) · [DPDK and vhost-user gap](docs/telecom-dpdk-gap.md) |
| Roadmap | [ROADMAP.md](ROADMAP.md) |
| Security | [SECURITY.md](SECURITY.md) · [OpenSSF](docs/OPENSSF_BEST_PRACTICES.md) |
| Runbooks | [NeedsRecovery](docs/runbook-migration-failures.md) · [relocating a Machine](docs/guides/relocating-a-machine.md) |

## Develop

```bash
make test-race && make cover-check      # Go tests with the race detector, coverage gate
make build smoke                        # binaries and smoke test
cd web && npm ci && npm run dev         # dashboard UI
```

Start with [CONTRIBUTING.md](CONTRIBUTING.md); the dependency rules are in [docs/DEPENDENCIES.md](docs/DEPENDENCIES.md).

## Part of the Zyvor stack

| Product | Role next to Kairon |
|---|---|
| **Kairon** | VMs on Kubernetes, no pod per VM |
| **[FluxVM](https://github.com/zyvorai/zyvor-fluxvm)** | The VMM layer Kairon runs on: QEMU, Cloud Hypervisor, Firecracker and its own hypervisor, eBPF VM edge, sandboxes, fork |
| **[Atlas](https://github.com/zyvorai/zyvor-atlas)** | Storage: `kairon-controller` provisions Machine volumes, snapshots and S3 backups through Atlas |
| **[Machina](https://github.com/zyvorai/zyvor-machina)** | Private cloud on plain Linux + KVM: fleet, HA/DRS, Fleet Cloud, native eBPF, Zyra AI |
| **[GuestKit](https://github.com/zyvorai/zyvor-guestkit)** | Pairs with Kairon: in-guest agent, offline inspection and repair, per-container eBPF policy |

---

## License and support

**Free, with no order** ([Kairon Free Use Addendum](FREE-USE-ADDENDUM.md)): evaluate on any number of nodes for 60 days (no production use), or run up to 3 nodes, production included. This applies where other text here says a paid order is needed.

Kairon is source-available under the **[Zyvor Production Licence v2.0](LICENSE)** (SPDX `LicenseRef-Zyvor-Production-2.0`, also in [LICENSES/](LICENSES/LicenseRef-Zyvor-Production-2.0.txt); see [NOTICE](NOTICE)). Production and any other use needs a commercial licence from Zyvor AI Labs Private Limited: [zyvor.dev/buy](https://zyvor.dev/buy) · [sales@zyvor.dev](mailto:sales@zyvor.dev). A 30-day trial is available on request (a paid evaluation Order at no charge).

**Price:** INR 29,699 per node per year incl. 18% GST in India; US$300 per node per year excl. tax elsewhere. Orders of USD 5,000 or more and quotes are invoiced in USD through Skydo.

**Zyvor Enterprise** adds supported releases, deployment and upgrade guidance, priority incident triage, a named technical contact and 24x7 critical intake, on one Zyvor Support meter per worker node per year: Supported INR 59,999 in India / USD 600 elsewhere, Supported Plus INR 119,999 in India / USD 1,200 elsewhere (INR incl. 18% GST in India; US dollars excl. tax elsewhere). Plans and terms: [docs/SUBSCRIPTION-MODEL.md](docs/SUBSCRIPTION-MODEL.md) · [Pricing](https://zyvor.dev/pricing?utm_source=github&utm_medium=kairon&utm_campaign=readme_license) · [sales@zyvor.dev](mailto:sales@zyvor.dev).

If it helps you, you can donate any amount you like: <https://rzp.io/rzp/utwdYh3>. A donation is voluntary and supports development and maintenance. It is not a purchase: it buys no support, SLA, features, priority or licence, and it is not tax-deductible (Zyvor AI Labs Private Limited is a company, not a charity).

Bugs and feature requests: [GitHub Issues](https://github.com/zyvorai/zyvor-kairon/issues). Report vulnerabilities privately to **security@zyvor.dev** or through [GitHub private vulnerability reporting](https://github.com/zyvorai/zyvor-kairon/security/advisories/new); see [SECURITY.md](SECURITY.md). Contributions: [CONTRIBUTING.md](CONTRIBUTING.md).

<div align="center">

### Ready to retire `virt-launcher`?

[![Book a demo](https://img.shields.io/badge/Book_a_demo-0071e3?style=for-the-badge)](https://zyvor.dev/schedule?utm_source=github&utm_medium=kairon&utm_campaign=readme_footer)
[![30-day PoC](https://img.shields.io/badge/Start_a_30--day_PoC-000000?style=for-the-badge)](https://zyvor.dev/poc?utm_source=github&utm_medium=kairon&utm_campaign=readme_footer)
[![Pricing](https://img.shields.io/badge/Pricing-1d1d1f?style=for-the-badge)](https://zyvor.dev/pricing?utm_source=github&utm_medium=kairon&utm_campaign=readme_footer)
[![Star on GitHub](https://img.shields.io/github/stars/zyvorai/zyvor-kairon?style=for-the-badge&logo=github&label=Star&color=2997ff)](https://github.com/zyvorai/zyvor-kairon)

</div>

<a href="https://www.nvidia.com/en-us/startups/"><img src="https://raw.githubusercontent.com/zyvorai/.github/f6458e5588d4b470199fd32dc8a45fe785273d02/profile/assets/nvidia-inception.svg" width="180" alt="NVIDIA Inception Program"></a>

Zyvor AI Labs is a member of [NVIDIA Inception](https://www.nvidia.com/en-us/startups/).

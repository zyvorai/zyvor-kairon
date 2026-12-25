# Kairon guide

The dashboard, full install paths, everyday commands, architecture, macOS and development.

[Back to the README](https://github.com/zyvorai/zyvor-kairon#readme)

## The dashboard

<div align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="ux/night-01-machines.png">
  <img src="ux/day-01-machines.png" alt="Kairon dashboard: Machines table with the inspector open" width="880">
</picture>
</div>

<table>
<tr>
<td width="33%"><img src="ux/day-00-overview.png" alt="Overview"><br/><sub>Overview: what needs attention comes first</sub></td>
<td width="33%"><img src="ux/day-02-migrations.png" alt="Migrations"><br/><sub>Migrations, with NeedsRecovery surfaced</sub></td>
<td width="33%"><img src="ux/day-09-machines-all-namespaces.png" alt="All-namespaces Machines with bulk actions"><br/><sub>All namespaces, bulk Start/Stop</sub></td>
</tr>
<tr>
<td width="33%"><img src="ux/day-04-nodes.png" alt="Nodes"><br/><sub>Nodes: reserved CPU and memory, and "Will it fit?"</sub></td>
<td width="33%"><img src="ux/day-03-snapshots.png" alt="Snapshots"><br/><sub>Snapshots</sub></td>
<td width="33%"><img src="ux/day-10-restores.png" alt="Restores"><br/><sub>Restores: a snapshot into a new volume</sub></td>
</tr>
</table>

<div align="center">
<img src="ux/clips/pause-undo.gif" alt="Pausing a Machine from the inspector, then pressing Undo" width="720">

<sub>Pause a Machine from the inspector, then take it back with Undo.</sub>
</div>

What it is good at:

- **What needs attention comes first.** The Overview lists failed Machines and migrations waiting in `NeedsRecovery` above the totals.
- **Power actions you can take back.** Pause, Resume, and Stop on a Machine that keeps its disk show an Undo for a few seconds. A Machine without a volume loses what the guest wrote to disk when it stops, so Stop asks first and offers no Undo there; Halt keeps the disk.
- **"Will it fit?"** On Nodes, enter vCPUs and memory to see which nodes can take a Machine. A size it cannot read is explained beside the question and the reserved columns stay.
- **Errors that name the field.** The scheduling priority, an agent session's TTL and the backup-policy fields say what is wrong in the form's own words, not as a decoding error.
- **Everything else you operate:** Machines, migrations, snapshots, restores, Storage (Atlas), pools and claims, images, backups, the Network panel, a self-test page and an in-browser VNC console, over HTTPS with SSO or per-operator accounts.

[Dashboard guide](guides/kairon-ui-dashboard.md) · [gallery](https://zyvorai.github.io/zyvor-kairon/gallery). Screenshots and clips come from the sample-data stack in [`docs/ux`](ux/README.md), not a lab cluster.

---

> **Licence: an Order comes first.** Kairon is source-available under the [Zyvor Production Licence v2.0](https://github.com/zyvorai/zyvor-kairon/blob/main/LICENSE).
> Under the [Free Use Addendum](https://github.com/zyvorai/zyvor-kairon/blob/main/FREE-USE-ADDENDUM.md), you
> may evaluate for 60 days on any number of nodes (no production use) and use up to 3 nodes, production
> included, without an Order; beyond that, subject to its terms (section 2), a paid Order is required. FluxVM is covered by the same licence. See [NOTICE](https://github.com/zyvorai/zyvor-kairon/blob/main/NOTICE).

## Quickstart

**Install the dependencies in one step** (Debian or Ubuntu; uses `sudo`):

```bash
git clone https://github.com/zyvorai/zyvor-kairon.git && cd zyvor-kairon
./scripts/install-deps.sh
```

It installs git, openssl, make, gcc, Python 3, Go, Node 22, Helm and kubectl; tools that are already new enough are left alone, and downloads are checked against their published SHA-256. It does not create a Kubernetes cluster or install FluxVM. Installing more than one Zyvor product? See [Install the whole stack](guides/install-the-stack.md).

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

Then add `--set fluxvm.tokenSecretName=fluxvm-token` to the install command below. Without it, FluxVM answers `401` and Machines get the reason `FluxVMAuthRequired`. Several VM hosts, or `kubectl` elsewhere: [FluxVM authentication](guides/fluxvm-authentication.md).

Then install. The chart's defaults are the **evaluation** profile:

```bash
kubectl label node worker-1 kairon.zyvor.dev/capable=true

helm upgrade --install kairon oci://ghcr.io/zyvorai/charts/kairon \
  --version 0.10.14 -n kairon-system --create-namespace \
  --set node.imageCacheDir=/var/lib/kairon-node/image-cache

# kaironctl, checked against the release's checksums (x86_64 Linux)
V=v0.10.14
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

A cloud image has no password: without `--ssh-key` (or other cloud-init settings) there is nothing to log in with. The key goes to a user named `cloud` unless you pass `--user`, so on the VM host: `ssh -p 2222 cloud@127.0.0.1` (a first boot can take a minute before SSH answers). With current FluxVM a user-mode guest has no outbound network, and its forwarded ports answer only on the node itself, until you set an [egress policy](guides/machine-egress.md).

Then check it:

```bash
kaironctl doctor      # control plane, nodes, CRDs, Helm release; it does not call FluxVM, so a bad token shows on Machines, not here
kaironctl selftest    # boots a tiny CirrOS VM and checks power, pause, CPU hot-add and more
                      # --profile full adds disk and NIC hot-add, snapshot restore, fork and cold migration
```

`kaironctl install --set node.imageCacheDir=/var/lib/kairon-node/image-cache` does the Helm step without a `helm` binary (add the same `fluxvm.tokenSecretName` setting if you made a token). Without Helm or a laptop toolchain, `./scripts/deploy-remote.sh user@host --remote-build --with-controller --with-ui --with-console` builds on the host and installs systemd services. It does not set up their cluster access: also pass `--apply-crds --apply-rbac` and `--kube-url`, `--kube-token` and `--kube-ca`, or the services keep restarting and `--self-test` fails ([all flags](getting-started.md#fastest-path)).

**Other platforms.** `kaironctl-linux-arm64` and `kairon_darwin_{amd64,arm64}.tar.gz` (the `kubectl kairon` plugin) are on the [release page](https://github.com/zyvorai/zyvor-kairon/releases/tag/v0.10.14); verify downloads against the release's `SHA256SUMS`. To build from source instead, run `go build -o kaironctl ./cmd/kaironctl` in a checkout. `kubectl krew install kairon` is not available until a manifest is merged into the public Krew index; see [CLI](CLI.md#install-via-krew) for the custom-index and release-manifest routes. Images are `ghcr.io/zyvorai/kairon-{controller,node,ui,csi-node,csi-controller,mcp}`, signed with cosign, with SBOM attestations.

**Dashboard login.** The dashboard is off by default (`ui.enabled=false`). From `0.10.11` enabling it seeds `admin` with a random password (charts `0.9.0` to `0.10.6` seed the well-known `Admin@321` unless `ui.auth.wellKnownDefault=false`, and an upgrade keeps the stored password):

```bash
helm upgrade kairon oci://ghcr.io/zyvorai/charts/kairon --version 0.10.14 -n kairon-system \
  --reset-then-reuse-values --set ui.enabled=true
```

Read the password (user name `admin`):

```bash
kubectl -n kairon-system get secret kairon-ui-session -o jsonpath='{.data.defaultAdminPassword}' | base64 -d; echo
```

Reach the dashboard with `kubectl -n kairon-system port-forward svc/kairon-ui 18082:18082` and open `https://127.0.0.1:18082`. With `scripts/deploy-remote.sh --with-ui` (no Helm) the password is random too; on that host run `sudo grep '^KAIRON_UI_DEFAULT_ADMIN_PASSWORD=' /etc/kairon/kairon-ui.env`. Use your own namespace and Secret names if you changed them. [More on reading and rotating the password](getting-started.md#dashboard-password).

### Production profile

Add `-f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v0.10.14/charts/kairon/values-production.yaml` (or `kaironctl install --profile production`) only after creating its prerequisites. Without them the install stops with a message (webhook values) or `kairon-node` pods stay in `ContainerCreating` (migration Secret).

1. **Webhook TLS Secret and CA.** `webhook.tlsSecretName` (a `kubernetes.io/tls` Secret in `kairon-system`) and `webhook.caBundle` (the base64 CA). `scripts/gen-webhook-tls-certs.sh` writes both for a lab; use cert-manager or your own CA with rotation in production, because an expired certificate blocks every Machine write under `failurePolicy: Fail`.
2. **`kairon-migration-tls` Secret** (`ca.crt`, `tls.crt`, `tls.key`; `scripts/gen-migration-mtls-certs.sh`), because the profile sets `migration.enabled: true`. It also sets `migration.dataplaneTls: true`, which only stages certificates for a host-level migration adapter when `migration.adapterHostPath` is set; it does not install the adapter.
3. **CRDs before every upgrade.** Helm applies `crds/` only on first install. `kaironctl upgrade` applies them for you; with plain Helm run `kubectl apply --server-side --force-conflicts -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v0.10.14/deploy/crd.yaml` first and keep your values (`--reset-then-reuse-values`, Helm 3.14 or later).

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
  --version 0.10.14 -n kairon-system \
  -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v0.10.14/charts/kairon/values-production.yaml \
  --set node.imageCacheDir=/var/lib/kairon-node/image-cache \
  --set webhook.tlsSecretName=kairon-webhook-tls --set webhook.caBundle="$(cat ./webhook-certs/ca-bundle.b64)"
```

The production profile also turns on namespace isolation and network default-deny. Full steps, including per-node data-plane certificates, upgrade and rollback: [getting started](getting-started.md#evaluation-vs-production) · [upgrade](getting-started.md#upgrade-rollback-and-node-drains).

<details>
<summary><strong>From source, kind, or raw manifests</strong></summary>

```bash
git clone https://github.com/zyvorai/zyvor-kairon.git && cd zyvor-kairon
make docker-build
helm upgrade --install kairon ./charts/kairon -n kairon-system --create-namespace
# or: kaironctl install   (embedded Helm SDK, no helm binary needed)
```

The chart in a checkout asks for images tagged with its own version (`appVersion` in `charts/kairon/Chart.yaml`). If that version is not released yet, the pods stay in `ImagePullBackOff` unless you set the image values. `make docker-build` (needs Docker) builds `ghcr.io/zyvorai/kairon-{controller,node}:dev` locally; to run them, load or push them where your nodes can pull and set `controller.image.*` and `node.image.*`.

Raw manifests (they use the `:latest` images): `kubectl create namespace kairon-system`, then `kubectl apply -f deploy/crd.yaml -f deploy/rbac.yaml -f deploy/controller.yaml -f deploy/node.yaml`, plus `deploy/ui.yaml` for the dashboard and `deploy/rbac-cbt-backup.yaml` only if you enable [incremental S3 backups](guides/machine-backup-incremental.md).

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

Every command: [CLI reference](CLI.md).

---

## How it fits together

<img src="ux/anim/how-it-works.svg" alt="Animated: clients talk to the Kubernetes API, kairon-controller places Machines, kairon-node reconciles them into FluxVM" width="100%">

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

Full write-up: [ARCHITECTURE.md](https://github.com/zyvorai/zyvor-kairon/blob/main/ARCHITECTURE.md) · [docs/architecture.md](architecture.md) · [VM edge](ebpf-edge.md) · [network fabric](network-fabric.md).

---

## Native macOS

Kairon builds and runs natively on Apple silicon and can schedule Machines onto a Mac through FluxVM's `vz` backend: a Mac registers as a Kubernetes Node, Kairon places Machines by allocatable unified memory, and FluxVM runs them. [Velora](https://github.com/zyvorai/velora) can serve private OpenAI-compatible LLM endpoints on the same hardware.

**Verified** on an Apple M4, macOS 27.2: a Mac registered as a Ready Node, a `vz` Machine scheduled, booted, reached over SSH and deleted. **Not yet verified:** multi-Mac clusters and Thunderbolt RDMA. [macOS guide](macos.md) · [Mac cluster guide](macos-cluster.md) with a multi-Mac example ([`examples/macos-fleet.yaml`](https://github.com/zyvorai/zyvor-kairon/blob/main/examples/macos-fleet.yaml)).

![A private LLM cluster made of Macs](assets/macos/readme-home-cluster.jpg)

---

## Docs

| Goal | Document |
|---|---|
| Getting started | [docs/getting-started.md](getting-started.md) |
| What ships | [docs/WHAT_SHIPS.md](WHAT_SHIPS.md) |
| CLI | [docs/CLI.md](CLI.md) |
| Architecture | [ARCHITECTURE.md](https://github.com/zyvorai/zyvor-kairon/blob/main/ARCHITECTURE.md) · [docs/architecture.md](architecture.md) |
| AI agents and MCP | [docs/ai-agents.md](ai-agents.md) · [MCP Registry install](guides/hermes-mcp.md#install-from-the-mcp-registry-oci) |
| Developer ecosystem | [SDKs, templates, CI and integrations](https://github.com/zyvorai/zyvor-kairon/blob/main/ecosystem/README.md) |
| Status and gaps | [docs/STATUS.md](STATUS.md) |
| Hardware matrix | [docs/COMPATIBILITY.md](COMPATIBILITY.md) |
| Telecom qualification | [docs/telecom-qualification.md](telecom-qualification.md) · [DPDK and vhost-user gap](telecom-dpdk-gap.md) |
| Roadmap | [ROADMAP.md](https://github.com/zyvorai/zyvor-kairon/blob/main/ROADMAP.md) |
| Security | [SECURITY.md](https://github.com/zyvorai/zyvor-kairon/blob/main/SECURITY.md) · [OpenSSF](OPENSSF_BEST_PRACTICES.md) |
| Runbooks | [NeedsRecovery](runbook-migration-failures.md) · [relocating a Machine](guides/relocating-a-machine.md) |

## Develop

```bash
make test-race && make cover-check      # Go tests with the race detector, coverage gate
make build smoke                        # binaries and smoke test
cd web && npm ci && npm run dev         # dashboard UI
```

Start with [CONTRIBUTING.md](https://github.com/zyvorai/zyvor-kairon/blob/main/CONTRIBUTING.md); the dependency rules are in [docs/DEPENDENCIES.md](DEPENDENCIES.md).

## Part of the Zyvor stack

| Product | Role next to Kairon |
|---|---|
| **Kairon** | VMs on Kubernetes, no pod per VM |
| **[FluxVM](https://github.com/zyvorai/zyvor-fluxvm)** | The VMM layer Kairon runs on: QEMU, Cloud Hypervisor, Firecracker and its own hypervisor, eBPF VM edge, sandboxes, fork |
| **[Atlas](https://github.com/zyvorai/zyvor-atlas)** | Storage: `kairon-controller` provisions Machine volumes, snapshots and S3 backups through Atlas |
| **[Machina](https://github.com/zyvorai/zyvor-machina)** | Private cloud on plain Linux + KVM: fleet, HA/DRS, Fleet Cloud, native eBPF, Zyra AI |
| **[GuestKit](https://github.com/zyvorai/zyvor-guestkit)** | Pairs with Kairon: in-guest agent, offline inspection and repair, per-container eBPF policy |

---

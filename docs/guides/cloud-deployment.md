# Deploy Kairon on AWS, Google Cloud and Azure

> **Status: written, not run on any cloud.** No cloud account was used to write this page. Nothing here has created
> a node pool, booted a Machine on a cloud instance or served a request from a cloud load balancer. What has run:
> the chart and the example values render with `helm lint` and `helm template`, and the new code (the guest
> metadata guard in `kairon-node`, the cloud checks in `kaironctl doctor`) has unit tests against fakes. Everything
> marked **[verify]** is written from memory of vendor documentation or from reasoning, and must be checked against
> the vendor's current pages and a real cluster before you rely on it. See [What is proven](#what-is-proven).

Kairon runs Machines (VMs) on Kubernetes nodes through FluxVM. On a cloud the question is the same as anywhere
else: which nodes have `/dev/kvm`, and is FluxVM running on them. The cloud-specific work is picking instance
types, getting FluxVM onto managed nodes, and not letting a guest reach the cloud's metadata service.

The cloud-level design (nested virtualization by vendor, security model, cost) is in the FluxVM repository under
`docs/cloud/` ([zyvor-fluxvm](https://github.com/zyvorai/zyvor-fluxvm)): `running-on-clouds.md`,
`products/kairon.md` and `security-and-cost.md`. OpenTofu modules for one KVM host per cloud (k3s, FluxVM and
optionally Kairon) are under `deploy/cloud/` there, also never applied.

Example values for the chart: [`charts/kairon/examples/values-eks.yaml`](https://github.com/zyvorai/zyvor-kairon/blob/main/charts/kairon/examples/values-eks.yaml),
[`values-gke.yaml`](https://github.com/zyvorai/zyvor-kairon/blob/main/charts/kairon/examples/values-gke.yaml) and
[`values-aks.yaml`](https://github.com/zyvorai/zyvor-kairon/blob/main/charts/kairon/examples/values-aks.yaml).

## What Kairon needs from a cluster

| Need | Why | On a cloud |
|---|---|---|
| Nodes with `/dev/kvm` | FluxVM's backends (QEMU, Cloud Hypervisor, Firecracker) all need KVM | An instance family that offers nested virtualization, or bare metal. A node without it cannot run a Machine |
| FluxVM running **on each KVM node**, as a host service | `kairon-node` talks to FluxVM at `http://127.0.0.1:7788` (`node.fluxvmURL`). The chart does not install FluxVM and a pod cannot provide it | Managed node pools need FluxVM put on the node at boot (user data, a custom image or a node-bootstrap script). See [FluxVM on the node](#fluxvm-on-the-node) |
| A Linux image you control | FluxVM needs a normal systemd host: Ubuntu 24.04 is what the docs use | Use Ubuntu node images. Container-optimized or immutable node images (Bottlerocket, COS, Flatcar) are untested; **[verify]** before choosing one |
| Privileged host-network DaemonSet | `kairon-node` runs `hostNetwork: true` and reads host directories | Allowed by default on EKS, GKE Standard and AKS. **GKE Autopilot does not allow it**; Pod Security admission or policy engines can also block it **[verify]** |
| A node label and a taint for the KVM pool | Keep `kairon-node` on KVM nodes and ordinary workloads off them | `kairon.zyvor.dev/capable=true` (the scheduler's label) and `kairon.zyvor.dev/kvm=true` (this page's pool label) plus a taint, see [Labels and taints](#labels-and-taints) |
| Node-to-node ports | Migration (`9443`), console relay (`8090`), health (`32302`) | Security group, firewall or NSG rules inside the cluster network, never public. See [Network](#network) |
| Storage classes | The dashboard image store, and optionally PVC-backed Machine disks | `gp3`, `pd-ssd`, `managed-csi-premium`; see [Storage](#storage) |
| A way to reach the dashboard | `kairon-ui` serves HTTPS on `18082` | Ingress with cert-manager, see [Exposing the dashboard](#exposing-the-dashboard) |

Kairon **does not add nodes**. `MachineAutoscaler` and `MachineSet` scale Machines, not hosts. A Machine that
needs more capacity than the pool has stays `Pending`; growing the pool is your cloud autoscaler's or your own
job.

### Managed Kubernetes or k3s on a cloud VM

| | Managed (EKS, GKE, AKS) | k3s on a cloud VM |
|---|---|---|
| What the docs and tests have used | Never | k3s on Ubuntu, one node, and a two-host lab; the single-node lab reports "nested KVM worked" without naming the hypervisor |
| KVM | Needs a node pool option or instance family that exposes it **[verify per cloud]** | You choose the instance and its options |
| FluxVM on the node | You bootstrap it into the pool | You install it, as in [install-the-stack.md](install-the-stack.md) |
| Operations | The cloud upgrades the control plane | You upgrade k3s |

Start with k3s on one cloud VM. The OpenTofu modules in the FluxVM repository (`deploy/cloud/`) do that: one VM
with nested virtualization, FluxVM and k3s. Then install Kairon with the
[production steps](../getting-started.md#evaluation-vs-production) and the cloud values below. Move to a managed
pool only after that works.

## FluxVM on the node

On every KVM node, before the Kairon chart is useful:

1. Install FluxVM as a host service. FluxVM's own cloud-init file
   (`deploy/cloud-init/fluxvm.yaml` in the FluxVM repository) pulls a signed release from a mirror; the
   [install-the-stack](install-the-stack.md#1-fluxvm-on-each-vm-host) page builds it from source. Either way the
   node answers `curl -i http://127.0.0.1:7788/readyz` with `200`.
2. Create the image cache directory owned by UID 65532 (below).
3. Give FluxVM a token and Kairon the matching Secret (below).

On a managed pool, "on the node" means user data, a launch template script, a startup script or a custom image.
Do not bake the FluxVM join token into an image, and clear `/etc/machine-id` in any golden image (FluxVM's
rollout wave is chosen from it).

### FluxVM token Secret ordering

If FluxVM has any `[[auth.tokens]]`, `[[auth.users]]` or OIDC entry it requires a token on every request,
including requests from `kairon-node` on loopback. [fluxvm-authentication.md](fluxvm-authentication.md) has the
details. The order matters on a cloud, where nodes come and go:

1. Put the token in each node's FluxVM config **before** `kairon-node` starts there (user data or your secret
   store; never an image).
2. Create the Secret in the release namespace **before** `helm install`:

   ```bash
   kubectl create namespace kairon-system
   kubectl -n kairon-system create secret generic fluxvm-token --from-file=token=./fluxvm-token.txt
   ```

3. Install the chart with `fluxvm.tokenSecretName=fluxvm-token` (already in the example values). The chart never
   creates the Secret. Until it exists, `kairon-node` pods stay in `ContainerCreating`.
4. Use Kairon and chart `0.10.14` or later. Earlier versions ignore `fluxvm.tokenSecretName` silently, and every
   FluxVM call then returns `401` while `kaironctl doctor` can still look healthy for the node.

A node added later by the pool autoscaler gets the token from its user data, so the token is the same on every
node. To rotate it, change each node's FluxVM config and the Secret; `kairon-node` re-reads the mounted token file
when the Secret changes (see [fluxvm-authentication.md](fluxvm-authentication.md)).

## Labels and taints

| Where | Key | Value | Meaning |
|---|---|---|---|
| node | `kairon.zyvor.dev/capable` | `true` | The scheduler places Machines here and `kairon-node` runs here (chart default `node.nodeSelector`) |
| node | `kairon.zyvor.dev/kvm` | `true` | This page's convention for "the pool was created with KVM". `kaironctl doctor` reads it; nothing probes `/dev/kvm` to set it, so it is a statement by whoever made the pool |
| node taint | `kairon.zyvor.dev/kvm=true` | `NoSchedule` | Keeps ordinary pods off the pool |

Set them in the node pool definition, not by hand, so a replaced node comes back labelled and tainted. The chart
needs matching values (the example files have them):

```yaml
node:
  nodeSelector:
    kairon.zyvor.dev/capable: "true"
    kairon.zyvor.dev/kvm: "true"
  tolerations:
    - {key: kairon.zyvor.dev/kvm, operator: Equal, value: "true", effect: NoSchedule}
```

`node.tolerations` (and `tolerations` on `controller`, `ui`, `csiNode` and `csiController`) are new in this
release; before it the chart had no way to schedule `kairon-node` onto a tainted pool. The controller and the
dashboard do not need KVM: leave them off the KVM pool. If you use Kairon's own CSI (`csiNode.enabled`), give
`csiNode` the same `nodeSelector` and `tolerations`.

## Node pool recipes

Every command and block below is **unverified**. Flags, field names, instance families and availability change;
check each against the vendor's current documentation first. They create billable resources.

Instance choice is a product constraint. Vendors list which families offer nested virtualization and change
those lists, so check the vendor page for your region and size, or use bare metal. The FluxVM cloud design page
(`docs/cloud/running-on-clouds.md`) records what the vendor documents said when it was written; do not size
anything from it.

### AWS (EKS)

Nested virtualization on a virtualized EC2 instance is, per the vendor API reference, an option on selected
8th-generation Intel families (c8i, m8i, r8i) **[verify]**. Bare metal (`*.metal`) always has `/dev/kvm`, at a
different price shape. With a managed node group the nested-virtualization option has to come through a launch
template **[verify]** that your eksctl or provider version can set.

`eksctl`, bare metal (simplest to reason about):

```yaml
# kvm-nodegroup.yaml, used with: eksctl create nodegroup -f kvm-nodegroup.yaml        [unverified]
apiVersion: eksctl.io/v1alpha5
kind: ClusterConfig
metadata: {name: CLUSTER, region: REGION}
managedNodeGroups:
  - name: kairon-kvm
    amiFamily: Ubuntu2404                 # [verify] supported by your eksctl and EKS version
    instanceType: m5.metal                # bare metal: /dev/kvm without nested virtualization. [verify] size and region
    minSize: 1
    maxSize: 3
    desiredCapacity: 1
    volumeSize: 300
    volumeType: gp3
    privateNetworking: true
    labels: {kairon.zyvor.dev/capable: "true", kairon.zyvor.dev/kvm: "true"}
    taints:
      - {key: kairon.zyvor.dev/kvm, value: "true", effect: NoSchedule}
    preBootstrapCommands:
      # Install FluxVM, then: install -d -o 65532 -g 65532 /var/lib/kairon-node/image-cache
      # See "FluxVM on the node". The join token comes from your secret store.
      - "echo replace with the FluxVM bootstrap"
```

OpenTofu, nested virtualization through a launch template **[verify]** that `cpu_options.nested_virtualization`
exists in your AWS provider version (the FluxVM repository's module uses it and requires provider `>= 6.0`):

```hcl
resource "aws_launch_template" "kvm" {
  name_prefix   = "kairon-kvm-"
  image_id      = var.ubuntu_eks_ami          # an EKS-compatible Ubuntu AMI for your Kubernetes version
  instance_type = "m8i.2xlarge"               # [verify] family, size, region
  cpu_options { nested_virtualization = "enabled" }   # [verify] argument and family support
  user_data     = base64encode(file("kvm-user-data.sh"))  # EKS bootstrap plus FluxVM install
  block_device_mappings {
    device_name = "/dev/sda1"
    ebs { volume_size = 300, volume_type = "gp3", encrypted = true }
  }
  metadata_options {                          # hardened instance metadata, see the metadata section
    http_tokens                 = "required"
    http_put_response_hop_limit = 1
  }
}

resource "aws_eks_node_group" "kvm" {
  cluster_name    = var.cluster_name
  node_group_name = "kairon-kvm"
  node_role_arn   = var.node_role_arn
  subnet_ids      = var.private_subnet_ids
  scaling_config { min_size = 1, max_size = 3, desired_size = 1 }
  launch_template { id = aws_launch_template.kvm.id, version = aws_launch_template.kvm.latest_version }
  labels = { "kairon.zyvor.dev/capable" = "true", "kairon.zyvor.dev/kvm" = "true" }
  taint { key = "kairon.zyvor.dev/kvm", value = "true", effect = "NO_SCHEDULE" }
}
```

Storage classes: EKS clusters normally have `gp2` as the default; `gp3` needs the EBS CSI driver add-on and a
StorageClass you create **[verify]**:

```yaml
apiVersion: storage.k8s.io/v1
kind: StorageClass
metadata: {name: gp3}
provisioner: ebs.csi.aws.com
parameters: {type: gp3}
volumeBindingMode: WaitForFirstConsumer
allowVolumeExpansion: true
```

### Google Cloud (GKE Standard)

GKE Autopilot cannot run `kairon-node` (privileged host-network pods). Use Standard. Nested virtualization on
GCP has restrictions on machine series, CPU platform and OS images, and an organization policy can forbid it
**[verify]** the current "nested virtualization" pages for the series and the flag.

```bash
# [unverified] Node pool with nested virtualization, labels and a taint.
gcloud container node-pools create kairon-kvm \
  --cluster CLUSTER --location REGION_OR_ZONE \
  --machine-type n2-standard-8 \
  --image-type UBUNTU_CONTAINERD \
  --enable-nested-virtualization \
  --min-cpu-platform "Intel Cascade Lake" \
  --disk-type pd-ssd --disk-size 300 \
  --num-nodes 1 \
  --node-labels kairon.zyvor.dev/capable=true,kairon.zyvor.dev/kvm=true \
  --node-taints kairon.zyvor.dev/kvm=true:NoSchedule \
  --metadata-from-file startup-script=kvm-startup.sh
```

`kvm-startup.sh` installs FluxVM and creates the image cache directory (see
[FluxVM on the node](#fluxvm-on-the-node)). GKE's `--enable-nested-virtualization` flag, whether
`--min-cpu-platform` is accepted together with it, and whether a startup script runs before the node registers
are all **[verify]**.

OpenTofu **[verify]** every argument:

```hcl
resource "google_container_node_pool" "kvm" {
  name       = "kairon-kvm"
  cluster    = var.cluster_id
  node_count = 1
  node_config {
    machine_type = "n2-standard-8"
    image_type   = "UBUNTU_CONTAINERD"
    disk_type    = "pd-ssd"
    disk_size_gb = 300
    min_cpu_platform = "Intel Cascade Lake"
    advanced_machine_features {
      threads_per_core             = 2
      enable_nested_virtualization = true
    }
    labels = { "kairon.zyvor.dev/capable" = "true", "kairon.zyvor.dev/kvm" = "true" }
    taint {
      key    = "kairon.zyvor.dev/kvm"
      value  = "true"
      effect = "NO_SCHEDULE"
    }
    metadata = {
      "startup-script"         = file("kvm-startup.sh")
      "disable-legacy-endpoints" = "true"
    }
  }
}
```

Storage: `pd-ssd` as a StorageClass you create (shown in
[`values-gke.yaml`](https://github.com/zyvorai/zyvor-kairon/blob/main/charts/kairon/examples/values-gke.yaml)),
or `premium-rwo` if your cluster ships it **[verify]**.

### Azure (AKS)

Nested virtualization depends on the VM size series and the security type; Trusted Launch is reported as
incompatible and the size page for each series is the authority **[verify]**. The default AKS node OS is not
Ubuntu on every path, and a custom script extension or a node image of your own is how FluxVM gets on the node
**[verify]**.

```bash
# [unverified] A user node pool for KVM.
az aks nodepool add \
  --resource-group RG --cluster-name CLUSTER --name kaironkvm \
  --node-vm-size Standard_D8s_v5 \
  --os-sku Ubuntu \
  --node-count 1 \
  --node-osdisk-size 300 --node-osdisk-type Managed \
  --labels kairon.zyvor.dev/capable=true kairon.zyvor.dev/kvm=true \
  --node-taints kairon.zyvor.dev/kvm=true:NoSchedule \
  --mode User
```

The Azure CLI flags above are the common ones; confirm `--os-sku Ubuntu`, the security type options and how to
run the FluxVM bootstrap on pool nodes (VMSS custom script extension, or a privileged installer DaemonSet you
write) **[verify]**.

OpenTofu **[verify]**:

```hcl
resource "azurerm_kubernetes_cluster_node_pool" "kvm" {
  name                  = "kaironkvm"
  kubernetes_cluster_id = var.aks_id
  vm_size               = "Standard_D8s_v5"     # [verify] nested virtualization on this series and region
  node_count            = 1
  os_sku                = "Ubuntu"
  os_disk_size_gb       = 300
  mode                  = "User"
  node_labels           = { "kairon.zyvor.dev/capable" = "true", "kairon.zyvor.dev/kvm" = "true" }
  node_taints           = ["kairon.zyvor.dev/kvm=true:NoSchedule"]
}
```

Storage: `managed-csi-premium` (Premium SSD) ships with AKS **[verify]**.

### k3s on a cloud VM

The simplest path, and the one with prior evidence. Use a nested-virtualization instance (or bare metal), Ubuntu
24.04, FluxVM, then k3s, then label the node:

```bash
kubectl label node NODE kairon.zyvor.dev/capable=true kairon.zyvor.dev/kvm=true
sudo install -d -o 65532 -g 65532 /var/lib/kairon-node/image-cache
```

On a single-node k3s there is no pool to taint; skip the taint and tolerations. k3s sets the node
`instance-type` label to `k3s`, so `kaironctl doctor` cannot show the cloud instance type there unless a cloud
controller manager sets `providerID` and the standard labels.

## Storage

| Use | Setting | AWS | GCP | Azure |
|---|---|---|---|---|
| Dashboard image store (`kaironctl image upload`) | `ui.imageStore.enabled`, `ui.imageStore.storageClassName` | `gp3` | `pd-ssd` | `managed-csi-premium` |
| Image cache | `node.imageCacheDir` (a host directory, not a PVC) | node root or data volume | node boot disk or local SSD | node OS disk or ephemeral disk |
| Machine boot disks from the cloud's block storage | `node.thirdPartyCSIDrivers` | `ebs.csi.aws.com` | `pd.csi.storage.gke.io` | `disk.csi.azure.com` |

Notes:

- The **image cache** is a directory on the node's filesystem, keyed by image digest. It dies with the node, which
  is acceptable (it is a cache), but size the node disk for the images you import and note that a replaced node
  starts empty.
- **Cloud block volumes as Machine boot disks are untested.** `kairon-node` can act as a CSI client for a
  third-party driver ([machine-storage-thirdparty-csi.md](machine-storage-thirdparty-csi.md)), and these drivers
  need an attach step (`VolumeAttachment`) which it supports; no live EBS, Persistent Disk or Azure Disk run has
  happened. The socket paths in the example values are **[verify]**, and on a managed cluster the vendor's node
  plugin may not put its socket where `kairon-node` can reach it. Boot disks that are plain files on node storage
  are the tested path.
- **Snapshots** through `VolumeSnapshot` classes against cloud disks, and cross-node resume of a hibernated
  Machine, are untested **[verify per cloud]**. Local instance storage is fast and **disappears with the
  instance**; network volumes persist and bill while they exist.
- A volume or disk is zonal. A Machine's disk and the node it runs on must be in the same zone.

### Image cache ownership (UID 65532)

`kairon-node` runs as UID 65532 and `fsGroup` does not apply to `hostPath` volumes, so the directory must exist
on **every** KVM node with that owner, or image pulls fail with a permission error:

```bash
sudo install -d -o 65532 -g 65532 /var/lib/kairon-node/image-cache
```

Do it in the node's bootstrap (user data, startup script, extension), not by hand. The same applies to
`node.exportScratch.hostPath` if you set it. For browser consoles the host must also let UID 65532 reach each
VM's console socket ([install-the-stack.md](install-the-stack.md#1-fluxvm-on-each-vm-host) has the `setfacl`
lines).

## Network

Kairon needs these inside the cluster network. None should be reachable from the internet:

| Port | From | To | When |
|---|---|---|---|
| `7788` | the node itself | FluxVM | always, loopback only (`node.fluxvmURL`). Do not open it |
| `32302` | kubelet, `kaironctl doctor` through the API proxy | `kairon-node` | always, `node.healthPort` |
| `8090` (`console.port`) | `kairon-ui` pods | `kairon-node` | `console.enabled`; a bearer-token relay to VM consoles and guest exec |
| `9443` (`migration.port`) | KVM node | KVM node | `migration.enabled`, mTLS |
| FluxVM migration data ports | KVM node | KVM node | live migration. **Unexamined on clouds**: cold migration is the safer first claim |
| `8443` (`webhook.port`) | cluster API server | `kairon-controller` pod | `webhook.enabled`. Private GKE clusters and similar need a firewall rule from the control plane **[verify]** |
| `18082` | ingress controller | `kairon-ui` | always for the dashboard |

On every cloud, security groups, firewall rules and NSGs for the node pool must allow node-to-node traffic on the
migration and console ports **[verify]**; overlay and CNI choices affect it. Put the KVM pool in private subnets
with no public address. A managed NAT gateway or Cloud NAT carries egress for image pulls and the registry; it
is billed per hour and byte.

Guests: the default Machine network is user-mode (slirp) NAT through the host. `tap` and `macvtap` modes do not
give a guest an address in the VPC or VNet without extra network interfaces or secondary addresses; treat
VPC-routable guests as a separate design that this page does not cover.

## Guest egress and the metadata endpoint

A guest that can reach the cloud's instance-metadata service reaches it as the host and can read the host's cloud
credentials (instance role, service account or managed identity). That is the first thing to close on a cloud.

| Address | What it is |
|---|---|
| `169.254.169.254` | the metadata service on AWS, GCP, Azure and most others |
| `fd00:ec2::254` | AWS's IPv6 metadata endpoint |
| `168.63.129.16` | Azure's WireServer / platform endpoint |

What Kairon does, and where it stops:

- **Chart default, on.** `node.guestMetadataGuard.enabled=true` makes `kairon-node` run with
  `--guest-deny-cidrs=169.254.169.254/32,fd00:ec2::254/128,168.63.129.16/32`. It adds those CIDRs to
  `denyCidrs` of the VM network policy of **every `tap` or `macvtap` Machine on the node**, whether a
  `MachineNetworkPolicy` selects it or not. A policy already on the VM is kept; only the missing denies are
  added. Change the list with `node.guestMetadataGuard.denyCidrs`; turn it off with
  `node.guestMetadataGuard.enabled=false`.
- The guard adds to `denyCidrs`; it does not remove anything from `allowCidrs`. How FluxVM ranks a deny against an
  allow for the same address is **[verify]**: do not put the metadata addresses in `allowCidrs`.
- **User-mode Machines are not covered by this.** A user-mode guest has no interface the VM policy can attach to
  (FluxVM answers 400). Its egress is `spec.network.egress` ([machine-egress.md](machine-egress.md)): the default
  is loopback only, `allowlist` lists what it may reach, and `open` or `audit` allow the metadata addresses. On a
  cloud do not use `open`; keep allow-list rules narrow and never include `169.254.0.0/16` or `0.0.0.0/0` for
  TCP/80. The guard does not edit those rules.
- **IPv6 needs FluxVM's eBPF dataplane.** If FluxVM refuses a policy because of the IPv6 CIDR, `kairon-node`
  logs a warning and applies the IPv4 denies only.
- **`kairon-node` runs `hostNetwork`**, so a Kubernetes `NetworkPolicy` does not govern it or the guests behind it
  (the chart's own NetworkPolicy templates say the same). The guard is enforced in FluxVM at the VM edge, not by
  the CNI.
- **Also harden the metadata service itself**, in the node pool: on AWS require IMDSv2 with a hop limit of 1
  (`metadata_options` in the launch template above) **[verify]** current guidance; on GKE keep Workload Identity
  on and legacy endpoints off; on AKS restrict access to the instance metadata service **[verify]**. The guard
  is a second layer, not a replacement.
- It is tested with unit tests against a fake FluxVM. It has not been tried against a real FluxVM or a real
  cloud metadata service. To check on a cluster: from a `tap` Machine, `curl -m 3 http://169.254.169.254/` must
  fail, and `kaironctl get networkpolicies` is empty while FluxVM shows the deny (`GET /v1/vms/ID/network/policy`).

## Exposing the dashboard

`kairon-ui` serves HTTPS on `18082` and carries logins and tokens; do not publish it on a public address without
authentication (`ui.auth`, OIDC: [kairon-ui-oidc.md](kairon-ui-oidc.md)). The example values use `ingress-nginx`
behind the cloud's load balancer, with a cert-manager certificate:

1. Install ingress-nginx with the cloud's load-balancer annotations, internal by default and with a source-range
   allow list. The FluxVM repository has `deploy/cloud/helm/ingress-nginx-{aws-nlb,gcp,azure}.yaml` and
   `cert-manager-clusterissuer.yaml` (Let's Encrypt staging), also unverified.
2. Install cert-manager and a ClusterIssuer.
3. Install Kairon with `ui.ingress.*` as in the example (`cert-manager.io/cluster-issuer`, `backend-protocol:
   HTTPS`, WebSocket timeouts for the console, an unlimited body size for image uploads).

The chart has no `ui.service.annotations`, so a bare `ui.service.type=LoadBalancer` cannot carry the
cloud-specific annotations (internal load balancer, health-probe path). GKE's own Ingress needs a Service
annotation for an HTTPS backend, so it is not usable without a chart change. An AWS ALB (annotations on the
Ingress only) and Azure Application Gateway variants are in the example files as comments, **[verify]**.

## Webhook certificate expiry

The admission webhook (`webhook.enabled`, part of the production profile) is called by the cloud's API server
for every Machine, MachineMigration and network-policy write. With `failurePolicy: Fail` an expired serving
certificate blocks all of them.

- `scripts/gen-webhook-tls-certs.sh` makes a **30 day** throwaway certificate by default (`CERT_DAYS`). Do not
  use it in a cloud cluster that lives longer.
- Issue the serving certificate with cert-manager or your own CA with automatic renewal, put the CA in
  `webhook.caBundle`, and alert before expiry (an event or a `Certificate` `notAfter` check).
- The migration data-plane and console certificates have their own lifetimes
  ([runbook-migration-cert-rotation.md](../runbook-migration-cert-rotation.md)); the chart can issue per-node
  data-plane certificates with cert-manager (`migration.dataplaneCertManager`), which lists nodes explicitly, so
  a pool autoscaler adding a node needs a values change **[verify]**.
- Managed clusters rotate their own API-server certificates; that does not touch this one.

## Check the cloud setup with `kaironctl doctor`

```bash
kaironctl doctor
```

When any node looks like it runs on a cloud, `doctor` adds, before the CRD checks:

| Line | Meaning |
|---|---|
| `Cloud provider` | `aws`, `gcp` or `azure` (and `EKS`, `GKE` or `AKS` when the labels show it), from `spec.providerID` and the node labels `eks.amazonaws.com/*`, `cloud.google.com/gke-*`, `kubernetes.azure.com/*` |
| `Cloud node NAME` | per Kairon-capable node: provider, `node.kubernetes.io/instance-type`, zone, and whether the `kairon.zyvor.dev/kvm=true` pool label is set |
| `Cloud KVM nodes` | a warning when no node is capable, or no node carries the pool label, with remediation |

`doctor` does **not** probe `/dev/kvm`: the node agent does not publish it and `doctor` adds no privileged probe.
The pool label is a statement by whoever made the pool. A node with the label but no `/dev/kvm` shows up as
Machines that fail to start; confirm on the node with `ls -l /dev/kvm` and `fluxctl doctor`. On a cluster with
no recognised cloud nodes the output is unchanged.

## Verification checklist

Run in this order on the first KVM node. Each item that fails has a remediation line.

- [ ] `ls -l /dev/kvm` on the node exists. If not: the instance family or pool option does not expose
      nested virtualization; pick another family or bare metal.
- [ ] `curl -i http://127.0.0.1:7788/readyz` on the node returns `200` (FluxVM is up). `fluxctl doctor` passes.
- [ ] `stat -c '%u:%g' /var/lib/kairon-node/image-cache` prints `65532:65532`.
- [ ] `kubectl get node NODE --show-labels` shows `kairon.zyvor.dev/capable=true` and
      `kairon.zyvor.dev/kvm=true`, and `kubectl describe node NODE` shows the taint.
- [ ] `kubectl -n kairon-system get secret fluxvm-token` exists **before** the chart install.
- [ ] `kubectl -n kairon-system get pods -o wide` shows `kairon-node` on the KVM node and the controller and
      dashboard elsewhere.
- [ ] `kaironctl doctor` shows `Cloud provider`, a `Cloud node` info line for each KVM node and no `Cloud KVM
      nodes` warning.
- [ ] `kaironctl selftest` passes ([selftest.md](selftest.md)).
- [ ] A first Machine reaches `Running` ([first-vm.md](../first-vm.md)).
- [ ] From a `tap` Machine, `curl -m 3 http://169.254.169.254/` fails.
- [ ] The dashboard answers on its HTTPS host with the issued certificate.
- [ ] After a node in the pool is replaced, its replacement has the labels, taint, FluxVM, token and cache
      directory without manual steps.
- [ ] The webhook certificate's `notAfter` is far enough away and renewal is automatic (if the webhook is on).

## What is proven

| Claim | State |
|---|---|
| The chart renders with the example values for EKS, GKE and AKS (`helm lint`, `helm template`) | Proven, offline |
| `node.tolerations`, `--guest-deny-cidrs` rendering and the switch | Proven by `helm template` checks in `make helm-check` |
| The guest metadata guard adds the deny CIDRs, keeps an existing policy, skips user-mode Machines, falls back to IPv4 | Unit tests against a fake FluxVM only |
| `kaironctl doctor` cloud detection | Unit tests on node fixtures only |
| Kairon on k3s with KVM on one node, and a two-host cold-migration lab | Earlier work; the hypervisor underneath is not named |
| Anything on a real EKS, GKE or AKS cluster: node pools, KVM, FluxVM bootstrap, load balancers, cert-manager, CSI, snapshots, migration across nodes, the guard against the real metadata service | **Not run. No cloud account was used.** |

Every item marked **[verify]** above is a place the first real run will probably teach something.

# Cluster API: Kubernetes clusters made of Kairon Machines

`cluster-api/` is a Cluster API infrastructure provider. `clusterctl` creates a
workload cluster whose nodes are Kairon Machines, with kubeadm doing the
bootstrap.

**Status: experimental and unreleased.** No image or release has been
published, and no cluster has been booted on FluxVM VMs. What has been
exercised is listed under [What was tested](#what-was-tested).

## How it works

| Object | What the provider does |
|---|---|
| `KaironCluster` | Creates nothing. Reports provisioned once `spec.controlPlaneEndpoint` is set. |
| `KaironMachine` | Creates a Kairon `Machine` of the same name from the bootstrap data, copies its address and state back, deletes it on removal. |
| `KaironMachineTemplate` | Cloned by `KubeadmControlPlane` and `MachineDeployment`. |

The cluster that runs Kairon is also the Cluster API management cluster. A
separate management cluster is not supported.

Each node's `spec.providerID` is `kairon://<namespace>/<name>`. There is no
cloud provider, so the bootstrap config must pass it to the kubelet; the shipped
templates do:

```yaml
nodeRegistration:
  kubeletExtraArgs:
    - name: provider-id
      value: 'kairon://<namespace>/{{ ds.meta_data.local_hostname }}'
```

Without it the Cluster API Machine never finds its Node.

## What you must supply

1. **A control plane endpoint.** Kairon creates none. Either:
   - a load balancer you run, forwarding to port 6443 of the control plane VMs
     (default template). The VMs do not exist yet when you choose its address,
     so it needs a way to learn their addresses; or
   - a free virtual IP on the VMs' network, announced by kube-vip
     (`--flavor kube-vip`, never run on a real network).
2. **A node image** with kubeadm, kubelet, a container runtime and cloud-init,
   matching `--kubernetes-version`, for example one built with
   [image-builder](https://github.com/kubernetes-sigs/image-builder). Give its
   URL and `sha256:` digest.
3. **A bridge** on every Kairon node, on a network with DHCP, that the
   management cluster's pods can reach. User-mode NAT cannot form a cluster.
4. **A CNI**, installed into the workload cluster after it starts. Nodes stay
   `NotReady` until then.

## Install

Build the image, push it to a registry you control, and write a local
`clusterctl` repository:

```bash
cd cluster-api
make image IMAGE=registry.example.com/kairon-capi:v0.1.0
docker push registry.example.com/kairon-capi:v0.1.0
make release IMAGE=registry.example.com/kairon-capi:v0.1.0
```

Add to `~/.config/cluster-api/clusterctl.yaml`, with the absolute path:

```yaml
providers:
  - name: kairon
    type: InfrastructureProvider
    url: /path/to/cluster-api/out/infrastructure-kairon/v0.1.0/infrastructure-components.yaml
```

Then, against the cluster where Kairon is installed:

```bash
clusterctl init --infrastructure kairon:v0.1.0
```

## Create a cluster

```bash
export CONTROL_PLANE_ENDPOINT_HOST=192.0.2.10
export KAIRON_BRIDGE=br0
export KAIRON_NODE_IMAGE_URL=https://images.example/node.qcow2
export KAIRON_NODE_IMAGE_DIGEST=sha256:...
export KAIRON_SSH_AUTHORIZED_KEY="ssh-ed25519 ..."

clusterctl generate cluster demo --infrastructure kairon:v0.1.0 \
  --kubernetes-version v1.37.0 \
  --control-plane-machine-count 1 --worker-machine-count 2 | kubectl apply -f -

clusterctl describe cluster demo
clusterctl get kubeconfig demo > demo.kubeconfig
```

Optional: `KAIRON_CONTROL_PLANE_CPU`, `KAIRON_CONTROL_PLANE_MEMORY`,
`KAIRON_WORKER_CPU`, `KAIRON_WORKER_MEMORY`, `KAIRON_NODE_DISK_SIZE`,
`CONTROL_PLANE_ENDPOINT_PORT`, `POD_CIDR`, `SERVICE_CIDR`. The `kube-vip`
flavor also needs `KAIRON_VIP_INTERFACE` (the VM's interface name) and accepts
`KUBE_VIP_VERSION`.

## Cluster keys and join tokens

The bootstrap data of a control plane node holds the workload cluster's CA
private keys and service account signing key; every node's holds a join token.
The provider puts it in a Secret, never in the `Machine`:

| Object | Content |
|---|---|
| `Machine` `<name>` | `spec.cloudInit.secretRef.name: <name>-cloudinit`, nothing else |
| Secret `<name>-cloudinit` | the cloud-init, type `kairon.zyvor.dev/cloud-init`, owned by that `Machine`, immutable |
| Role and RoleBinding `kairon-cloudinit-<name>` | `kairon-node` may `get` that one Secret |

All three go away with the `Machine`. The provider's `KAIRON_NAMESPACE`
variable (default `kairon-system`) says where `kairon-node`'s ServiceAccount is.

**Upgrade order:** Kairon's CRDs, then every `kairon-node`, then the provider.
An older `kairon-node` ignores `secretRef` and boots the VM with no cloud-init.
An older CRD rejects the `Machine`.

**Clusters created before this change** keep the keys in `Machine.spec.cloudInit`,
and the reference cannot be added to an existing `Machine`. Replace their
machines (`clusterctl alpha rollout restart` for the control plane and each
MachineDeployment), and treat the old keys as readable by anyone who could read
those Machines; rotate the cluster CA if that matters.

### Cloud-init from a Secret for your own Machines

`spec.cloudInit.secretRef` works for any Machine. It excludes every other
`spec.cloudInit` field and can only be set when the Machine is created. Naming a
Secret is not enough: `kairon-node` uses it only if the Secret has type
`kairon.zyvor.dev/cloud-init` **and** an `ownerReference` to that Machine's UID,
so someone who can create Machines cannot have another Secret delivered into
their VM. The Machine waits (`Ready=False`,
`WaitingForCloudInitSecret`) until you create the Secret:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: db-cloudinit
  ownerReferences:
    - apiVersion: kairon.zyvor.dev/v1
      kind: Machine
      name: db
      uid: <kubectl get machine db -o jsonpath='{.metadata.uid}'>
type: kairon.zyvor.dev/cloud-init
stringData:
  cloudInit.json: |
    {"hostname":"db","writeFiles":[{"path":"/etc/app.key","content":"...","permissions":"0600"}]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: db-cloudinit}
rules:
  - apiGroups: [""]
    resources: [secrets]
    resourceNames: [db-cloudinit]
    verbs: [get]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: db-cloudinit}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: db-cloudinit}
subjects:
  - {kind: ServiceAccount, name: kairon-node, namespace: kairon-system}
```

`cloudInit.json` takes the fields of `spec.cloudInit`, at most 1 MiB. The Secret
is read when the VM is created, including again after a cold migration or a lost
runtime, not when a stopped or halted VM starts. A copy made by clone or fork
drops the reference; a Machine restored elsewhere has a new UID and waits for a
new Secret.

### What is still exposed

- **Any node's `kairon-node`** can read the cloud-init Secrets of all live
  Machines that have a grant, because all nodes share one ServiceAccount. It
  cannot list Secrets or read the cluster's other Secrets through these grants.
  `node.cbtBackup.enabled` separately gives `kairon-node` cluster-wide Secret
  `get`, which removes that limit.
- **The node's disk.** FluxVM writes the cloud-init to `user-data`, the seed
  image and its `vms.json` under `/var/lib/fluxvm` with its ordinary file mode,
  normally readable by every local user on the node. Kairon cannot change that;
  treat node shell access as access to the keys.
- **FluxVM's API** returns the whole create request to holders of the node's API
  token, and an unredacted diagnostics bundle taken there includes it.
  `kairon-ui` refuses unredacted bundles and memory dumps for these Machines,
  and a failed create reports no reason from FluxVM.
- **Whoever controls the VM controls its contents.** Permission to update the
  `Machine`, open its console, run guest commands, or copy, fork, snapshot or
  export its disk reaches what is inside. Creating Machines in the namespace
  includes forking or cloning one, so give each workload cluster its own
  namespace and restrict it.
- **In the guest**, the seed disk stays attached. The bootstrap script's output
  goes to `/var/log/kairon-bootstrap.log` (root only) so join tokens stay off
  the serial console; output of commands in your own Secret does not.
- Cluster API's own `<cluster>-ca`, `-kubeconfig` and bootstrap Secrets are in
  the same namespace, as with every provider.

## Bootstrap data that is accepted

Kairon Machines take structured cloud-init, not raw user-data, so the provider
translates what the kubeadm bootstrap provider generates and refuses the rest
(`Ready=False`, reason `BootstrapDataUnsupported`):

| `KubeadmConfig` field | Supported |
|---|---|
| `files`, `preKubeadmCommands`, `postKubeadmCommands` | yes (no `append`, no binary content) |
| `{{ ds.meta_data.local_hostname }}` and `instance_id` | yes; no other template expression |
| `users`, `ntp`, `diskSetup`, `mounts`, `bootCommands`, Ignition | no |

Use `KaironMachine.spec.sshAuthorizedKeys` for SSH access. FluxVM gives that
`cloud` user passwordless sudo.

## Operations and limits

- A `KaironMachine` will not take over an existing Machine of the same name.
- A provisioned VM that disappears is not recreated. Use a
  `MachineHealthCheck` to replace the Machine.
- Deleting a Machine on an unreachable node waits for Kairon's own cleanup; see
  [node fencing](../runbook-node-fence.md).
- A Machine's failure domain selects nodes labelled
  `topology.kubernetes.io/zone=<name>`.
- `status.addresses` carries an IP only when Kairon can see it (for example
  with `guestAgent: true` and qemu-guest-agent in the image).
- Not supported: `clusterctl move`, ClusterClass, MachinePool, scaling from
  zero, and a managed load balancer.
- Rolling upgrades create new VMs before removing old ones, so hosts need spare
  capacity.

## What was tested

- Unit tests of the translation on the output of the real kubeadm bootstrap
  generator.
- Controller and template tests against a real API server (envtest) with
  Kairon's and Cluster API's CRDs.
- Once, by hand, on a local kind cluster: `clusterctl init` and
  `generate cluster` with Cluster API v1.15.1. There was no FluxVM: the Machine's
  cloud-init was applied to a privileged node container standing in for the VM,
  where `kubeadm init` succeeded (with preflight checks skipped and kind's
  cgroup settings added) and the Node had the expected `providerID`. The
  Machine's `Running` status was set by hand. The Cluster API Machine then
  reached `Running` and the control plane reported initialized; scaling workers
  to zero and deleting the cluster removed the Machines.

The kind run predates the Secret reference. Since then the grants are checked
with a real API server's RBAC (envtest), but the end-to-end run was not
repeated.

Not tested: booting on FluxVM, the FluxVM cloud-init seed, a real node image,
bridged networking, the load balancer and kube-vip paths, worker or additional
control plane joins, upgrades, and Cluster API's e2e conformance suite.

## Development

```bash
cd cluster-api
make generate   # deepcopy and CRDs
make test       # downloads an envtest API server
```

It is a separate Go module so that Cluster API and controller-runtime stay out
of Kairon's own dependencies.

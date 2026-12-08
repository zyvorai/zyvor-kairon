# User guide: topology-aware placement (`spec.topology`, `spec.devices`)

Places a Machine's vCPUs, memory and PCI devices by host locality: NUMA
node, PCIe root and SR-IOV parent. The scheduler picks the node and the
exact CPUs, NUMA memory and device BDFs together. FluxVM then binds each
guest NUMA node's memory to its host node and pins its vCPU threads.

Experimental: see [Real limits today](#real-limits-today) and the lab rows
in [`COMPATIBILITY.md`](../COMPATIBILITY.md#topology-aware-placement).

## How it fits together

1. **FluxVM** reads sysfs and serves `GET /v1/host/topology`: NUMA nodes
   (CPUs, memory, hugepage pools, distances) and PCI devices (class,
   vendor/device ID, NUMA node, PCIe root, IOMMU group, SR-IOV PF/VFs,
   netdevs, link speed, NVMe size, GPU memory).
2. **kairon-node** publishes it as a cluster-scoped `NodeTopology` named
   after the node. It checks once a minute and writes when the graph
   changes, or every ten minutes. A device is `allocatable` only if it is
   in `KAIRON_VFIO_ALLOWLIST`.
3. **kairon-controller** filters and scores nodes with the topology
   allocator. It writes `spec.nodeName`, `spec.resources.allocatedCpuSet`
   and `spec.topologyAllocation` in one patch.
4. **kairon-node** creates the VM with FluxVM's `numa` request field built
   from `spec.topologyAllocation`. It binds the allocated devices to
   `vfio-pci` (`POST /v1/host/pci/bind`) and passes them through. It then
   records what FluxVM actually applied in `status.appliedTopology`.

```mermaid
flowchart LR
  subgraph host["Each VM host"]
    sys["sysfs: NUMA, PCI, SR-IOV"] --> flux["FluxVM<br/>GET /v1/host/topology"]
    flux --> node["kairon-node"]
  end
  node -->|"publishes"| nt[("NodeTopology<br/>one per node")]
  nt --> ctl["kairon-controller<br/>topology allocator"]
  m["Machine<br/>spec.topology, spec.devices"] --> ctl
  ctl -->|"one patch"| alloc["spec.nodeName<br/>allocatedCpuSet<br/>topologyAllocation"]
  alloc --> node
  node -->|"numa request, vfio-pci bind"| flux
  node -->|"status.appliedTopology"| m
```

```bash
kaironctl get nodetopologies
kaironctl node topology worker-1
kaironctl node topology worker-1 -o json   # the NodeTopology as stored (or -o yaml)
```

```text
worker-1 (numa binding: yes)
├── numa0  cpus 0-23 (free 0-1,18-23)  mem 192000MiB (150311MiB free)  hugepages 1Gi 40/64 free  vfs 1
│   ├── gpu 0000:3b:00.0 10de:2330 root pci0000:3a 80GiB -> ml/trainer
│   ├── nic 0000:3c:00.2 15b3:101e root pci0000:3a vf-of 0000:3c:00.0 -> ml/trainer
│   └── machine ml/trainer cpus=2-17 mem=65536MiB
└── numa1  cpus 24-47 (free 24-47)  mem 192000MiB (190002MiB free)
    └── nvme 0000:d8:00.0 8086:0a54 root pci0000:d7 [not in VFIO allowlist]
```

`free` lists the CPUs no Machine's `spec.topologyAllocation` holds (NodeTopology
does not publish free CPUs, so `kaironctl` derives them from the Machines), and
`vfs` counts SR-IOV virtual functions on that NUMA node. `get nodetopologies`
adds the same summary per node (free CPUs, free/total hugepages, VFs per NUMA
node). `-o json|yaml` on either command prints the NodeTopology as stored.

The dashboard's **Nodes** page shows the same tree in the node inspector
(`GET /api/v1/nodes/{node}/topology`; the SDKs' `topology(node)`).

## Example

[`examples/topology-gpu-nic.yaml`](https://github.com/zyvorai/zyvor-kairon/blob/main/examples/topology-gpu-nic.yaml):

```yaml
spec:
  resources:
    cpu: "16"
    memory: 64Gi
    cpuPinning: true
    hugepages: true
  topology:
    policy: single-numa-node
    hugepageSize: 1Gi
  devices:
    - name: gpu
      class: gpu
      vendor: nvidia
      minMemory: 40Gi
      alignment: [samePcieRoot]
    - name: nic
      class: nic
      vendor: mellanox
      virtualFunction: true
      alignment: [samePcieRoot]
  runtime: {backend: qemu}
```

## From the CLI

`kaironctl create` (and `create machineset|machinepool`) sets these fields
without hand-written YAML:

```bash
kaironctl create du-1 --image /var/lib/fluxvm/images/du.qcow2 --cpu 8 --memory 16Gi \
  --hugepages --hugepage-size 1Gi --cpu-pinning --topology-policy single-numa-node \
  --device class=nic,count=2,vf,same-numa --dry-run -o yaml
```

`--topology-policy` and `--hugepage-size` map to `spec.topology.policy` and
`spec.topology.hugepageSize`; `--hugepages` and `--cpu-pinning` to
`spec.resources.hugepages` and `cpuPinning`. `--device` (repeatable) is one
`spec.devices` entry: `class=` is required, `name=`, `count=`, `vendor=`,
`model=`, `min-memory=` and `profile=` are optional, and the bare words `vf`,
`same-numa` and `same-pcie-root` set `virtualFunction` and `alignment`. An
unnamed device is named after its class. The same rules as the webhook run
before anything is sent.

## From the dashboard

The dashboard's Machine create form has a collapsed **CPU pinning, hugepages and devices**
section: topology policy, CPU pinning, hugepages and hugepage size, and
a list of devices (class, count, vendor, model, virtual function, same NUMA,
same PCIe root). Leaving it untouched sends the same request as before. The
form checks the same rules as the CLI (a policy other than `none` needs CPU
pinning, a hugepage size needs hugepages, devices need the QEMU backend) and
the API runs the topology validation again on `POST /api/v1/machines`
(`internal/uiapi/machines.go`). It sets `spec.devices` only, not
`spec.deviceClaims`.

## Checking a node

- `kaironctl node topology NODE` shows what the allocator sees (above).
- `kaironctl doctor --telecom` reads NodeTopology, Node labels and Machines
  and reports, per capable node, `numaBinding`, the `pinnable-cpus` label,
  hugepages per NUMA node, allocatable VFs, NICs and GPUs and which Machines
  use `spec.topology` or `spec.devices`. It cannot see the kernel command
  line (`isolcpus`, `nohz_full`, IOMMU), a real-time kernel or PTP.
- `kaironctl doctor --telecom --node-ssh TARGET [--node NAME]` (`TARGET` can
  be `local`) also reads those from the host, read-only over ssh, and warns on
  gaps. It reports; it does not tune the host.
- `kaironctl import preflight DISK --audit` (optionally `--audit-scope
  telecom`) audits a guest image before import; see
  [image import](machine-image-import.md#optional-hardening-and-identity-audit).

The checks have run against one single-socket lab host only
([`COMPATIBILITY.md`](../COMPATIBILITY.md#telecom-baseline-and-host-readiness)).
They are not a telecom qualification: see the
[telecom qualification plan](../telecom-qualification.md), which says Kairon is
not yet telecom-ready.

## Policies

| `spec.topology.policy` | Meaning |
|---|---|
| `none` (default) | No NUMA placement. `spec.devices` are still allocated from `NodeTopology`, ignoring locality. |
| `best-effort` | Prefer one NUMA node, then two, then any. Never refuses a node over locality. A node with no `NodeTopology` stays eligible when the Machine has no devices. |
| `restricted` | The fewest NUMA nodes that fit (one or two); devices must be local to one of them. |
| `single-numa-node` | All vCPUs, memory and devices on one NUMA node, or the node is ineligible. |

Any policy other than `none` requires `spec.resources.cpuPinning: true`.
The vCPUs are pinned 1:1 to the allocated host CPUs, which are taken from
the node's `kairon.zyvor.dev/pinnable-cpus` label (see
[CPU pinning](machine-cpu-pinning.md)). `restricted` and `single-numa-node`
also need a node whose FluxVM reports `numaBinding: true`.

With several NUMA nodes, vCPUs are split evenly and memory proportionally,
rounded to `hugepageSize`. Guest node *i* gets the next block of vCPU
indexes, so the guest sees the same NUMA layout as the host placement.

## Devices

Each `spec.devices` entry asks for `count` (default 1) devices of a
`class` (`gpu`, `nic`, `nvme`, `accelerator`):

- **`vendor`** is a PCI vendor ID (`10de`) or `nvidia`, `amd`, `intel`,
  `mellanox`. **`model`** is a PCI device ID.
- **`minMemory`** is the least GPU memory per device.
- **`profile`** asks for a vGPU (mediated device) of that profile instead
  of a whole device; see [vGPU profiles](gpu-vgpu.md).
- **`virtualFunction: true`** takes SR-IOV VFs only; otherwise whole
  devices (never VFs).
- **`alignment`**: `sameNuma` keeps the entry's devices on one NUMA node
  with the Machine's CPUs. `samePcieRoot` puts every `samePcieRoot` device
  of the Machine under one PCIe root, for GPU-to-NIC peer to peer.

A vGPU parent that is not a PCI device (such as `mbochs`) counts as its own
PCIe root, so `samePcieRoot` instances share that parent.
[Accelerator profiles](accelerator-profiles.md) give these fields a name
that Machines reference with `spec.accelerators`.

A device is never handed out twice: devices in another Machine's
`spec.topologyAllocation`, or already in a FluxVM VM, are skipped, and so
are `Unhealthy` devices and vGPU parents.

An SR-IOV physical function (PF) and its virtual functions (VFs, the devices
whose `physfn` names it) are one piece of hardware:

- A PF held whole, by a Machine or by any VM FluxVM knows, or `Unhealthy`,
  takes its VFs out of use.
- A PF is not passed through whole while one of its VFs is held or is a vGPU
  parent. A PF with idle VFs can still be taken; its VFs then go with it.
- One Machine never gets a PF and one of that PF's VFs.
- vGPU instances on the VFs of one GPU share its capacity; see
  [vGPU on SR-IOV](gpu-vgpu.md#sr-iov-virtual-functions).

These rules apply to new placements only. Machines already placed keep their
devices. Before binding a PF to `vfio-pci`, kairon-node also reads FluxVM's
host topology and refuses when a VF of it is in a VM or is a vGPU parent, so
such a Machine does not start. `spec.deviceClaims` (DRA) devices are outside
these rules.

The grouping reads `physfn`, which `NodeTopology` already carried, so there is
no CRD change and no upgrade order. An older kairon-node publishes it as long
as its FluxVM reports it. An older kairon-controller ignores it and places as
before; a newer kairon-node still refuses the PF bind above, but nothing on
the node stops an older controller over-allocating vGPUs on sibling VFs, which
the driver then refuses at create time.
`spec.devices` need the qemu backend. They live next to DRA
`spec.deviceClaims`, and the passed-through BDFs are merged.

## How devices are chosen

The allocator first fills the entries one at a time, `samePcieRoot` ones
first, each with the lowest addresses that fit. When that places the
Machine, that is the answer.

When it does not and the Machine has two or more entries, the allocator
looks for an assignment that satisfies all of them together, so the order of
`spec.devices` does not decide whether a Machine fits: an entry that accepts
any GPU leaves the large one to an entry with `minMemory`, and a different
PCIe root, NUMA node or vGPU parent is tried. The search is deterministic.
It runs only on nodes where the first method failed, so a node it makes
eligible competes with the others under the usual scoring.

The search takes at most 5000 steps over the whole node, and 5000 more
shared by the NUMA node sets of a policy other than `none`. If it stops
there, the Machine stays `Pending` and the message says so:

```text
...; the joint device search stopped at its limit of 5000 steps, so an assignment may exist
```

Without that note, no choice of the node's free devices satisfies the
entries on any NUMA node set whose vCPUs and memory fit. The message is the
one from filling the entries one at a time, so it names the entry that ran
out there. Only devices are searched: vCPUs and memory are split over NUMA
nodes as described under [Policies](#policies).

## DRA device claims

With `restricted` or `single-numa-node`, an allocated `ResourceClaim` is a
hard constraint, not a hint. The Machine can only land on the claim's node,
and its CPUs go on the NUMA node of the claim's device (the BDF from the
claim's device result or `kairon.zyvor.dev/vfio-bdf`). While a claim has
no allocation the Machine stays Pending with reason `DRAAllocationPending`.
Under `none` and `best-effort`, DRA stays the small scoring hint described
in [placement](machine-placement.md).

## When it does not fit

The Machine stays `Pending` with condition `Scheduled=False`, reason
`TopologyUnsatisfiable`, and a message naming each NUMA node's shortfall:

```text
TopologyUnsatisfiable: no single NUMA node fits (numa0: 3 free pinnable CPUs, needs 6; numa1: 3 free pinnable CPUs, needs 6)
```

`kairon_topology_allocation_failures_total{reason}` counts these, and
`kairon_node_numa_free_cpus{node,numa}` shows pinnable CPUs left per NUMA
node.

## What was applied

`status.appliedTopology` reports FluxVM's `GET /v1/vms/{id}/numa`: each
guest node's host node, vCPUs, the host CPUs its vCPU threads may run on,
memory, and the memory policy QEMU reports. `message` explains any
difference from `spec.topologyAllocation`.

## Migration

- **Cold migration** re-runs the allocator on the target when the Machine
  is reassigned, so it gets fresh CPUs, NUMA memory and devices there.
- **Live migration** keeps the guest's NUMA shape: each guest node needs a
  free host NUMA node with as many CPUs and as much memory on the target.
  The source passes the target's binding to the receiver. If no shape
  fits, the migration is blocked with `TopologyShapeUnavailable` and the
  source is not touched. A Machine with `spec.devices` cannot live-migrate
  (VFIO); use cold migration.

## Real limits today

- **vCPU pinning is best-effort.** FluxVM sets each vCPU thread's affinity
  after QEMU starts; a failure is logged and shows up in
  `status.appliedTopology.message`. Memory binding is enforced by QEMU
  (`policy=bind`), and the cgroup cpuset still confines the VM to its
  allocated CPUs.
- **Hotplugged vCPUs and DIMMs are not NUMA-bound.** A bound Machine always
  boots at its allocated size, not a persisted hotplug size.
- **Memory accounting counts Kairon allocations only.** A NUMA node's free
  memory is its capacity minus other topology Machines' allocations. VMs
  without `spec.topology` are not counted per NUMA node.
- **FluxVM's bare migration receiver has no NUMA.** The target's binding
  only reaches the receiver through the source record Kairon relays.
- Only single-NUMA hosts have run in this repository's lab. Multi-NUMA,
  GPU with NIC, and SR-IOV placement are unit-tested only.
- **No `vhost-user` or multi-queue virtio-net NIC.** DPDK on a guest today
  means a passthrough VF. The gap and a proposed design are in
  [`telecom-dpdk-gap.md`](../telecom-dpdk-gap.md); nothing in it is built.

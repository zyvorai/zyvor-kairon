# User guide: vGPU profiles, MIG, GPU memory and GPU health (experimental)

A Machine can ask for a slice of a GPU instead of a whole one. The slice
is a **mediated device** (mdev): the host's vGPU driver carves the GPU into
instances of a **profile** (for example NVIDIA `GRID A100-3-20C`), and each
instance is passed to QEMU like a VFIO device. Kairon schedules profiles
against the node's free instances and GPU memory, creates the instance
through FluxVM when the Machine starts, and removes it when the Machine
stops or is deleted.

Whole-GPU passthrough is unchanged; see
[topology-aware placement](machine-topology.md).

## How it fits together

1. FluxVM lists the host's mdev parents, their profiles (with framebuffer
   size and MIG slices when the driver says so) and existing instances at
   `GET /v1/host/mdev`, and judges each GPU's health at
   `GET /v1/host/gpus/health` (PCIe AER counters, link width, and
   `nvidia-smi` ECC, retired pages and temperature when it is installed).
2. kairon-node publishes both in `NodeTopology`: `status.mediatedDevices`
   (parents, profiles, free instances, VRAM) and `health` on each device.
   Only `vfio-pci` profiles are published; `--mdev-parents` (chart
   `node.mdevParents`) limits which parents Kairon may use.
3. The scheduler picks a parent with a free instance of the profile and
   writes it to `spec.topologyAllocation.devices[]` with `parent`,
   `profile`, `framebufferMiB` and a `uuid` that is stable for the Machine.
4. kairon-node creates the instance (`POST /v1/host/mdev`) and passes its
   UUID in FluxVM's `vfio_devices`. QEMU gets
   `-device vfio-pci,sysfsdev=/sys/bus/mdev/devices/<uuid>`.
5. Stopping or deleting the Machine removes the instance, so its share of
   the GPU goes back to the pool. Starting again re-creates the same UUID.

## Example

```yaml
apiVersion: kairon.zyvor.dev/v1
kind: Machine
metadata:
  name: inference
spec:
  image: {path: /var/lib/fluxvm/images/ubuntu-noble-base.img}
  resources: {cpu: "4", memory: 16Gi}
  runtime: {backend: qemu}
  devices:
    - name: gpu
      class: gpu
      vendor: nvidia
      profile: GRID A100-3-20C
      count: 1
```

`profile` matches a profile's ID (`nvidia-558`) or its name, ignoring
case. It works for `gpu` and `accelerator` entries and cannot be combined
with `virtualFunction`. `vendor`, `model`, `minMemory` (per instance) and
`alignment` work as for whole devices. A `MachineAcceleratorProfile` can
name the same request for reuse; see
[accelerator profiles](accelerator-profiles.md).

## Accounting

- **Pending instances.** An instance Kairon has allocated but the node has
  not created (also while its Machine is stopped) is still reserved. The
  driver's free counts do not include it, so Kairon subtracts it.
- **GPU memory** (profiles that are not MIG-backed). When profiles have a
  framebuffer size, profiles on one parent share a pool: placing `n`
  instances of a profile needs `n x framebuffer` free from
  `available x framebuffer` of that profile, less what other pending
  allocations on that parent take. Drivers that allow one profile per GPU at
  a time are not modelled.
- **MIG.** MIG-backed profiles carry `migSlices` and `migMemoryGiB` in
  `NodeTopology`. Kairon does not partition GPUs into MIG instances itself
  (use the NVIDIA tooling). See below for how their room is counted.
- **The driver is the final word.** FluxVM keeps no accounting of its own at
  create time: it refuses when the profile's `available_instances` is 0
  (`503`) and otherwise writes the UUID to the driver, which can still
  refuse.

### SR-IOV virtual functions

On SR-IOV hardware (NVIDIA vGPU on Ampere and later GPUs) the vGPU parents
are virtual functions (VFs), and the physical function (PF) is the GPU. Kairon
groups parents by the `physfn` of their entry in `NodeTopology`
`status.devices` and counts pending instances against the physical GPU as well
as against the VF.

This rests on assumptions about the driver that this repository has not
checked on hardware:

- Every vGPU instance takes capacity from all VFs of its GPU.
- A VF's `available_instances` says what that VF could create now. Counts of
  several VFs are never added up, since each may be reporting the same free
  memory.

An instance must then fit both its VF (the rules above) and the GPU:

- **Profiles with a framebuffer, not MIG-backed.** The GPU's free memory is at
  least the largest `available x framebuffer` that any VF reports for any such
  profile. When the PF's VRAM is reported and every instance on the VFs belongs
  to a Machine, that VRAM minus those instances counts too, whichever is
  larger. Pending instances on all VFs, and the new ones, come out of it.
- **MIG-backed profiles.** The rules under [MIG room](#mig-room), over the
  largest count any VF reports per profile. With one per VF, that means in
  practice **one pending MIG instance per physical GPU**: the counts do not
  say whether a second GPU instance of the profile exists. A Machine that
  asks for two or more MIG instances gets them from different GPUs or stays
  `Pending`, and a stopped Machine's instance keeps other instances off its
  GPU unless the driver's counts prove room for both.
- **Profiles without a framebuffer size.** Any pending instance on the GPU
  counts against the new profile's largest count.

So Kairon errs towards `Pending`. Without the PF's VRAM, or with an instance
on the GPU that no Machine owns, pending instances on a GPU must fit in the
largest profile a VF can still create. When only the smallest profile is left,
that is one at a time, and Machines wait for the node to create the previous
one and publish again. `vramGiB` comes from FluxVM
(`nvidia-smi`, or a value recorded when the device was bound).

Other rules for the functions of one GPU:

- The PF is never passed through whole while a VF of it is a vGPU parent.
- A VF's pending instances count even if the VF is `Unhealthy` or no longer in
  `--mdev-parents`.
- An `Unhealthy` PF, or one held whole, takes all its VFs out of use.
- A parent whose entry has no `physfn` counts on its own.

### MIG room

The node does not report a GPU's total or free slices and memory, only how
many more instances of each profile the driver can create. Each count proves
that at least `count x migSlices` slices and `count x migMemoryGiB` memory
are free. For a profile `t` on a parent:

- If any MIG profile there can still be created twice or more, the parent
  holds several instances and its MIG profiles share it. Pending instances,
  by their own profile's slices and memory, come out of the largest amount
  any profile proves.
- Otherwise the parent may hold a single instance (an SR-IOV virtual
  function does), and only `t`'s own count is trusted.
- Either way, at most `t`'s count minus pending instances of `t`.

So with one `3g.40gb` pending on an idle 80 GiB, seven-slice GPU, two
`2g.20gb` or four `1g.10gb` still fit.

Where Kairon cannot know, it leaves the Machine `Pending` or leaves the
decision to the driver:

- It can refuse a mix that would fit. After instances exist, the counts can
  prove less than is free: with three `1g.10gb` created and one `3g.40gb`
  pending, another `1g.10gb` would fit, but no profile's count proves more
  than 40 GiB free.
- A pending instance of a profile whose MIG size the node no longer reports
  falls back to the framebuffer pool above.
- A profile whose count times slices exceeds seven (time-sliced inside a MIG
  instance) does not widen the pool.
- **MIG placement positions are not modelled.** Kairon counts sums. A mix
  that sums can still be refused by the driver when the node creates it, and
  the Machine then does not start.
- **Unhealthy GPUs** are skipped: an `Unhealthy` device is never handed out
  whole, and an `Unhealthy` parent offers no profiles. `Degraded` devices
  are still used and are shown as such.

A Machine with several device entries is searched
[jointly](machine-topology.md#how-devices-are-chosen) when filling them one
at a time fails.

When nothing fits, the Machine stays `Pending` with
`TopologyUnsatisfiable` and a message naming the profile and how many are
free:

```text
1 node(s): TopologyUnsatisfiable: needs 4 gpu profile mbochs-large, 3 free
```

## Inspecting

`kaironctl node topology <node>` shows device health, a "vGPU parents"
section with each profile's free instances and the Machines holding them,
and a "GPU memory" line with allocated and total VRAM.

Metrics (controller):

| Metric | Labels | Meaning |
|---|---|---|
| `kairon_gpu_vram_mib` | `node`, `state` | GPU memory per node: `total` from `NodeTopology`, `allocated` to Machines' whole GPUs and vGPU framebuffers |
| `kairon_gpu_devices` | `node`, `health` | GPUs per health state (`Healthy`, `Degraded`, `Unhealthy`, `Unknown`) |
| `kairon_vgpu_available_instances` | `node`, `parent`, `profile` | Free instances per profile as last reported by the node |

## Host setup

- Install the vendor's vGPU host driver (for NVIDIA, the vGPU manager)
  and check that `/sys/class/mdev_bus/` lists the GPU.
- On nodes that also run KubeVirt, stop KubeVirt from managing mediated
  devices, or its virt-handler removes instances it did not create. On
  KubeVirt 1.8 add the `DisableMDEVConfiguration` feature gate (deprecated
  upstream, still honoured in the lab).
- FluxVM needs `/dev/vfio/vfio` and the instance's `/dev/vfio/<group>`;
  its per-VM device cgroup allows both.

## Real limits today

- **No live migration.** A Machine with a vGPU is VFIO-backed and can only
  cold-migrate, like whole-device passthrough.
- **Lab coverage.** The end-to-end lab uses the kernel's `mbochs` sample
  driver (a virtual display device with three profiles sharing a pool), not
  an NVIDIA GPU. NVIDIA vGPU, MIG-backed profiles and `nvidia-smi` health
  are unit-tested only; see [`COMPATIBILITY.md`](../COMPATIBILITY.md#gpu-and-vgpu).
  Placement rules are also exercised on [simulated GPUs](gpu-simulation.md),
  which is not hardware coverage. The SR-IOV rules have never run against a
  real virtual function.
- **Health is read, not acted on.** A GPU that turns `Unhealthy` under a
  running Machine is reported; the Machine is not moved.

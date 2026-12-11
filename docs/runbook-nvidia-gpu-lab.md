---
title: "Runbook: NVIDIA GPU lab"
description: Prepare a host and run the passthrough, vGPU, MIG, GPU-health and cold-move cases on a real NVIDIA GPU, and record each result.
---

# Runbook: NVIDIA GPU lab

**Not run on hardware.** No NVIDIA GPU has ever run under Kairon in our tests. This page and
[`scripts/lab-nvidia.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-nvidia.sh) were written from the code, the
[vGPU guide](guides/gpu-vgpu.md) and the `mbochs` drill ([`lab-vgpu.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-vgpu.sh)).
The script was syntax-checked and dry-run on a host with no GPU, where it stopped at its preflight.
Every command, expected result and threshold below is a prediction to correct on the first real run.
Nothing here is a [COMPATIBILITY.md](COMPATIBILITY.md#gpu-and-vgpu) pass.

This is workstream A of the [NVIDIA and AI agent plan](design-nvidia-ai-agents.md). Use it when you have
access to a GPU host. It turns the three `not run` GPU rows into a dated `pass` or an honest `fail`.

## Before you start

What the host and the cluster need. Check each line before you run any case.

| Needed | For | Check |
|---|---|---|
| One Linux host with kairon-node, FluxVM and a Kubernetes API reachable from it | all cases | `kaironctl get nodes` shows the node Ready |
| IOMMU on (VT-d or AMD-Vi in the BIOS, `intel_iommu=on` or `amd_iommu=on` on the kernel command line) | passthrough, vGPU | `ls /sys/kernel/iommu_groups \| wc -l` is above 0 |
| The GPU alone in its IOMMU group, or only with its own audio function | passthrough | `readlink /sys/bus/pci/devices/BDF/iommu_group`, then list that group's `devices/` |
| `vfio-pci` available | passthrough, vGPU | `ls /sys/bus/pci/drivers/vfio-pci` |
| GPU in kairon-node's allowlist (`KAIRON_VFIO_ALLOWLIST`, chart `node.vfioAllowlist`) | passthrough | `kaironctl node topology NODE` shows the GPU `allocatable` |
| A guest image with the NVIDIA driver installed | passthrough, MIG, vGPU | Boot it by hand once without the GPU; `nvidia-smi` is on its `PATH` |
| NVIDIA vGPU host driver (vGPU manager) and a licence server the guest can reach | vGPU | `ls /sys/class/mdev_bus/` lists the GPU or its VFs; `nvidia-smi vgpu` runs on the host |
| `--mdev-parents` (chart `node.mdevParents`) naming the vGPU parents | vGPU, MIG profiles | `kaironctl node topology NODE` shows a "vGPU parents" section |
| A MIG-capable card (A100, H100 class) with MIG mode on and instances created | MIG | `nvidia-smi --query-gpu=mig.mode.current --format=csv` says `Enabled` |
| A second node with its own free NVIDIA GPU and shared storage for the root disk | cold move | Same checks on the second node |
| `KAIRON_KUBE_URL`, `KAIRON_KUBE_TOKEN` (and `KAIRON_KUBE_CA`) in the shell that runs the script | all | See [`scripts/lib/lab.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lib/lab.sh) |

Two traps:

- A GPU bound to `vfio-pci` is invisible to the host's `nvidia-smi`. Host `nvidia-smi` shows a GPU only when
  the NVIDIA driver or the vGPU manager owns it. Do not use the host's view to prove a passthrough case.
- Preparing the host can take its only display away. Keep IPMI or SSH access. The host steps are in
  Veyron's GPU page (`scripts/cluster/prepare-gpu-node.sh` in the Veyron repository, dry run first); Kairon does not edit the bootloader or bind drivers
  except through FluxVM when a Machine starts.

Pick the recorder before you start: one person owns the run, writes down the commands and outputs as they happen,
and keeps the raw output (see [How to record a result](#how-to-record-a-result)).

## Steps

### 1. Preflight and dry run

Run these on the GPU node first. Neither changes anything.

```bash
scripts/lab-nvidia.sh --node=NODE --image=/var/lib/fluxvm/images/ubuntu-nvidia.img --dry-run
```

Expected on a GPU host: the plan for each case. Expected on a host without an NVIDIA GPU, IOMMU or `vfio-pci`:
`preflight FAILED`, one line per missing thing, `Nothing was changed.` and exit code 2. `--skip-preflight`
(with `--dry-run` only) prints the plan anywhere.

Then the read-only steps, which need no `--allow-destructive`:

```bash
scripts/lab-nvidia.sh --node=NODE --image=PATH --cases=vgpu
```

This lists the NVIDIA mdev types and the GPU health, and reports every step that would create a Machine as `not run`.

Without the script, read the same data by hand:

```bash
kaironctl node topology NODE
curl -s http://127.0.0.1:7788/v1/host/mdev | python3 -m json.tool
curl -s http://127.0.0.1:7788/v1/host/gpus/health | python3 -m json.tool
```

### 2. Run the cases

Destructive steps (creating, stopping, moving and deleting Machines) need `--allow-destructive`. Run cases one at
a time so a failure leaves a small mess:

```bash
scripts/lab-nvidia.sh --node=NODE --image=PATH --cases=passthrough --allow-destructive
scripts/lab-nvidia.sh --node=NODE --image=PATH --cases=vgpu --vgpu-profile='GRID A100-3-20C' --allow-destructive
scripts/lab-nvidia.sh --node=NODE --image=PATH --cases=mig --mig-profile=PROFILE --allow-destructive
scripts/lab-nvidia.sh --node=NODE --image=PATH --cases=unhealthy --allow-destructive
scripts/lab-nvidia.sh --node=NODE --image=PATH --cases=migration --target-node=NODE2 --allow-destructive
```

The script creates `nvlab-*` Machines labelled `kairon.zyvor.dev/lab=nvidia` and deletes them on exit. If it is
killed, find leftovers with `kaironctl get machines --selector kairon.zyvor.dev/lab=nvidia` and remove them with `kaironctl delete machines --selector kairon.zyvor.dev/lab=nvidia`.

The guest runs a small probe that writes `NVLAB tick=N pci=<n> smi=<n> mem=<MiB>` to the serial console every two
seconds: `pci` counts NVIDIA display functions in the guest's PCI tree (proves the device reached the guest), `smi`
counts GPUs `nvidia-smi -L` lists (proves the guest driver works), `mem` is `memory.total` in MiB. Read it by hand
with `curl -s "$FLUXVM_URL/v1/vms/RUNTIME_ID/logs?lines=400" | grep NVLAB | tail -1`.

### 3. The cases

Each case mirrors a [COMPATIBILITY.md](COMPATIBILITY.md#gpu-and-vgpu) row. "Expected" is what a pass looks like.
If you see something else, record it as a `fail` and keep the raw output.

| Case (COMPATIBILITY row to fill) | Commands | Expected observable result | Record |
|---|---|---|---|
| **Passthrough boot** (new row: `GPU: passthrough boot`) | `--cases=passthrough --allow-destructive`. By hand: a Machine with `devices: [{name: gpu, class: gpu, vendor: nvidia}]` ([example](https://github.com/zyvorai/zyvor-kairon/blob/main/examples/topology-gpu-nic.yaml)). | Machine `Running`; `spec.topologyAllocation.devices[0].bdf` is the NVIDIA GPU; `status.appliedTopology` records it; guest `lspci -nn -d 10de:` shows the GPU and `nvidia-smi` prints one GPU with its full memory. | Machine YAML, probe line, guest `nvidia-smi` output, driver name before and after (`readlink /sys/bus/pci/devices/BDF/driver`), GPU model, driver version, kernel, QEMU. |
| **Passthrough delete returns the card** (same row) | Delete the Machine. `kaironctl node topology NODE`. | NodeTopology shows the GPU not allocated within a minute or two (the node publishes about every minute); a second Machine asking for the GPU then boots. What the host driver is afterwards (still `vfio-pci` or handed back) is unknown today: write down what you see. | Topology output before and after, the host driver, and whether the second boot worked. |
| **vGPU: inventory** | `--cases=vgpu` (read-only part). | `/v1/host/mdev` lists `nvidia-*` types with `framebuffer_mib` and `available_instances`; `NodeTopology` `status.mediatedDevices` lists the same types with `framebufferMiB`. On SR-IOV hardware (Ampere and later) the parents are VFs with a `physfn`. | Raw JSON from both, the vGPU manager version, GPU model, whether the parents were VFs. |
| **vGPU: health** | Same. | `/v1/host/gpus/health` has an item per NVIDIA GPU (PCIe AER, link, and `nvidia-smi` ECC, retired pages, temperature); `NodeTopology` devices carry the same `health`. A healthy idle card is `Healthy`. | Both outputs side by side. |
| **vGPU: boot** | `--cases=vgpu --vgpu-profile=ID_OR_NAME --allow-destructive`. By hand: `devices: [{name: gpu, class: gpu, vendor: nvidia, profile: "GRID A100-3-20C"}]`. | `Running`; allocation has `parent`, `profile`, `framebufferMiB` and a `uuid`; FluxVM's `vfio_devices` equals the UUID (`curl $FLUXVM_URL/v1/vms/RID`); QEMU has `sysfsdev=/sys/bus/mdev/devices/UUID`; guest sees one NVIDIA function and `nvidia-smi` works once the licence is served. | Allocation block, FluxVM VM JSON, the QEMU command line, guest `nvidia-smi -q \| grep -i -E 'licen\|vgpu'`. |
| **vGPU: accounting** | Done by the script after boot: a second Machine asking for (free + 1) of the profile. | Second Machine stays unscheduled with `TopologyUnsatisfiable: needs N gpu profile P, M free`. `kairon_vgpu_available_instances{node,parent,profile}` is one lower than before the boot; `kairon_gpu_vram_mib{state="allocated"}` equals the profile's framebuffer. On SR-IOV, the [one pending MIG instance per GPU](guides/gpu-vgpu.md#sr-iov-virtual-functions) rule may refuse sooner than the driver would. | Scheduled condition text; the two metric lines (`curl $KAIRON_CONTROLLER_METRICS_URL`); the free counts from `/v1/host/mdev`. |
| **vGPU: stop** | `set powerState Stopped` (the script does it). | Machine `Stopped`; the instance UUID is gone from `/v1/host/mdev`; the profile's free count returns to the pre-boot value. | Before and after counts. |
| **vGPU: start** | `powerState Running`. | The same UUID is created again and held; the guest sees the vGPU again (the console tick count restarts). | UUID before and after, probe line. |
| **vGPU: delete** | Delete the Machine. | The instance is removed; the free count is back to its original value. | Final `/v1/host/mdev`. |
| **MIG profiles and VRAM** (row: `vGPU: MIG-backed profiles, nvidia-smi health and VRAM`) | `--cases=mig --mig-profile=ID_OR_NAME --allow-destructive`. A MIG-backed profile is a `NodeTopology` type with `migSlices` and `migMemoryGiB`. | The profile shows `migSlices` and `migMemoryGiB`; a Machine boots with it; the guest's `memory.total` is close to `migMemoryGiB` (the script accepts 85 to 105 percent; that range is a guess, not measured); host `nvidia-smi -q` MIG output matches the slice count. Also record whether a second profile that does not fit is refused (Kairon counts sums, not MIG placement positions; see [MIG room](guides/gpu-vgpu.md#mig-room)). | Profile line from NodeTopology, guest memory, `nvidia-smi --query-gpu=name,memory.total,mig.mode.current --format=csv`, `nvidia-smi mig -lgi`. |
| **Unhealthy GPU skipped** (row: `GPU health: Unhealthy GPU skipped by the scheduler`) | `--cases=unhealthy --allow-destructive`. Runs only when the node already reports an `Unhealthy` NVIDIA GPU. The script never injects faults. | A GPU Machine is not given the Unhealthy BDF: it lands on another GPU or stays Pending with `TopologyUnsatisfiable`. An `Unhealthy` vGPU parent offers no profiles. | Health JSON with `healthReasons`, topology, allocation. If you cannot get an Unhealthy GPU safely, leave the row `not run`. |
| **Live-migration refusal and cold move** (new row: `GPU: passthrough live refused, cold move`) | `--cases=migration --target-node=NODE2 --allow-destructive`. By hand: `kaironctl migrate M --strategy=live --target-node=NODE2`, then `--strategy=cold`. | Live: refused, with `spec.devices are passed through with VFIO and cannot live-migrate; use strategy cold` or a `Failed` MachineMigration naming the blockers. Cold: MachineMigration `Succeeded`, Machine `Running` on NODE2 with a different GPU BDF, guest `nvidia-smi` works there, the source GPU is free. | The refusal text, both MachineMigration objects, topology of both nodes before and after, the probe line on the target. |

Rows marked "new" do not exist in COMPATIBILITY.md yet. Add a `not run` row only in the change that records the
first result, with the date and the missing input.

### How to record a result

1. For every case, save the raw output (script stdout and stderr, the YAML of the Machine and migration, the
   JSON from FluxVM, and guest `nvidia-smi`) in a directory outside the repository, named by date. Do not paste
   host names, addresses, serials or licence data into any document: use `worker-1` and `192.0.2.0/24`.
2. Write down the environment once: GPU model and PCI IDs, driver and vGPU manager versions, guest image and
   driver version, kernel, QEMU, FluxVM, Kairon commit.
3. The script prints one table row per case at the end, headed "NOT yet reviewed". A person reads the raw
   evidence and decides. Copy a row into [COMPATIBILITY.md](COMPATIBILITY.md#gpu-and-vgpu) only if the expected
   result in the table above was actually seen. The note names the node class, driver versions and what was
   observed, as the `mbochs` rows do.
4. A failure goes in as `fail` with the observed behaviour, not as an omission. A step you could not run stays
   `not run` with the missing input.
5. Veyron's GPU page (`docs/gpu.md` in the Veyron repository) says "Not tested live". Change that in Veyron's own
   change, after a Veyron run; do not claim Veyron coverage from a Kairon-only run.

## Limits

- **Nothing here has run on an NVIDIA GPU.** Expected results are derived from the code and the `mbochs` drill.
  Names such as the allocation field `bdf`, the `/v1/host/mdev` JSON keys and the `NVLAB` probe are copied from
  the existing lab script and model, not from a real card.
- **The script is not hardened.** It was not run past preflight. Thresholds (the MIG memory range, waits of 60 to
  150 s for NodeTopology and metrics, which publish about once a minute) are guesses.
- **Whole-GPU free after delete.** Whether the host driver returns to the GPU after a passthrough Machine is deleted
  is not specified by Kairon's docs; the script records what it sees and does not assert it.
- **Licensing.** vGPU guests need a licence server; without one, `nvidia-smi` in the guest may work with degraded
  performance or refuse. This is NVIDIA's behaviour and was not checked.
- **SR-IOV vGPU rules** ([gpu-vgpu.md](guides/gpu-vgpu.md#sr-iov-virtual-functions)) rest on driver assumptions that
  have never run on a real virtual function. Record the first observation of them as such.
- **The unhealthy-GPU case** needs a card with real AER or ECC errors. The script will not create one.
- **Not covered:** Veyron's DRA `ResourceClaim` and device-plugin steps, NVIDIA GPU Operator, NVLink or multi-GPU
  peer to peer (`alignment: [p2pRequired]`), performance, and live migration of vGPU Machines (not supported).
- **Cleanup is on you** if the script is killed: delete `nvlab-*` Machines and check `/v1/host/mdev` for instances
  left behind.

## Related

- [NVIDIA and AI agent plan](design-nvidia-ai-agents.md)
- [vGPU profiles, MIG, GPU memory and GPU health](guides/gpu-vgpu.md)
- [Topology-aware placement](guides/machine-topology.md)
- [Accelerator profiles](guides/accelerator-profiles.md)
- [COMPATIBILITY.md](COMPATIBILITY.md#gpu-and-vgpu)
- [`scripts/lab-vgpu.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-vgpu.sh), the `mbochs` drill this one follows

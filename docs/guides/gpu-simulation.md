# Simulated GPU placement tests

**SIMULATED. Nothing on this page is hardware evidence.** Kairon's GPU
features ([topology-aware placement](machine-topology.md),
[vGPU profiles and GPU health](gpu-vgpu.md),
[accelerator profiles](accelerator-profiles.md)) stay experimental, and the
real-hardware rows in [`COMPATIBILITY.md`](../COMPATIBILITY.md) stay open.
No result from this harness may be recorded there as a pass.

The harness checks the scheduling half of those features without a GPU. It
builds synthetic `NodeTopology` objects, runs Kairon's real scheduler and
topology allocator on them, and checks the placements. GPU names, memory
sizes and the H100 MIG table are taken from
[Zyvor Janus](https://github.com/zyvorai/janus), a GPU scheduling
simulator; Janus is not needed to run the tests.

## Run it

```bash
go test ./internal/gpusim
```

This runs with the rest of `go test ./...`. It has:

- **Scenarios** (`internal/gpusim/testdata/scenarios.json`): small clusters
  and job streams with the step at which each job must start, or never.
- **Random clusters:** 150 seeded clusters of 30 jobs each, with unhealthy
  and degraded GPUs, vGPU parents, missing PCIe roots, NICs, releases, and
  vGPU instances both created and still pending.

After every step an independent check looks for:

- a whole GPU or NIC held by two Machines;
- a vGPU parent given out whole, or a reused instance UUID;
- more MIG compute slices, GPU memory or instances of a profile than one
  GPU has;
- an `Unhealthy` GPU handed out;
- the wrong GPU model, profile or count;
- `samePcieRoot`, `sameNuma` or `single-numa-node` violated;
- a host CPU pinned twice.

For whole-GPU requests without a NIC or NUMA policy, the random test also
checks that a Machine is left Pending only when no node could take it.

## Compare with Janus

Optional, and not part of CI:

```bash
git clone https://github.com/zyvorai/janus /path/to/janus
(cd /path/to/janus && cargo build --release -p zyvor-janus-cli)
python3 scripts/gpu-sim-compare.py --janus=/path/to/janus
```

The script runs the scenarios marked `janus` through both schedulers,
applies the invariants to Janus's placements, and compares the step at which
each job starts. It does not compare which node or GPU was picked.

The two do not model the same things, and the expected differences are
written into the scenarios:

| Topic | Kairon | Janus |
|---|---|---|
| PCIe root (`samePcieRoot`) | Hard requirement | `nvlink_group` is a preference; spanning groups only inflates the runtime |
| NUMA | `sameNuma`, `spec.topology.policy` | Not modelled |
| NICs, accelerator profiles with a NIC | Placed with the GPUs | Not modelled |
| GPU health | `Unhealthy` skipped | Not modelled; the script removes those GPUs from Janus's cluster, so agreement there proves nothing |
| MIG | Pre-defined profiles that mix on one GPU; Kairon does not partition | Partitions one idle GPU per job, into one profile |
| Node boundary | A Machine is on one node | A job may span nodes; the script asks for a one-node gang, which MIG jobs cannot use |

So the comparison is a second opinion on counting, GPU models and release
and retry behaviour. The topology, health and MIG rules are checked by the
invariants above, not by Janus.

## What it cannot show

- Anything below the scheduler: mdev creation, VFIO binding, IOMMU groups,
  QEMU device arguments, guest drivers or guest behaviour.
- Whether FluxVM reports real hardware correctly, including health
  (AER, ECC, temperature), profiles, free instances and PCIe roots.
- Real driver rules: MIG placement positions, one-profile-at-a-time vGPU
  modes, or what NVIDIA's `available_instances` does as instances come and
  go. The harness's driver model is free memory, free compute slices and a
  per-profile maximum.
- Peer-to-peer ability: NVLink, switches and ACS are not modelled.
- GPU SR-IOV virtual functions, DRA claims, migration, preemption, quotas
  and CPU or memory pressure.
- Performance.

The scenarios call the scheduler functions that kairon-controller calls, not
the controller's reconcile loop or the API server.

## Known limits it records

- Device requests are filled one at a time, lowest address first. An
  unconstrained request can take the only GPU a later request of the same
  Machine accepts, and the Machine then stays Pending
  (`TestSimulatedKnownGapGreedyAcrossRequests`). Listing the stricter
  request first avoids it.
- While MIG instances are allocated but not yet created (also while their
  Machine is stopped), Kairon can refuse a mix the GPU would take: after one
  pending `3g.40gb`, two `2g.20gb` do not fit its estimate, though 40 GiB
  and four compute slices are free (scenario
  `mig-pending-accounting-is-conservative`). It errs towards Pending.

## Defects it has found

Both are fixed, with regression tests:

- A cold migration did not hold its target GPU for the rest of the reconcile
  tick, so other migrations and pending Machines could be given it too
  (`internal/controller/gpu_migration_alloc_test.go`).
- A GPU with no reported PCIe root let `samePcieRoot` pick devices on
  different roots (scenario `unknown-pcie-root-is-not-shared`).

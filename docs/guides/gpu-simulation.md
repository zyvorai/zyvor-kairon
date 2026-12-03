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
- two instances on one SR-IOV virtual function;
- more MIG compute slices, GPU memory or instances of a profile than one
  GPU has;
- an `Unhealthy` GPU handed out;
- the wrong GPU model, profile or count;
- `samePcieRoot`, `sameNuma` or `single-numa-node` violated;
- a host CPU pinned twice.

Some simulated vGPU GPUs are SR-IOV: a physical function and virtual
function parents, each holding one instance of an MIG-backed or made-up
time-sliced profile.

For requests without a NIC or NUMA policy, the random test also checks that
a Machine is left Pending only when no node could take it. MIG is the
exception, where Kairon may refuse what would fit and the test counts those:
a MIG GPU on a node that has created instances (see
[MIG room](gpu-vgpu.md#mig-room)), and on SR-IOV more than one instance per
GPU or any on a GPU that holds one (see
[vGPU on SR-IOV](gpu-vgpu.md#sr-iov-virtual-functions)).

Two more tests cover the allocator itself:

- **Brute-force oracle:** 4000 seeded clusters of one or two nodes, with
  Machines already on them, and Machines with several device requests
  (whole GPUs, MIG profiles, NICs, `sameNuma`, `samePcieRoot`, NUMA
  policies). On every node, an exhaustive search of the simulated hardware
  must agree with the allocator: no assignment missed (same MIG exceptions),
  no invalid one produced, and the search limit never reached.
- **Pending instances:** random create and release streams on one vGPU GPU
  (MIG or time-sliced, with and without SR-IOV), where everything held,
  created or not, must fit the GPU.

`internal/topology` adds a brute-force comparison over random vGPU parents of
other shapes (framebuffer pools, count-only profiles), also with parents
sharing SR-IOV GPUs next to NIC physical and virtual functions, and
benchmarks:

```bash
go test ./internal/topology -run '^$' -bench Allocate -benchmem
```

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
- What a real SR-IOV vGPU driver reports on its virtual functions. The
  harness's version (one instance each, from a pool the GPU shares) is the
  same assumption Kairon makes.
- DRA claims, migration, preemption, quotas and CPU or memory pressure.
- Performance.

The scenarios call the scheduler functions that kairon-controller calls, not
the controller's reconcile loop or the API server.

## Known limits it records

- After the node has created MIG instances, Kairon can refuse a mix the GPU
  would take, because the driver's free counts prove less than is free. It
  errs towards Pending.
- The joint device search is bounded. A Machine whose requests need more
  than that many combinations stays Pending with a message saying the search
  stopped. None of the simulated clusters reach it.

## Cost of one allocation

One `Allocate` call on one node, on an Apple M6 laptop. Treat these as orders
of magnitude.

| Case | Time |
|---|---|
| 16 GPUs, placed one request at a time | about 1.3 us |
| 16 GPUs, needs the joint search | about 7 us |
| 16 GPUs, 8 aligned requests of 2 | about 8 us |
| Built to hit the search limit, 16 vGPU parents that all differ | about 8 ms |
| The same, 40 parents | about 32 ms |
| The same, 16 parents, `best-effort` over 4 NUMA nodes (two searches) | about 15 ms |

The scheduler runs this per node: a Machine that hits the limit on each of
100 nodes of the 16-parent kind cost about 0.9 s per scheduling attempt, and
it is retried while it stays Pending.

## Defects it has found

All are fixed, with regression tests:

- Pending vGPU instances on one SR-IOV virtual function did not reduce the
  others, so a GPU could be allocated several times over
  (`internal/topology/physfn_test.go`).
- A cold migration did not hold its target GPU for the rest of the reconcile
  tick, so other migrations and pending Machines could be given it too
  (`internal/controller/gpu_migration_alloc_test.go`).
- A GPU with no reported PCIe root let `samePcieRoot` pick devices on
  different roots (scenario `unknown-pcie-root-is-not-shared`).
- Device requests were filled one at a time, so a Machine could stay Pending
  although an assignment existed
  (`internal/topology/joint_test.go`, `TestSimulatedStricterRequestListedLast`).
- Pending MIG instances were counted against each profile's own free count
  only, so a mix that fit was refused: after one pending `3g.40gb`, two
  `2g.20gb` (scenario `mig-pending-instances-leave-the-rest`). Without
  framebuffer sizes, pending instances of other profiles were not counted at
  all (`internal/topology/mig_test.go`).

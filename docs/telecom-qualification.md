# Telecom qualification plan

**Status: a plan with a little single-node lab evidence.** Kairon is **not**
telecom-ready and is not qualified for telecom workloads (virtual network
functions, 5G core, IMS, vRouter or UPF-style data planes). Only a few cases
have produced a result, all on one shared single-socket host (see "Drill
status"); every case that needs two NUMA nodes, an SR-IOV VF, 1Gi hugepages,
a second node or a traffic generator is "not run". This plan lists what has
to be tested, on what hardware, and what each result lets us claim. Results go
into [`COMPATIBILITY.md`](COMPATIBILITY.md) as dated rows, the same way the
other lab drills do, and a feature's label changes only through
[`stability.json`](stability.json) once its rows pass. A drill counts as
passed only when its `COMPATIBILITY.md` row says `pass`.

## Where we are

What exists, with the evidence behind it (see [`STATUS.md`](STATUS.md)):

| Building block | State |
|---|---|
| NUMA binding, CPU pinning, hugepages (qemu backend only) | Shipped. Single-NUMA case passed on a 12-CPU, one-NUMA-node host on 2026-10-11. |
| Topology-aware placement (`spec.topology`, `spec.devices`) | Experimental. Three single-NUMA rows passed on 2026-10-11. The multi-NUMA, GPU+NIC and SR-IOV rows and the four phase 1 rows added since (`nic-same-numa`, `cross-numa-refused`, `hugepage-1g`, `no-double-allocation`) are **not run**: the lab host has one NUMA node, no SR-IOV function and no 1Gi hugepages. |
| VFIO passthrough with an administrator allowlist, DRA claims | Shipped, not exercised with a NIC under load. |
| `kaironctl doctor --telecom` | Exists, unit-tested with fake objects only, **ran once on the demo host, API checks only (no `--node-ssh`): 9 ok, 3 warn, 0 fail, 1 skip** (`Baseline: doctor`). Per capable node, from NodeTopology, Node labels and Machines: NodeTopology published and `numaBinding`, `pinnable-cpus` label parses and every CPU is on a NUMA node (count per node), 2Mi and 1Gi hugepages per NUMA node (warns without 1Gi), allocatable SR-IOV VFs, NICs and GPUs (warns on none or an unknown NUMA node), and which Machines use `spec.devices` or `spec.topology`. From the API alone it **cannot see** the kernel command line (`isolcpus`, `nohz_full`, IOMMU), a real-time kernel or PTP, and says so in an info line. With `--node-ssh TARGET` (or `local`; `--node NAME` when there are several capable nodes) it reads those from the host over ssh and warns on gaps: isolation vs the `pinnable-cpus` label, IOMMU groups, 1Gi hugepages, cpufreq governor, `/dev/ptp*`; RT kernel is info. Unit-tested with a fake runner only; the read-only probe was checked by hand against the demo host, and the `Realtime: host-isolation` row is the only recorded `--node-ssh`-style reading (it **failed**: that host is untuned) |
| Authoring and inspection | `kaironctl create --topology-policy/--hugepage-size/--hugepages/--cpu-pinning/--device` ([guide](guides/machine-topology.md#from-the-cli)), `kaironctl node topology NODE [-o json\|yaml]`, the dashboard Machine form's **CPU pinning, hugepages and devices** section (`spec.topology`, hugepages, CPU pinning, `spec.devices`; QEMU only, checked in the form and by the API) and `kaironctl import preflight --audit` with the `telecom` scope ([guide](guides/machine-image-import.md#optional-hardening-and-identity-audit); the rules files have not been run through a live `guestkit`). Unit-tested; none of them has been used in a lab drill |
| Live migration | Preview. Two-host lab run on 2026-10-14; the `NeedsRecovery` drill passed 5 of 6 runs. |
| Controller HA | Leader-election takeover is "coarse" (up to about a minute); not measured against a target. |
| eBPF edge on every VM interface | Preview, single-host lab. Behaviour for VMs that forward other hosts' traffic is untested. |

Known gaps this plan has to close or document (grep of the docs and charts,
not a code audit, so treat each as "verify first"):

1. No `vhost-user` network interface and no multi-queue virtio-net.
   `vhost-user` appears only for disks and virtiofs. DPDK is mentioned as a
   use case in [`guides/machine-cpu-numa.md`](guides/machine-cpu-numa.md) with
   no tested setup. The code read, a minimal design and the lab cases it would
   need are in [`telecom-dpdk-gap.md`](telecom-dpdk-gap.md); that is a proposal,
   nothing in it is built.
2. No real-time kernel guidance and no PTP or precise time sync story.
   `doctor --telecom --node-ssh` now reports `isolcpus`, `nohz_full`, the
   governor and `/dev/ptp*` on a host, but only reports; it does not set them.
3. SCTP (untested): `MachineNetworkPolicy` rules accept `sctp` as a protocol
   ([network-policy guide](guides/network-policy.md)) and `kaironctl expose`
   takes `--protocol SCTP`. Whether the eBPF edge forwards SCTP, including
   multi-homed associations, has not been tested.
4. Live migration of a VM that holds a passthrough or SR-IOV device is
   refused: the controller blocks the migration with a message that VFIO
   devices cannot live-migrate and says to use a cold migration
   (`internal/controller/controller.go`, documented in the
   [topology guide](guides/machine-topology.md#migration)). The plan tests
   the refusal and the cold path rather than hoping for live migration.
5. No telecom or NFV framing, and no orchestration-layer integration.
   Whether one is needed depends on the target customer (see "Decisions
   needed").

## Drill status

Which cases have a script, and what the rows in
[`COMPATIBILITY.md`](COMPATIBILITY.md) say today (all dated 2026-12-02 unless
noted, all on the one shared single-socket demo host). Scripts print
`COMPATIBILITY.md` rows and report "not run" when the host cannot exercise a
case; `scripts/lab-run.sh` runs them (`topology`, `telecom-baseline`,
`telecom-devices`, `telecom-nic`, `telecom-dataplane`, `telecom-network`; the
disruptive or hour-long `telecom-upgrade` and `telecom-realtime` run only when
named).

| Phase | Script | Recorded results |
|---|---|---|
| 0 | [`lab-telecom-baseline.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-telecom-baseline.sh) | `host-description` and `doctor` **pass** (one NUMA node, tg3 NICs only; doctor 9 ok, 3 warn). `host-tuning`, `two-socket`, `sriov-nic`, `second-host`, `selftest-full`, `throughput-zero-loss` and `latency` are "not run" (the last two need a traffic generator and are not automated) |
| 1 | [`lab-topology.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-topology.sh) | `nodetopology`, `single-numa` and `unsatisfiable` **pass** (2026-10-11). `multi-numa`, `gpu-nic`, `sriov` and the four new cases `nic-same-numa`, `cross-numa-refused`, `hugepage-1g`, `no-double-allocation` are "not run" |
| 2 | [`lab-telecom-dataplane.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-telecom-dataplane.sh) | All seven `Dataplane:` cases "not run" (need a VF, 1Gi hugepages, a DPDK guest image and a traffic generator via `--traffic-cmd`; the script does not generate traffic). `cross-numa` stays manual |
| 3 | [`lab-telecom-nic.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-telecom-nic.sh) | All three rows "not run". `vhost-user-net-support` records the gap (no `vhost-user-net` NIC in the Machine CRD) rather than passing or failing; the decision is open, see [`telecom-dpdk-gap.md`](telecom-dpdk-gap.md). It is not yet in `STATUS.md` |
| 4 | [`lab-telecom-devices.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-telecom-devices.sh) | `pinned-cpu-exhaustion` **passes** (single node). `live-migration-with-vf`, `cold-migration-with-vf` and `hotplug-nic` are "not run". `maintenance-with-vf` has no row; node failure uses [`lab-node-failure-drill.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-node-failure-drill.sh) and has no telecom row |
| 5 | [`lab-telecom-upgrade.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-telecom-upgrade.sh); [`lab-inject-controller-failover.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-inject-controller-failover.sh), [`lab-scale-smoke.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-scale-smoke.sh), [`lab-live-soak.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-live-soak.sh) | `Upgrade: rolling` and `Upgrade: rollback` "not run" (disruptive, opt-in). The other three scripts exist; no run with traffic or against telecom targets is recorded |
| 6 | [`lab-telecom-realtime.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-telecom-realtime.sh) | Opt-in. `Realtime: host-isolation` **fail** (host has no isolation settings, as expected of an untuned host); `Realtime: cyclictest` and `Timing: ptp` "not run" (no guest exec inputs; no `ptp4l`). No real-time measurement exists |
| 7 | [`lab-telecom-network.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-telecom-network.sh) | All eight `Network:` cases "not run" |

Phase 8 is a checklist, not a drill.

## Workload profiles

The plan tests three profiles, in this order, because each builds on the
one before:

| Profile | Typical workload | What it needs |
|---|---|---|
| **A. Pinned, latency-sensitive** | IMS, session border control, signalling | Dedicated CPUs, one NUMA node, hugepages, steady latency |
| **B. SR-IOV / DPDK data plane** | vRouter, UPF, firewall, load balancer | A: plus SR-IOV virtual functions on the VM's NUMA node, line-rate packet I/O, a guest that forwards traffic that is not its own |
| **C. Timing-sensitive** | RAN-adjacent, vDU | B: plus real-time scheduling and PTP |

Profile C is a gap assessment first. Do not promise it until phase 6 says so.

## Lab requirements

| Item | Requirement | Why |
|---|---|---|
| VM hosts | Two or more, identical, bare metal, two sockets (two or more NUMA nodes) | Multi-NUMA rows; migration between like hosts |
| NIC | SR-IOV capable (for example Mellanox ConnectX-5/6 or Intel E810), on both hosts, with VFs enabled | SR-IOV rows, DPDK |
| IOMMU | Enabled in firmware and kernel (`intel_iommu=on` or `amd_iommu=on`) | VFIO |
| Hugepages | 1 GiB pages reserved at boot (Kairon does not reserve them) | Profiles A and B |
| Host CPU isolation | `isolcpus`, `nohz_full` and `rcu_nocbs` on the cores given to guests, `kairon.zyvor.dev/pinnable-cpus` label set | Profiles A to C. Host tuning is the operator's job; record exactly what was used |
| Traffic generator | A separate host with a NIC on the same switch, running TRex or `pktgen` | Phase 2 |
| Switch | Port access on the same L2 segment; jumbo frames enabled | Phases 2 and 7 |
| PTP | A PTP-capable NIC and a grandmaster (or a software one) | Phase 6 only |
| Kubernetes | The version `docs/COMPATIBILITY.md` last used, two or more nodes | All |
| FluxVM | A build that reports `host.topology` and `numaBinding: true`; record the commit | All |

Record the full hardware, firmware, kernel, BIOS and kernel command line in
the first row of every phase. A telecom reader will ask for them.

## Method

- Every case produces one `COMPATIBILITY.md` row: case, result, date, node,
  notes. A case that cannot run says **not run** and why. No case is
  reported as passing from a run on different hardware.
- Reuse the existing drills. New drills follow the same pattern as
  [`scripts/lab-topology.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-topology.sh): it needs
  `KAIRON_KUBE_*`, prints rows, and reports "not run" when the hardware
  cannot exercise a case. New scripts are listed below as **new**.
- Numbers need targets that are agreed before the run (see "Decisions
  needed"). Where this plan proposes a starting target it says so. Any
  target can be changed, but not after seeing the results.
- A run is three repetitions. Report the worst, not the mean, for latency.

## Phase 0: baseline

1. Record hardware, firmware, kernel, command line, and host tuning.
2. Bare-metal baseline on both hosts with the traffic generator: zero-loss
   throughput at 64, 512 and 1518 bytes, and latency percentiles
   (p50, p99, p99.9, max) for the same DPDK application the guest will run.
   Every later result is reported as a fraction of this.
3. `kaironctl doctor` and `kaironctl selftest --profile full` pass on both
   hosts.

Exit: a baseline table in the report, and a hardware description.

## Phase 1: close the open topology rows

Run [`scripts/lab-topology.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-topology.sh) with
`--node=<each host>`. These rows are already defined and currently "not run":

| Case | Needs |
|---|---|
| `Topology: multi-numa` | A host with two NUMA nodes |
| `Topology: sriov` | An allowlisted VF on the Machine's NUMA node |
| `Topology: gpu-nic` | A GPU and a NIC under one PCIe root; skip if no GPU in the lab and record "not run" |

Added to the script (their rows are "not run" so far):

| Case | Pass when |
|---|---|
| `Topology: nic-same-numa` | A `sameNuma` NIC VF and the Machine's CPUs and hugepages are on the same NUMA node (`status.appliedTopology`, `numactl`/`sysfs` inside and outside the guest) |
| `Topology: cross-numa-refused` | A `single-numa-node` Machine whose only VF is on the other NUMA node stays Pending with `TopologyUnsatisfiable` |
| `Topology: hugepage-1g` | The VM's memory is on 1 GiB pages, and a Machine asking for more than the pool stays Pending rather than falling back |
| `Topology: no-double-allocation` | Two Machines asking for the last VF: one runs, one stays Pending; delete the first and the second schedules |

Exit: the three existing rows and the four new rows pass on at least one
two-socket host.

## Phase 2: SR-IOV and DPDK data plane (profile B)

Guest: a Linux image with DPDK and `testpmd` (and the vendor driver), 4 to 8
pinned vCPUs, 1 GiB hugepages, one VF. Traffic from the generator host.

| Case | Measure | Pass when |
|---|---|---|
| `Dataplane: vf-l2fwd` | Zero-loss throughput at 64, 512, 1518 B | At least the agreed fraction of the bare-metal baseline (proposed starting point: 90 percent at the same core count) |
| `Dataplane: latency` | p50, p99, p99.9, max over 10 minutes | Within the agreed bound of the baseline |
| `Dataplane: pinning-effect` | Same test without `cpuPinning` and hugepages | Report only: shows what the settings buy |
| `Dataplane: cross-numa` | Same test with the VF on the wrong NUMA node (forced) | Report only: the cost the scheduler avoids |
| `Dataplane: noisy-neighbour` | Run a CPU and memory stress VM on other cores of the same socket | Throughput and p99.9 stay inside the bound |
| `Dataplane: vf-stop-start` | Stop and start the VM | The same VF comes back, traffic resumes, no leaked VF |
| `Dataplane: vf-delete` | Delete the VM | The VF is free and reusable; no process or hugepage leak on the host |

Exit: rows with numbers. If the targets are missed, the report says by how
much and the likely cause; it does not adjust the target.

## Phase 3: virtual NIC options (gap work)

Phase 2 uses a passthrough VF. Many telecom deployments also need a
software path.

1. Measure the plain `virtio-net` path (kernel vhost) with the same DPDK
   test as a floor.
2. Establish with FluxVM whether `vhost-user` networking exists or is
   planned. If it does not, record the gap as a finding and decide, with the
   owner of FluxVM, whether to build it. Do not claim it. The Kairon side of
   that finding, with a proposed design, is in
   [`telecom-dpdk-gap.md`](telecom-dpdk-gap.md).
3. If it exists, add `Dataplane: vhost-user-net` with the phase 2 measures.

Exit: either a row, or a gap entry in `STATUS.md` with an owner.

## Phase 4: lifecycle with real devices

| Case | Pass when |
|---|---|
| `Devices: live-migration-with-vf` | The migration ends `Blocked` with the VFIO reason and the VM keeps running on its source node. A live migration that succeeds, or any sign of two running copies, is a failure |
| `Devices: cold-migration-with-vf` | The VM moves and gets a VF on the target, on the right NUMA node |
| `Devices: maintenance-with-vf` | `node maintenance enter` handles VF and pinned VMs as documented; exit restores them |
| `Devices: node-failure` | With [`lab-node-failure-drill.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-node-failure-drill.sh): pinned, hugepage, VF VMs recover on the other host. Record time to detect, to fence, and to serve traffic |
| `Devices: pinned-cpu-exhaustion` | When pinnable CPUs run out, new Machines stay Pending with a clear reason and nothing is oversubscribed |
| `Devices: hotplug-nic` | Hot-adding and removing a NIC on a running VM works and does not disturb existing VFs |

Exit: rows with recorded times. These give the honest recovery numbers
a customer will ask for.

## Phase 5: availability, scale and upgrade

| Case | Script | Pass when |
|---|---|---|
| Controller failover | [`lab-inject-controller-failover.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-inject-controller-failover.sh) | Takeover time recorded; running VMs and traffic unaffected |
| Scale | [`lab-scale-smoke.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-scale-smoke.sh) | The agreed VM count creates, runs and deletes within the agreed time; record controller and node CPU and memory |
| Soak | [`lab-live-soak.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-live-soak.sh), with traffic running | 72 hours with no VM restart, no leaked VF, hugepage or tap, and p99.9 within the bound |
| `Upgrade: rolling` | [`lab-telecom-upgrade.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-telecom-upgrade.sh) (`kaironctl upgrade`); script written, not run; disruptive and opt-in | Controller, node and UI upgrade with running traffic; VMs keep running and packet loss during the upgrade is recorded |
| `Upgrade: rollback` | [`lab-telecom-upgrade.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-telecom-upgrade.sh) (`kaironctl rollback`); script written, not run; disruptive and opt-in | The same, back to the previous release |

Exit: availability numbers measured, not estimated.

## Phase 6: timing and real-time (profile C gap assessment)

Run first as an assessment. Failing here is a finding, not a blocker for
profiles A and B.

| Case | Pass when |
|---|---|
| `Realtime: cyclictest` | `cyclictest` in the guest on isolated vCPUs, 1 hour under load: report max latency; compare with the host |
| `Realtime: host-isolation` | Document which host settings Kairon needs and which it can verify. The API-visible part exists as `kaironctl doctor --telecom` (see below); checking `isolcpus`, `nohz_full` and the IOMMU exists as the opt-in host-side check `doctor --telecom --node-ssh`; a node-agent field that publishes them without ssh does **not** exist yet (**new**) |
| `Timing: ptp` | A guest keeps within the agreed offset of a PTP grandmaster using the host clock path (`ptp_kvm` or VF hardware timestamping); record the offset and what was needed |

Exit: a go or no-go for profile C and the list of required changes.

## Phase 7: network behaviour

These matter because a VNF is not an ordinary VM.

| Case | Pass when |
|---|---|
| `Network: forwarding-guest` | A routing VM forwards traffic for addresses that are not its own. Anti-spoofing (`spec.network.antiSpoof`) is opt-in and off by default, so this should work by default; test it on and off. With it on, source addresses other than the Machine's are dropped (`spoof_ip`), so a forwarding VNF must leave it off, and the guide should say so |
| `Network: sctp` | SCTP associations (including multi-homing) work through the edge, and `MachineNetworkPolicy` can allow and deny them |
| `Network: ipv6` | Dual-stack guest, policy and flows work for IPv6 |
| `Network: vlan-qinq` | Tagged and double-tagged frames pass |
| `Network: jumbo` | An MTU of 9000 works end to end |
| `Network: multicast` | Multicast reaches and leaves the guest |
| `Network: multi-nic` | Several NICs on different networks, with policy per NIC |
| `Network: policy-overhead` | Throughput and latency with and without policy on the edge, for non-passthrough NICs |

Driven by [`scripts/lab-telecom-network.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/lab-telecom-network.sh)
(`--node`, `--image`, `--bridge`; `--bridge-b` for `multi-nic`; a way into the
guests by ssh or the guest agent). Not yet run on any host.

Exit: each row passes or becomes a documented limit.

## Phase 8: security and operations evidence

This is a checklist, not a test run. The aim is that the answers exist when
asked:

- Signed images and SBOM (exists; point to the release).
- Admin access: roles, audit log, retention and export.
- Network exposure of node and controller ports.
- Secrets handling and certificate rotation for the webhook and migration
  mutual TLS (see the production profile notes in the README).
- Backup and restore of the cluster state (`docs/runbook-backup-restore.md`).
- A support and patch policy for the telecom release.

## What each phase lets us claim

| After | We can say, and only this |
|---|---|
| Phase 1 | "Topology-aware placement works on multi-NUMA hardware with SR-IOV VFs" and the label can be reviewed |
| Phase 2 | "A pinned SR-IOV guest reaches X percent of bare-metal throughput and Y latency on this hardware" |
| Phase 4 | Recovery times for pinned and device-holding VMs |
| Phase 5 | Measured controller failover, scale and upgrade behaviour |
| Phase 7 | Which telecom network behaviours work |
| All phases | "Qualified on hardware H for profiles A and B", with the report attached |

Until then the README and sales material should not say "telecom-ready".

## Decisions needed before starting

1. **Target workload and customer.** Profile A or B first? Does the
   customer need an orchestration-layer integration, or is the Kubernetes
   API enough? This decides how much of phase 8 and any NFV-specific work is
   in scope.
2. **Acceptance targets.** Throughput fraction, latency bound, recovery
   time, failover time, soak length. The numbers in this plan marked
   "proposed" are starting points only.
3. **Hardware.** Two bare-metal, two-socket hosts with SR-IOV NICs and a
   traffic generator. Nothing in the current labs has this.
4. **FluxVM scope.** Whether `vhost-user` networking and any real-time or
   PTP support belong in FluxVM, and who owns them.
5. **Who runs it.** The soak and node-failure runs need a lab that is not
   shared with CI runners or other projects' workloads.

## Order of work

Phase 0 and 1 first: they need only the hardware and the existing scripts.
Phases 2 and 4 follow. Phase 3 can run in parallel as a FluxVM question.
Phase 5's soak starts as soon as phase 2 passes, because it runs for days.
Phases 6 to 8 can run alongside the soak.

Where that stands: the single-node parts of phases 0, 1, 4 and 6 have been run
(see "Drill status"), and they mostly confirm what the hardware lacks. The
next real step is hardware, not code: two identical two-socket hosts with an
SR-IOV NIC, reserved 1Gi hugepages and isolated CPUs, plus a traffic
generator host. Until phases 0 and 1 pass there, phases 2 and 4 stay "not run".

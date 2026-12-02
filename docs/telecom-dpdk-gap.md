# Telecom DPDK and vhost-user networking: gap and design

**Status: an investigation and a proposal. Nothing here has been built or
run.** Every statement about Kairon cites the file and line read in this
worktree (commit `8c3674d`). FluxVM's source is not in this repository, so
every statement about what FluxVM can do is marked **unverified** unless a
Kairon file records it. Companion to
[`telecom-qualification.md`](telecom-qualification.md), whose phase 3 asks
exactly this question.

## Summary

| Capability | Kairon today | Evidence |
|---|---|---|
| SR-IOV VF passthrough (VFIO) for DPDK | Supported (qemu only); not run under load | below |
| Hugepage-backed guest memory | Supported (qemu only) | below |
| `vhost-user` network interface | **Absent** | no match in `internal/`, `deploy/crd.yaml` |
| Multi-queue virtio-net | **Absent** (no field, no wire value) | no match |
| DPDK-specific host setup (hugepages, vhost socket, PMD) | **Absent**; documented as the operator's job | `docs/guides/machine-cpu-numa.md:30-39` |
| Multi-queue for disks | Present (`queues` on disks) | `deploy/crd.yaml:4498-4502` |
| `vhost-user` for disks | Present | `deploy/crd.yaml:4489` |

## What works today

**Passthrough NICs.** `spec.devices` are passed to FluxVM as
`vfio_devices` (`internal/fluxvm/client.go:155`, set at `:628`), qemu only
(`:562-564`). This is the supported DPDK path today: the guest runs a vendor
PMD on a VF. The qualification plan lists it as shipped but "not exercised
with a NIC under load" ("Where we are" in `docs/telecom-qualification.md`).

**Hugepages and NUMA.** `spec.resources.hugepages`, `numaNode` and `cpuSet`
map straight to FluxVM's `hugepages`, `numa_node` and `cpuset`
(`internal/fluxvm/client.go:163-165`, `:630-632`) and are refused on
non-qemu backends (`:555-557`). The guide describes the guest memory as a
`memory-backend-file` on `/dev/hugepages` with `prealloc=on`
(`docs/guides/machine-cpu-numa.md:32-35`). It does not say `share=on`
(**unverified**, see "FluxVM requirements"). Kairon does not reserve host
hugepages (`:36-39`). Elastic memory is refused with hugepages
(`internal/fluxvm/client.go:570-572`).

**Software NICs the API offers.** `spec.network.mode` is `user`, `tap` or
`macvtap` (`deploy/crd.yaml:3987-3993`, `internal/model/network.go:70`).
`BuildNetworkMap` forwards only `mode`, forwards, tap name, bridge, MAC,
netns, parent, macvtap mode, `dataplane_mode`, `anti_spoof`, `learn_ip` and
`qos` (`internal/fluxvm/network.go:468-545`). There is no NIC model, queue
count, MTU or offload key in that map. `macvtap` with `passthru` mode is a
kernel path, not a userspace one.

**Extra NICs.** `spec.network.extraInterfaces` hot-adds bridged NICs, tap
mode only, at most 3 (`internal/model/network.go:106-116`,
`deploy/crd.yaml:4123-4143`). The node agent calls
`Flux.HotplugNIC(id, bridge, mac)` (`internal/agent/devices.go:187`), and
that call sends only `bridge` and `mac`
(`internal/fluxvm/client.go:855-859`). An extra NIC cannot be vhost-user or
multi-queue.

**vhost-user exists for disks only.** `spec.disks[].io.bus` accepts
`vhost-user-blk` and `io.queues` accepts 1 to 64
(`deploy/crd.yaml:4489`, `:4498-4502`). A `vhost-user-blk` disk makes Kairon
send `shared_memory: true` at create (`internal/fluxvm/client.go:139-141`,
`:686-688`; test at `internal/fluxvm/client_test.go:18-31`). This proves two
things: FluxVM has a shareable-memory switch on create, and Kairon already
knows how to set it. It does not prove FluxVM can serve a vhost-user NIC
(**unverified**). The guide says the disk is served by a separate
`qemu-storage-daemon` (`docs/guides/machine-storage-nvmeof.md:108-110`).

**Edge integration assumes a tap.** The eBPF edge, anti-spoofing, learned
IPs and QoS are configured on the network map for a tap
(`internal/model/network.go:94-101`: "learn ... on the tap"); FluxVM loads
the program and Kairon does not (`docs/ebpf-fluxvm-integration.md:29`). A
vhost-user NIC has no host tap, so policy, flow records, anti-spoof and QoS
would not apply to it (inference from the above; **unverified** against
FluxVM).

## What is missing

1. **No vhost-user NIC.** No API field, no wire field, no validation, no
   docs. The qualification plan already records this as a finding
   ("Known gaps" and phase 3 in `docs/telecom-qualification.md`); the code read here
   agrees.
2. **No multi-queue virtio-net.** A single-queue virtio-net caps a guest
   DPDK or kernel data plane at one core of RX and TX. Nothing in
   `NetworkSpec` or `ExtraInterface` carries a queue count
   (`internal/model/network.go:69-112`, `:119-125`).
3. **No vhost-user host prerequisites check.** `kaironctl doctor --telecom`
   checks topology, hugepages and VFs, but not a vhost-user socket
   directory, a shared hugepage mount or the vswitch
   ("Where we are" in `docs/telecom-qualification.md`).
4. **No capability signal.** `GetRuntimeCapabilities` returns migration,
   snapshot, backup and host fields only (`internal/fluxvm/diagnostics.go:49-57`),
   and the file says its answers are diagnostic, not used for gating
   (`:40-47`). There is no way for Kairon to ask whether a node can do
   vhost-user NICs. `RuntimeHostCapability`'s fields were not read
   (**unverified**).
5. **Interactions are undefined.** Live migration of a VM with vhost-user
   NICs, hibernation, hotplug and edge policy have no stated behaviour.
   Today VFIO devices block live migration (`internal/controller/controller.go:774`)
   and moving a hibernated VM to another node needs no direct-datapath or macvtap NIC
   (`docs/guides/machine-hibernate.md:114-115`); a vhost-user NIC needs its own
   rule.
6. **No tested DPDK guest or traffic path** ("Drill status", phase 2 in `docs/telecom-qualification.md`).

## Minimal design

Scope: qemu backend, Linux hosts, one new NIC kind, no vswitch management.

### API fields (Kairon)

Add to `NetworkSpec` (`internal/model/network.go:69`) and the CRD
(`deploy/crd.yaml:3987`), and to `ExtraInterface` (`internal/model/network.go:119`):

```yaml
spec:
  network:
    mode: tap                 # primary stays as today
    queues: 4                 # new: virtio-net queue pairs, 1-64, default 1
    extraInterfaces:
    - name: n3
      bridge: br-n3           # existing
      type: virtio            # new: virtio (default) | vhost-user
      queues: 4               # new
      vhostUser:              # new, only with type: vhost-user
        socketPath: /run/vswitch/n3.sock   # created by the vswitch
        mode: client          # qemu is the client; the vswitch is the server
  resources:
    hugepages: true           # required with vhost-user (see below)
```

Rules, enforced by CEL in the CRD and again in `internal/model` (same
pattern as `ValidateExtraInterfaces`, `internal/model/network.go:137`):

- `type: vhost-user` requires `resources.hugepages: true`, the qemu backend,
  and a `socketPath` under an administrator-allowlisted directory (the same
  idea as the VFIO allowlist; this allowlist itself is new).
- `type: vhost-user` excludes `bridge`, `antiSpoof`, `qos`, `learnIP` and
  `MachineNetworkPolicy` for that NIC, with a message saying why (no host
  tap).
- `queues` above the guest `vcpus` is rejected.
- `type: vhost-user` blocks live migration with a preflight message, as
  `spec.devices` does (`internal/controller/controller.go:774`), until a lab
  row proves otherwise.
- Primary NIC as vhost-user is out of scope for the first cut: extra
  interfaces only, which already have a 3-NIC cap and a reconcile loop.

### Wire (Kairon to FluxVM)

- `BuildNetworkMap` (`internal/fluxvm/network.go:468`): emit `queues` for the
  primary NIC.
- `HotplugNIC` (`internal/fluxvm/client.go:856`): take an options struct and
  send `queues`, `type` and the socket path. The current signature takes only
  bridge and MAC, so its caller changes (`internal/agent/devices.go:187`).
- Hotplug cannot pass `shared_memory` after boot, so vhost-user needs it at
  create. Reuse the existing switch: set `payload.SharedMemory = true` when
  any extra interface is vhost-user (next to `internal/fluxvm/client.go:686-688`).
  Adding one to a running VM that booted without it must be refused with
  "needs a restart".

### Node agent changes

- `reconcileInterfaces` (`internal/agent/devices.go:165-210`) learns the new
  fields; `status.attachedInterfaces` records type, queues and socket.
- Check the socket path exists and is on the allowlist before calling
  FluxVM; surface a Condition when the vswitch has not created it.
- Publish a node label or NodeTopology field when the node can serve
  vhost-user (derived from FluxVM capabilities once available), and make the
  scheduler filter on it the way it filters on hugepages.
- Extend `kaironctl doctor --telecom` with: hugepage mount present, socket
  directory exists and is writable, vswitch process visible (best effort,
  reported as info when it cannot be seen).
- Kairon does not start or configure OVS-DPDK, VPP or any vswitch. That
  stays the operator's job, the same posture as hugepage reservation
  (`docs/guides/machine-cpu-numa.md:36-39`).

### FluxVM requirements (all unverified; confirm with the FluxVM owner)

1. A create and hotplug NIC variant that attaches a `vhost-user` chardev
   netdev (`-chardev socket,...` plus `-netdev vhost-user,queues=N`) instead
   of a tap.
2. Multi-queue virtio-net on tap and macvtap: `queues=N` on the netdev, with
   `mq=on` and vectors sized to match on the device.
3. Guest memory shareable with the vswitch. Hugepage backing must be
   `share=on`; today the guide shows the object without it
   (`docs/guides/machine-cpu-numa.md:32-35`). `shared_memory` already exists
   (`internal/fluxvm/client.go:139-141`) but its combination with
   `hugepages` is not shown anywhere in the repo.
4. A capability entry in `GET /v1/runtime/capabilities`
   (`internal/fluxvm/diagnostics.go:90`) so Kairon can refuse early.
5. Defined behaviour on VM stop, restart and delete: do not remove the
   vswitch's socket; reconnect on restart.
6. A statement on migration, hibernation and edge policy for these NICs
   (Kairon proposes: all refused for now).

### Out of scope

DPDK-in-guest image building, vswitch lifecycle, OVS and VPP flow
programming, vDPA, and the primary-NIC case.

## Lab cases that would qualify it

New rows for `COMPATIBILITY.md`, in `scripts/lab-telecom-devices.sh` or a new
`scripts/lab-telecom-dpdk.sh` run by `scripts/lab-run.sh`, following the
"not run" convention of the existing drills
("Method" in `docs/telecom-qualification.md`). Hardware as in the plan's lab table
("Lab requirements") plus a vswitch (OVS-DPDK or VPP) on each host.

| Case | Pass when |
|---|---|
| `Dataplane: crd-validation-vhost-user` | The API rejects vhost-user without hugepages, with `bridge`/`antiSpoof`/`qos`, with a non-allowlisted socket, and with `queues` above vCPUs. Runs without special hardware |
| `Dataplane: virtio-queues` | A Machine with `queues: 4` shows 4 queue pairs in the guest (`ethtool -l`) and traffic spreads across them (`/proc/interrupts`) |
| `Dataplane: virtio-queues-throughput` | Multi-queue throughput exceeds single-queue at the same vCPU count; report numbers, no pass threshold until targets are agreed |
| `Dataplane: vhost-user-attach` | A vhost-user extra NIC attaches to a vswitch socket; guest `testpmd` (virtio PMD, hugepages) sees the port and the link comes up |
| `Dataplane: vhost-user-net` | The plan's phase 2 measures (phase 2 in `docs/telecom-qualification.md`) against the agreed fraction of the bare-metal baseline, and against the kernel virtio floor from phase 3 |
| `Dataplane: vhost-user-no-share-refused` | A VM booted without shared memory and then given a vhost-user NIC is refused with the restart message, and the VM keeps running |
| `Dataplane: vhost-user-stop-start` | Stop, start and delete the VM: the vswitch socket and ports survive, traffic resumes, no leaked hugepage, tap or process |
| `Dataplane: vhost-user-migration-refused` | Live migration ends `Blocked` with the vhost-user reason; the VM keeps running on the source |
| `Dataplane: vhost-user-numa` | Socket, hugepages, vswitch PMD cores and the guest are on one NUMA node (`status.appliedTopology`, `numactl`) |
| `Dataplane: vhost-user-policy-bypass` | The docs and API state that policy and anti-spoof do not apply; a `MachineNetworkPolicy` selecting the Machine reports the NIC as unmanaged rather than silently passing |

## Order of work

1. Confirm the FluxVM requirements above and who owns them (decision 4,
   "Decisions needed" in `docs/telecom-qualification.md`). Nothing else starts before this.
2. Multi-queue virtio-net on the existing tap path: smallest change, no new
   host dependency, useful on its own.
3. vhost-user extra NIC: validation first, then wire, then agent.
4. Lab rows and the `doctor --telecom` extension.

## Not verified

- Anything FluxVM does or does not support for NICs (source not in this
  repo).
- Whether FluxVM's hugepage backend is `share=on`.
- The fields of `RuntimeHostCapability`.
- Whether `macvtap` or the edge handle multi-queue taps correctly.
- Line numbers are for commit `8c3674d` and will drift.

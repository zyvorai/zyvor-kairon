# Features

[Back to the README](https://github.com/zyvorai/zyvor-kairon/blob/main/README.md) · [Maturity and evidence](MATURITY.md) · [What ships](WHAT_SHIPS.md)

**Stable:** `Machine` and `MachineSet` (instance types, NUMA and CPU pinning, Windows guests, PVC and CSI boot, virtiofs volumes, cloud-init, port forwards, CPU and memory hotplug, pause and halt), capacity-aware scheduling, quotas and disruption budgets, cold migration and evacuation, CSI snapshots with guest quiesce, controller HA, and the dashboard with SSO and VNC console. [What ships →](WHAT_SHIPS.md)

**Preview:** secure live migration over mutual TLS with `NeedsRecovery`, the eBPF VM edge (`MachineNetworkPolicy`, `NetworkSecurityGroup`), and the MCP server. [Maturity and evidence →](https://github.com/zyvorai/zyvor-kairon/blob/main/README.md#maturity)

**Experimental** (shipped, but not yet through hardware qualification):

| | |
|---|---|
| **Agent sessions (experimental)** | An `AgentSession` is a sandbox VM with a git workspace, a compiled egress, filesystem and process policy, budgets, checkpoints, live forks and an event ledger. Commands can wait for an admin's approval; credentials are granted without the guest seeing them. Mac nodes on FluxVM 0.4.8+. [Guide →](guides/agent-sessions.md) |
| **Agent sandboxes (experimental)** | Not working on a default install ([known issues](https://github.com/zyvorai/zyvor-kairon/blob/main/README.md#known-issues)). `spec.lifecycle` pauses idle Machines, wakes them on connect and deletes them after a maximum lifetime; paused warm pools, per-claim usage, `Sandbox` classes in both SDKs. [Guide →](guides/agent-sandboxes.md) |
| **Cross-cluster DR (experimental)** | A `MachineProtectionPlan` replicates a group of Machines to S3 and keeps their specs and restore points on a second cluster with RPO and RTO objectives. `kaironctl dr failover` brings them up in dependency order, `--planned` with nothing lost; `kaironctl dr test` restores copies into an isolated network. [Guide →](guides/cross-cluster-dr.md) |
| **Node maintenance and DRS (experimental)** | `kaironctl node maintenance enter NODE` cordons a node and migrates its Machines away. DRS (`-drs-mode recommend\|automatic`) balances reserved CPU and memory, or moves Machines off nodes under measured pressure; `kaironctl drs plan` previews it. [Guide →](guides/node-maintenance-drs.md) |
| **Virtual networks (experimental)** | `VirtualNetwork`: isolated IPv4 networks routed in eBPF with a Geneve overlay, per-network gateway, egress SNAT and floating IPs. [Guide →](guides/virtual-networks.md) |
| **Elastic memory (experimental)** | Run more Machine memory than the node has: guaranteed minimums, a virtio-balloon reclaim loop and a `KaironMemoryPressure` signal the scheduler respects. [Guide →](guides/machine-elastic-memory.md) |
| **Hibernate (experimental)** | `spec.powerState: Hibernated` saves RAM and device state to disk and frees the node; resume continues the same boot. [Guide →](guides/machine-hibernate.md) |
| **Topology-aware placement (experimental)** | NUMA, GPU, NIC and NVMe locality: the scheduler picks the node, exact CPUs, NUMA memory and PCI devices together. [Guide →](guides/machine-topology.md) |
| **vGPU profiles and GPU health (experimental)** | `spec.devices[].profile` gives a Machine a slice of a GPU (NVIDIA vGPU or MIG-backed), scheduled by free instances and GPU memory; unhealthy GPUs are skipped. [Guide →](guides/gpu-vgpu.md) |
| **Accelerator profiles (experimental)** | A `MachineAcceleratorProfile` names an accelerator shape (count, vendor or vGPU profile, memory, one PCIe root, one NUMA node, an RDMA NIC); Machines ask for it with `spec.accelerators`. [Guide →](guides/accelerator-profiles.md) |
| **NVMe-oF storage (experimental)** | Kairon's CSI driver provisions `nvme-tcp` and `nvme-rdma` volumes with native multipath; raw Block volumes boot Machines in place. [Guide →](guides/machine-storage-nvmeof.md) |
| **Incident bundles (experimental)** | `kaironctl diagnose machine --deep`: one redacted tar.gz with the Machine's cluster state plus QMP, cgroup, console, dataplane and pcap from its node. [Guide →](guides/machine-incident-bundle.md) |
| **Mac Fabric (experimental)** | Several Macs as one pool: `spec.apple` places `vz` Machines by chip, macOS, Rosetta, nested virtualization and Thunderbolt Bridge, and a `MacNetwork` joins Machines on different Macs. Run against simulated Macs so far. [Guide →](guides/mac-fabric.md) |
| **Fleet automation (experimental)** | Opt-in Redfish fencing, balancing, autoscaling, backup and recovery plans, template claims, usage CSV and a Fleet dashboard. [Guide →](guides/enterprise-fleet.md) |

**Also included:**

- **Images and import:** a `MachineImage` catalog (disk or ISO, pinned by digest), OCI containerDisk, `spec.cdroms` install media, and `kaironctl import ova` / `import kubevirt` with `preflight` ([VMware guide](guides/migrate-from-vmware.md)).
- **Pools and claims:** `MachinePool` keeps booted Machines ready and a `MachineClaim` binds one in a single reconcile tick ([guide](guides/machine-pools.md)); `kaironctl fork` forks a running Machine ([guide](guides/machine-fork.md)).
- **Backups and snapshots:** `MachineBackup` with guest freeze, incremental S3 backups with GFS retention (experimental), and `MachineSnapshotSchedule` with daily times and retention ([backup](guides/machine-backup.md) · [schedules](guides/machine-snapshot-schedules.md)).
- **Live changes:** hot-attach PVC disks and hot-add NICs ([guide](guides/machine-hotplug.md)), per-disk IOPS and bandwidth limits ([guide](guides/disk-qos.md)), preemption by Halt ([guide](guides/preemption.md)), tenant fence ([guide](guides/tenant-fence.md)).
- **Operations:** `kaironctl doctor`, `connectivity test`, `logs`, `events`, `sysdump`, `explain`, `audit`, `history` and `rollback`; Prometheus metrics and alerts, opt-in OpenTelemetry ([observability](guides/observability.md)).
- **SDKs and automation:** Python and TypeScript SDKs, digest-pinned recipes, disposable-VM GitHub Actions and Terraform composition ([ecosystem kit](https://github.com/zyvorai/zyvor-kairon/blob/main/ecosystem/README.md)). Experimental operations: [Rehearsal](guides/rehearsal.md) and [advanced operations](guides/advanced-operations.md).

What changed in each version: [RELEASE_NOTES.md](https://github.com/zyvorai/zyvor-kairon/blob/main/RELEASE_NOTES.md).

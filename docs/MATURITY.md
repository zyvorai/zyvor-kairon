# Kairon maturity and evidence

What was tested, the status of each area and what was actually run.

[Back to the README](https://github.com/zyvorai/zyvor-kairon#readme)

## Maturity

### Tested in December 2026

One node (k3s, Ubuntu 26.04, KVM), running a build of `main`. It is not a production or multi-node certification, and it is the code released as v0.10.13 ([release notes](https://github.com/zyvorai/zyvor-kairon/blob/main/RELEASE_NOTES.md)).

| Status | What |
|---|---|
| **Works** | Create a Machine from an OCI image · halt, start, pause, resume, delete · MachineSet scale and delete · VM-state checkpoint save and restore, repeated · disk export of a Halted image-booted Machine (qcow2; the file was not downloaded or checked) · self-test `standard` profile: boot, serial console, stop/start, pause/resume, CPU hot-add, usage and events (network check skipped) · Diagnose · dashboard New machine form and pickers |
| **Experimental** | Everything marked experimental under [Features](https://github.com/zyvorai/zyvor-kairon#features), plus adaptive live migration and incremental S3 backups. This test promoted none of them |
| **Not yet covered** | Live migration · multi-node and HA · S3 backups and changed-block tracking · CSI disk snapshots · fleet operations · image store · AI assistant and model serving · guest filesystem freeze · packet capture download · SSH and RDP exposure · user roles and SSO · GPU · DR · live fork · backends other than QEMU |

"Not yet covered" means this test did not exercise it. The table under [Overall status](#overall-status) records the project's labels and their earlier evidence.

### Known issues

| Issue | State |
|---|---|
| Agent sandboxes and Firecracker fail on a default install: no guest kernel is present | Open |
| A slow create is cancelled | Fixed on `main` here ([#440](https://github.com/zyvorai/zyvor-kairon/pull/440)) and in FluxVM ([#1082](https://github.com/zyvorai/zyvor-fluxvm/pull/1082)), both needed; not yet re-tested on a host |
| Power actions can take tens of seconds | One cause, a silent guest agent, is fixed on `main` ([#439](https://github.com/zyvorai/zyvor-kairon/pull/439)); not yet re-tested on a host |
| Memory use is under-reported after a checkpoint restore | Open ([details](guides/machine-resource-limits.md)) |

### Overall status

| Area | Status |
|---|---|
| `Machine` lifecycle, MachineSet, instance types, quotas, budgets | Stable |
| Capacity-aware scheduling, node-scoped watches, controller HA | Stable |
| Cold migration and evacuation | Stable |
| Secure live migration and `NeedsRecovery` | Preview, two-host lab run 2026-10-14, both directions on matched QEMU; `NeedsRecovery` drill passed 5 of 6 runs, one unexplained failure; not yet in nightly CI ([COMPATIBILITY](COMPATIBILITY.md)) |
| Adaptive live migration (auto-converge, post-copy switch, zstd) | Experimental, adaptive lab cases passed on a two-host lab 2026-10-14, nightly workflow not yet ([COMPATIBILITY](COMPATIBILITY.md)) |
| eBPF VM edge, flows, drops, capture | Preview, single-host lab green |
| CSI snapshots with guest quiesce | Stable |
| `kairon-ui` with SSO and VNC console | Stable |
| MCP server for AI agents | Preview, CI end-to-end with the official SDK |
| CPU/memory hotplug | Grow-only (QEMU) |

<details>
<summary><strong>Telecom workloads: not telecom-ready.</strong></summary>

The pieces exist (NUMA and CPU pinning, hugepages, topology-aware placement with `spec.topology` and `spec.devices`, VFIO and SR-IOV passthrough on the QEMU backend) and there is tooling around them: `kaironctl create --topology-policy/--hugepage-size/--device`, `kaironctl node topology`, `kaironctl doctor --telecom` (with `--node-ssh` to read the host's isolation, IOMMU, hugepages, governor and PTP devices), the dashboard Machine form's "CPU pinning, hugepages and devices" section and `kaironctl import preflight --audit`. None of it has run on telecom hardware: the only lab host has one socket, no SR-IOV VF and no 1Gi hugepages, so the multi-NUMA, SR-IOV, data-plane, network and upgrade rows are "not run" and the one real-time host check failed on that untuned host. There is no `vhost-user` or multi-queue virtio-net NIC ([gap and design](telecom-dpdk-gap.md)). The plan, drill status and exit criteria are in [docs/telecom-qualification.md](telecom-qualification.md); evidence is in [COMPATIBILITY](COMPATIBILITY.md).

</details>

<details>
<summary><strong>What was actually run.</strong></summary>

Two-host live migration ran on a real lab on 2026-10-14: cold, source failure, controller failover, all three adaptive cases and post-copy source failure pass in both directions on matched QEMU 10.2.1. Plain pre-copy under a heavy write load did not converge, and the `NeedsRecovery` drill passed 5 of 6 runs with one unexplained failure that left a migration in `Adopting`. There is no live + eBPF run and no nightly CI yet, so it stays Preview. v0.10.4 and later were verified by unit tests and CI; see [TEST_REPORT.md](https://github.com/zyvorai/zyvor-kairon/blob/main/TEST_REPORT.md) for what was run on real hosts. Honest gaps live in [docs/STATUS.md](STATUS.md); what comes next is in [ROADMAP.md](https://github.com/zyvorai/zyvor-kairon/blob/main/ROADMAP.md).

</details>

**v0.11.0 is a release candidate** (`v0.11.0-rc1`); the latest release is v0.10.14. See the [release notes](https://github.com/zyvorai/zyvor-kairon/blob/main/RELEASE_NOTES.md) for its behaviour changes, upgrade steps and known issues. The v0.11.0-rc1 chart and images have not been installed on a host yet. The v0.10.12 chart and `kaironctl` were installed on a fresh single-node K3s VM and passed `kaironctl selftest --profile standard` (6 passed, 2 skipped). v0.10.13 and v0.10.14 were also installed and passed the `quick` self-test ([what was run](getting-started.md#tested-with-not-minimums)); the `standard` and `full` profiles are not recorded for them. A fresh 0.10.6 install upgraded with `kaironctl upgrade`, with no Machines carried across, passed the `quick` self-test afterwards. Versions 0.10.7 to 0.10.10 were skipped. v0.10.3 fixed the install and upgrade path. v0.10.2's default `helm install` cannot pull its images (it asks for `0.10.2`, the images are tagged `v0.10.2`); upgrade to v0.10.3 or later, or pin the image tags as the [release notes](https://github.com/zyvorai/zyvor-kairon/blob/main/RELEASE_NOTES.md) describe.

---

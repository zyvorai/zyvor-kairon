# Roadmap

Open work only, not dated commitments. What has shipped is in [`RELEASE_NOTES.md`](RELEASE_NOTES.md) and
[What ships](docs/WHAT_SHIPS.md).

## Prove it on real hardware

- [ ] Install, upgrade and self-test of the current release on a real host, recorded in [`docs/COMPATIBILITY.md`](docs/COMPATIBILITY.md).
- [ ] Green multi-host migration matrix (cold + live + live-eBPF) on the Zyvor lab
  - [ ] Lab vars/secrets: `KAIRON_HW_MACHINE`, `KAIRON_HW_TARGET_NODE` (the nightly fails without them), `KAIRON_UI_URL`, `KAIRON_UI_TOKEN`, `KAIRON_HW_EBPF_MACHINE` (core profile), `KAIRON_HW_IMAGE`, `KAIRON_HW_SOURCE_SSH`, `KAIRON_HW_TARGET_SSH`, `KAIRON_HW_POSTCOPY_MACHINE` (full profile) -- [list](docs/runbook-migration-matrix.md#what-is-still-missing-for-a-green-nightly)
  - [ ] Live pre-copy under load passing (failed 2026-10-14: did not converge at the lab's link speed; not a configuration gap)
- [ ] Multi-Mac cluster verification (Mac Fabric on real Macs: vz Machines on several Macs, Rosetta and nested virtualization in a guest, MacNetwork traffic over Thunderbolt; Thunderbolt RDMA, macOS guests; remaining limits: [runbook](docs/runbook-multi-mac-fabric.md#known-limits))
- [ ] Cross-cluster DR proven on two real clusters: the `DR:` rows passed on one cluster (two namespaces), and two clusters, separate buckets, a real partition, real external-dns and a floating IP moving between clusters are still `not run` in [`COMPATIBILITY.md`](docs/COMPATIBILITY.md#cross-cluster-dr). Bring-up steps and limits (cold restore only, no live cross-cluster migration, image-booted Machines only, peer tokens rotated by hand) are in [`runbook-cross-cluster-dr.md`](docs/runbook-cross-cluster-dr.md).
- [ ] Hibernate: resume on another node has not run on real hardware, and there is no `fsfreeze` or disk snapshot taken with the saved RAM.

## Network fabric (eBPF edge)

See [`docs/network-fabric.md`](docs/network-fabric.md). Kairon consumes what the dataplane emits; it does not load BPF.

- [ ] **FluxVM / PacketWolf emit process and latency on existing dumps.** Enrich `GET /v1/vms/{id}/network/flows` and `…/drops` (and optionally `…/stats`) with the field contract in [`docs/ebpf-fluxvm-integration.md`](docs/ebpf-fluxvm-integration.md). The decoder, `kaironctl network`, Network panel process badge, `kairon_net_flow_rtt_seconds`, and `kairon_net_flows_attributed_total` already consume those fields when present.
- [ ] **Optional `Attributor` in `internal/fluxvm`**, wired as `ebpfedge.Chain`, only if the dataplane exposes a lookup that is not already on the dump. PacketWolf stays out of this repository.
- [ ] **Guest-vs-host PID from the guest agent** when the host only sees a vhost thread. Scope must be set; do not overwrite a guest PID with a host one.
- [ ] **Agree `vectors.json` with FluxVM's BPF in CI.** The userspace engine pins 17 cases; nothing in this repo runs them against `fluxvm_tc.bpf.o` yet.
- [ ] **Reachable L7 and XDP policy fields** on `Machine` / `MachineNetworkPolicy`. `Decide` already models `allowL7` and an XDP-eligible drop flag.
- [ ] **Two-host conntrack restore** on a real pair of nodes. Unit tests and FluxVM's restore path exist; a two-host run is still missing.

## Packaging and platform

- [ ] A public Krew index entry (`kubectl krew install kairon` still needs a PR to kubernetes-sigs/krew-index; scaffolding, a custom index under `plugins/`, and the submission steps are in [CLI](docs/CLI.md#install-via-krew) and [Releasing](docs/RELEASING.md#public-krew-index)).
- Cluster API infrastructure provider ("Kubernetes clusters made of Kairon Machines") -- experimental in `cluster-api/`, unreleased, never booted on FluxVM. See `docs/guides/cluster-api.md` for what is tested and what is open.
- Confidential VM policy (SEV-SNP/TDX): blocked upstream until FluxVM supports it.

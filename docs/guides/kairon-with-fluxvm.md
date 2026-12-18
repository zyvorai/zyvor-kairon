# Kairon with FluxVM

Kairon is the Kubernetes layer; FluxVM is the hypervisor daemon that actually runs each VM. This page says which
component talks to which, and what that means when something goes wrong. To install both, follow
[Install](../getting-started.md).

## What talks to what

```
kaironctl / kubectl / dashboard
        |  Kubernetes API (Machine, MachineMigration, ... custom resources)
   kairon-controller  ---- schedules, never calls FluxVM
        |  writes spec / reads status via the Kubernetes API
   kairon-node (DaemonSet, one per labelled node, hostNetwork)
        |  HTTP to fluxvmURL, default http://127.0.0.1:7788
   FluxVM daemon on the same node  ---> QEMU / KVM guests
```

- **`kairon-node` is the only Kairon component that calls FluxVM.** The controller, `kairon-ui` and `kaironctl` do not.
  The dashboard reaches a node's FluxVM only through `kairon-node`'s console relay.
- `kairon-node` runs as a DaemonSet with `hostNetwork: true`, on nodes labelled `kairon.zyvor.dev/capable=true`.
  That is why FluxVM can stay on the host's loopback (`node.fluxvmURL`, default `http://127.0.0.1:7788`): no Service, no
  port exposed. The node's health port (`node.healthPort`, 32302) is on the host's real port space.
- The migration adapter `kairon-migration-adapter-fluxvm` also calls FluxVM, with the same token rules.
- The node runs as UID 65532 without capabilities. Anything it must read or write on the host has to be reachable by
  that UID: the image cache (`node.imageCacheDir`), FluxVM's per-VM directory for the VNC console (ACL, see
  [Install](../getting-started.md#vnc-console)), and `node.diskDirs` for export and cloning. FluxVM's own AppArmor
  profile, if any, must allow those paths too.

## Authentication

FluxVM answers `401` to every request, loopback included, once it has any `[[auth.tokens]]`, `[[auth.users]]` or OIDC
entry. The Kairon side of that is a bearer token in a Secret, mounted into `kairon-node`.

| Kairon | Authenticated FluxVM |
|---|---|
| v0.10.12 and earlier (released) | **Not supported.** No token flag, no chart value; the `KAIRON_FLUXVM_TOKEN` fallback is ignored. Run FluxVM without authentication, which also rules out Studio sign-in on that host |
| `main`, unreleased (next release, not yet cut) | `kairon-node --fluxvm-token-file PATH` (fallback env `KAIRON_FLUXVM_TOKEN`, then `FLUXVM_TOKEN`), chart `fluxvm.tokenSecretName` and `fluxvm.tokenSecretKey` (default `token`) |

On v0.10.12 the failure is silent from Kairon's side: Machines go to `Error` with `fluxvm GET /v1/vms?name=...: HTTP 401`
in `kubectl -n kairon-system logs ds/kairon-node`, while `kaironctl doctor` and `/readyz` stay green. Full setup,
rollout order, rotation and rollback: [Running Kairon against an authenticated FluxVM](fluxvm-authentication.md).

## Networking: tap and netns

A Machine's `spec.network.mode` decides what FluxVM builds:

- `user` (the default): QEMU user-mode networking. Simple, but a current FluxVM blocks guest **outbound** traffic until
  the Machine has an [egress policy](machine-egress.md), so a cloud-init that installs packages fails until you set one.
  Network policy and the eBPF flow views do not apply to it.
- `tap` with `netns: true` (and `dataplaneMode: ebpf`): FluxVM creates a tap device in a per-VM network namespace and
  owns the eBPF dataplane. Kairon only declares policy. This is the path for [network policy](network-policy.md),
  flows and drop reasons. See [Network Fabric](../getting-started.md#network-fabric-ebpf-edge) and
  [Machine networking](machine-network.md).

## Fork needs more than a Machine

[`kaironctl fork`](machine-fork.md) asks FluxVM to snapshot a running parent and restore N children from it. That needs
FluxVM's in-tree KVM engine, not only QEMU, and the FluxVM vsock **guest agent** inside the guest for the default
`unique` identity mode (a guest without the agent can be forked with `--identity best-effort`). Not verified in the
clean-room walk-through of the install path.

## What was verified

On a fresh Ubuntu 24.04 VM with k3s, FluxVM from `main` (0.4.35) with **no authentication**, and `kaironctl` v0.10.12:
install, `kaironctl doctor` (all ok) and `kaironctl selftest --profile quick` (control plane, boot, power: passed). With
FluxVM authentication on, the same released Kairon could not manage any Machine (the `401` above).

## See also

- [Install](../getting-started.md) and [Troubleshooting](../troubleshooting.md)
- [Chart README](https://github.com/zyvorai/zyvor-kairon/blob/main/charts/kairon/README.md)
- [Veyron](https://github.com/zyvorai/veyron/blob/main/docs/install.md), the optional console (not repeated here)
- [Install the whole stack](install-the-stack.md)

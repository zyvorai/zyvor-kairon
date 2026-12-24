# Design: installing FluxVM from inside the cluster

**Status: partly built.** The fresh install, upgrade, rollback and removal
described here exist as an experimental feature; what differs and what is still
missing is listed in [the guide](guides/managed-runtime.md). The text below is
the original proposal and This is a design for making a Kairon
install work the way a KubeVirt install does: apply one manifest, label the
nodes that should run VMs, and the cluster puts the VM runtime on them. No
code, chart value or manifest named here as new exists yet. Facts about
today's behaviour were read from `zyvor-kairon` (`b554218`),
[`zyvor-fluxvm`](https://github.com/zyvorai/zyvor-fluxvm) (`96a477f`) and
[`veyron`](https://github.com/zyvorai/veyron) (`d259c85`) on 2026-12-03.
Nothing was run on a host or a cluster; statements that follow from how
Linux, containers or Kubernetes behave, and were not tested here, say so.

## Recommendation in short

1. A **DaemonSet installer** (`kairon-runtime`), scheduled only on nodes that
   opt in by label, puts FluxVM on the host as an ordinary **systemd
   service**. FluxVM and the VM processes never run inside a pod.
2. The installer's payload is an **OCI image pinned by digest** that carries a
   **self-contained runtime tree** (FluxVM, QEMU and every helper). systemd
   runs the service with that tree as its root directory, so the host's
   package manager is not touched. This needs a spike first; the fallback is a
   mode that uses distro packages already on the host.
3. **One file**, `install.yaml`, holds Kairon and the runtime installer.
   Veyron is a **second file**, because a static manifest cannot make a
   component optional.
4. No new operator at first. The DaemonSet's rolling update gives one node at
   a time; a controller-driven rollout (drain, migrate, hold) comes later.
5. Existing host installs are **left alone** unless the operator asks for
   adoption.

Work in other repositories and release pipelines comes first: there is
currently nothing public an installer could pull (see
[Publication state](#publication-state)).

## Goals and non-goals

Goals:

- `kubectl apply --server-side -f install.yaml`, then label a node, gives a
  node that passes `kaironctl selftest`.
- Upgrade and roll back FluxVM from the cluster without stopping running VMs.
- Work on a plain Linux node with systemd and `/dev/kvm`, including K3s and
  Kubeza, with or without internet access.
- Verify what gets installed before it runs as root.

Non-goals: enabling virtualization in firmware, replacing or patching the node
kernel, managing host bridges or uplinks, distributing VM images, macOS nodes
(they use [their own path](macos.md)), and hosts without systemd.

## What exists today

### What FluxVM needs on a host

| Need | Detail | Source in `zyvor-fluxvm` |
|---|---|---|
| Binaries | `fluxctl` (also the daemon, `fluxctl serve`), `fluxvm-hypervisor`, `fluxvm-agent`, `fluxvm-guard`, the static guest agent; the unit runs `/usr/local/bin/fluxctl` | `packaging/files.txt`, `packaging/systemd/fluxvm.service` |
| eBPF objects | `/usr/lib/fluxvm/bpf/*.bpf.o` | `packaging/files.txt`, `docs/linux-package.md` |
| TCX helper | `/usr/libexec/fluxvm/fluxvm-tcx`. Built by `scripts/build-runtime-intelligence.sh`; **not listed in the Linux package manifest**. Without it, or below Linux 6.6, `FLUXVM_TCX=auto` falls back to clsact/tc | `crates/fluxvm-network/src/tcx.rs`, `docs/network-fabric.md` |
| Distro packages | QEMU system emulator and `qemu-img`, `cloud-localds`, `iproute2`, `dnsmasq`, `nftables`, `bpftool`, `libhivex0`, `libsystemd0` | `Dockerfile`, `scripts/bootstrap-host.sh` |
| Optional helpers | `swtpm` (vTPM), OVMF code and vars template (UEFI, Secure Boot), `virtiofsd` (shared folders), `qemu-storage-daemon` (incremental backup), Cloud Hypervisor, `ch-remote`, its firmware, Firecracker (the last four pinned by SHA-256) | `config.example.toml`, `docs/secure-boot-tpm.md`, `packaging/vendor.lock` |
| Kernel | `/dev/kvm`; the `nbd` module with `max_part=16` for guest disk customization; bpffs at `/sys/fs/bpf` and cgroup v2 under `/sys/fs/cgroup`; the default dataplane is native eBPF with `required = true`, so a kernel that cannot attach it fails VM creation | `scripts/bootstrap-host.sh`, `crates/fluxvm-cgroup`, `config.example.toml`, `deploy/k8s/configmap.yaml` |
| systemd unit | Root with ambient `CAP_NET_ADMIN`, `CAP_SYS_ADMIN`, `CAP_NET_BIND_SERVICE`, `CAP_NET_RAW`, `CAP_SYS_CHROOT`, `CAP_DAC_OVERRIDE`; `KillMode=process`; `Delegate=yes`; `LimitMEMLOCK=infinity`; writes `/var/lib/fluxvm`, `/run/fluxvm`, `/var/lock`, `/run/netns`, `/sys/fs/bpf`, `/var/lib/kubelet` | `packaging/systemd/fluxvm.service` |
| Configuration | `/etc/fluxvm.toml`; optional AppArmor profile and drop-in | `config.example.toml`, `deploy/apparmor/` |
| Other units | `fluxvm-agent` (fleet client), `fluxvm-bootstrap.timer` (pull upgrader), both off by default | `packaging/systemd/` |

`scripts/bootstrap-host.sh` installs neither `swtpm`, OVMF nor `virtiofsd`, and
the container `Dockerfile` has none of them, nor Cloud Hypervisor or
Firecracker. A runtime shipped by Kairon has to decide this list explicitly,
or `spec.firmware` Secure Boot, vTPM and shared folders will work on some
nodes and fail on others.

### How `kairon-node` talks to FluxVM

- HTTP to `--fluxvm-url`, default `http://127.0.0.1:7788`, from a
  `hostNetwork` pod (`cmd/kairon-node/main.go`, `charts/kairon/templates/all.yaml`).
- Optional bearer token from the `FLUXVM_TOKEN` environment variable only.
- Readiness is FluxVM's `/readyz`, falling back to `/healthz` on 404
  (`internal/fluxvm/client.go`); FluxVM serves both without a token.
- Optional features are probed per route (for example
  `GET /v1/runtime/capabilities`). There is **no declared minimum FluxVM
  version** that an installer could enforce.
- The two share the host filesystem by path: image paths under `--image-root`
  (`/var/lib/fluxvm/images`), `node.imageCacheDir` (created by hand today,
  owned by UID 65532), CSI staging and publish directories, and the VNC socket
  `<workspace>/vnc.sock`, which the console relay dials directly
  (`internal/consoleproxy`). The chart's `kairon-node` DaemonSet mounts no
  FluxVM state directory, and [`SECURITY.md`](https://github.com/zyvorai/zyvor-kairon/blob/main/SECURITY.md)
  records that socket permissions are left to the operator.
- The live-migration adapter is a second FluxVM client, as a host unit that
  `Requires=fluxvm.service` or as a chart-managed workload.

Today the chart assumes all of this is already there: the
[prerequisites](getting-started.md) ask for "KVM and a reachable FluxVM
service on each VM node".

### Ways to install FluxVM today

| Path | What it does | Gap for this design |
|---|---|---|
| `scripts/install.sh` | Downloads a release tarball, checks its `.sha256`, installs under a prefix | Run per host; by default the checksum comes from the same origin as the file (`--mirror` uses the signed channel instead); its `--service` steps omit the BPF directory (`docs/linux-package.md`) |
| `fluxvm-bootstrap` | Pull upgrader: Ed25519-signed channel and manifest, serial and expiry, waves, revocation, `/opt/fluxvm/<version>` with a `current` link, automatic rollback | Needs `bash`, `curl`, `openssl` 3, `jq` and a mirror; `packaging/release.pub` is not in the tree; its health check is `fluxctl --version` and `systemctl is-active`, not the API; not tested under real systemd (`docs/fleet-install.md`) |
| `deploy/k8s/daemonset.yaml` | Runs `fluxctl serve` in a pod, with a privileged `host-prep` init container | VMs live in the pod (next section); no `swtpm`, OVMF, `virtiofsd`, Cloud Hypervisor or Firecracker; its image notes say build and `host-prep` were not checked |
| Distro packages | `.deb` and `.rpm` up to 0.4.21 | Removed from releases since (`docs/linux-package.md`) |

### Publication state

Observed on 2026-12-03 with `gh api` and anonymous registry requests:

- `zyvorai/zyvor-fluxvm` lists one GitHub release and tag, `mac-v0.1.0`. No
  Linux tarball that `install.sh`, `publish-image.yml` or the pull installer
  expect can be downloaded from it.
- An anonymous pull of `ghcr.io/zyvorai/fluxvm` and of `ghcr.io/zyvorai/veyron`
  is refused (403). Veyron's chart values say its package is private.
- `ghcr.io/zyvorai/kairon-node` and the Kairon chart are anonymously readable,
  while the `zyvor-kairon` repository lists no GitHub releases or tags, so
  release-asset download URLs return 404.

An in-cluster installer is only as good as what it can fetch and verify. Public
(or documented pull-secret) FluxVM artifacts are a **prerequisite**, not part
of the installer.

## The constraint that decides the shape: VMs must outlive pods

KubeVirt runs each VM inside a launcher pod. Kairon deliberately does not (no
pod per VM), so something long-lived on the node has to own the VM processes.

- FluxVM spawns QEMU and Cloud Hypervisor as its own children in a new process
  group (`spawn_vmm`, `crates/fluxvm-core/src/process.rs`), then moves the VMM
  PID into `/sys/fs/cgroup/fluxvm.slice/<id>.scope` (`crates/fluxvm-cgroup`).
- The host unit uses `KillMode=process`, and `reconcile()` re-attaches to
  running PIDs. That is what makes a daemon restart or upgrade non-disruptive.
- `deploy/k8s/daemonset.yaml` has its own PID namespace (no `hostPID`). When
  the first process of a PID namespace exits, the kernel kills the rest, so
  restarting or upgrading that container ends its VMs. This follows from Linux
  semantics and was not tested here.

Making a containerized FluxVM safe would mean `hostPID`, a writable host cgroup
tree, and moving every helper (`virtiofsd`, `swtpm`, `dnsmasq`, not only the
VMM) out of the pod's cgroup, with a kubelet bug or eviction still able to take
all VMs down. A host systemd service already solves this.

## Options

| | A. FluxVM in a DaemonSet pod | B. DaemonSet installer, host service | C. Operator plus node installer | D. Node image or host package |
|---|---|---|---|---|
| Running VMs across a FluxVM upgrade | Lost (see above) | Kept (`KillMode=process`) | Kept | Kept |
| One-manifest install | Yes | Yes | Yes (manifest, then a CR) | No: separate OS tooling |
| Touches the host | Little | Unit, runtime tree, config, modules | Same as B | At build or package time |
| Per-node status and sequencing | DaemonSet | DaemonSet rollout and readiness | Custom resource, drain-aware | External |
| New code | Little | Installer binary | Installer, CRD, reconciler | Packages per distro, images per platform |
| Distro coverage | Any with KVM | systemd hosts | systemd hosts | One effort per distro; FluxVM dropped `.deb`/`.rpm` |
| Immutable OS | Partly | Where `/etc/systemd/system` and `/var/lib` are writable | Same | Best fit |
| Air gap | Mirror images | Mirror images | Mirror images | Mirror OS artifacts |

**Choose B.** C adds a CRD and a reconciler to coordinate what a DaemonSet
rollout already does for the first release, and would still need B's node-side
agent. `kairon-controller` is deliberately Go-stdlib-only
([dependency policy](DEPENDENCIES.md)); coordination can be added to it later
without an operator framework. D stays supported as **external** runtime mode:
an operator who bakes FluxVM into node images simply does not opt those nodes
in.

## Proposed design

### Components

| Piece | New? | Privilege | Job |
|---|---|---|---|
| `kairon-runtime` DaemonSet, namespace `kairon-runtime` | New | Privileged, `hostPID`, host root mounted; **no ServiceAccount token** | Preflight, verify, stage, configure, switch, check, roll back |
| `kairon-runtime` image | New | | Installer binary (Go standard library only), runtime tree, signed manifest |
| Host `fluxvm.service` | Generated from FluxVM's unit | As today | Runs FluxVM and owns the VMs |
| `kairon-node` | Small changes | Unchanged (non-root) | Reads the token from a file; publishes runtime version and installer state on its Node |

The installer needs no Kubernetes API access. It writes
`/var/lib/kairon/runtime/status.json`; `kairon-node`, which already runs on the
node and already patches its Node, reports it as an annotation and a
`KaironRuntimeReady` condition. The installer pod's readiness probe reads the
same file, so a failed node stops the rolling update.

It reaches systemd by entering PID 1's namespaces (or the host D-Bus socket);
the spike decides which.

### Opting a node in

```bash
kubectl label node worker-1 kairon.zyvor.dev/capable=true       # exists today: schedule Machines here
kubectl label node worker-1 kairon.zyvor.dev/runtime=managed    # new: let Kairon install FluxVM here
```

Two labels, because `capable=true` today means "FluxVM is already here".
Reusing it would make applying a new manifest start modifying every
hand-built node. (A single label is [open decision 2](#open-decisions).)

### Host layout

```
/var/lib/kairon/runtime/<version>-<digest12>/root/   self-contained runtime tree, read-only
/var/lib/kairon/runtime/current                      symlink, flipped atomically
/var/lib/kairon/runtime/status.json                  installer result
/etc/systemd/system/fluxvm.service                   marked "managed by kairon-runtime"
/etc/systemd/system/fluxvm.service.d/               operator drop-ins, never overwritten
/etc/fluxvm.toml                                     generated; previous copies kept
/etc/modules-load.d/kairon-runtime.conf              nbd and friends, so they survive a reboot
/var/lib/fluxvm, /run/fluxvm                         FluxVM state, same paths as today
```

The unit keeps the name `fluxvm.service`, because the migration adapter unit
requires it and two daemons must never share a state directory.

### Payload: self-contained tree (recommended) or host packages

**Self-contained tree.** The runtime image is built like FluxVM's `Dockerfile`
(release binaries on a digest-pinned Ubuntu base) plus the missing helpers
(`swtpm`, `virtiofsd`, OVMF, `fluxvm-tcx`, the `vendor.lock` binaries). The
installer copies it to the host, and the unit sets systemd's `RootDirectory=`
to it, with explicit binds for `/dev`, `/sys`, `/run`, `/var/lib/fluxvm`,
`/var/lib/kubelet`, `/var/lib/kairon`, `/var/lib/kairon-node`, `/etc/fluxvm*`
and any operator-listed image directories.

- Same QEMU, firmware and helpers on every distribution; no host package
  manager; air gap is one image; rollback is a symlink.
- Binaries run where the VMs can outlive them: a QEMU started from an old tree
  keeps that tree as its root. A tree is deleted only when no process uses it
  and it is neither `current` nor the rollback target.
- Costs: Kairon (or FluxVM) now ships QEMU and must patch it, publish an SBOM
  and meet the redistribution terms of GPL components; the image is large.

**Spike before committing** (none of this is verified): per-VM network
namespaces under `/run/netns` and BPF pins stay usable across a service restart
inside a `RootDirectory=` mount namespace; the host kernel's `modprobe nbd`
and guestkit work; AppArmor and SELinux hosts; `qemu-bridge-helper`; image,
CSI and Ceph paths outside the bind list; live migration between a
tree-installed and a host-installed node.

**Host packages (fallback).** The installer places only FluxVM's own files and
**checks** for distro packages, failing with the exact list. Installing them
with the host's package manager is possible but makes upgrades and uninstall
unpredictable, needs a mirror in an air gap, and is off unless asked for.
Distros differ in OVMF and QEMU paths, and FluxVM's binaries need glibc 2.35
(EL9 is excluded).

### What the installer does on a node

1. **Detect** an existing install (see
   [Coexistence](#coexistence)). Stop if found and not asked to adopt.
2. **Preflight**, read-only: `/dev/kvm`, architecture, kernel version,
   cgroup v2, bpffs, `nbd` available, free disk, port 7788 free, systemd
   version, AppArmor/SELinux mode. Report every failure at once.
3. **Verify** the payload's signed manifest and every file against it.
4. **Stage** into a new versioned directory; run the new `fluxctl doctor
   --host-only` there.
5. **Configure**: modules, config, token, unit; create the image directory and
   the image cache with the right ownership.
6. **Switch**: flip `current`, `daemon-reload`, restart.
7. **Check**: `/readyz` reports ok, the reported version matches, and VMs that
   were running are still running with the same PIDs.
8. **Roll back** to the previous tree on any failure in 6 or 7, remember the
   failed digest, and stay unready.

The steps and the failure memory follow `fluxvm-bootstrap`, which is the
reference to reuse. Rewriting it in Go removes the host's need for `jq` and
friends; the signed manifest format should be shared so one release is
installable by either.

### Configuration

A `kairon-runtime` ConfigMap holds cluster defaults (dataplane mode, default
bridge, firmware paths, extra image directories, Ceph storage reference), with
per-node-pool overrides through separate DaemonSets or node labels. The
installer renders `/etc/fluxvm.toml`, validates it with the new binary before
switching, and never edits a config it does not manage. Dataplane `cilium` or
`legacy` mode is a setting, not auto-detected.

## The single manifest

`install.yaml` is **generated** from the chart (a new `runtime.managed.enabled`
value), with every image pinned by digest, and published as a release asset
next to its signature. It is never hand-maintained. Generation belongs to the
release workflow and is out of scope for this document's pull request.

| File | Contents | Optional? |
|---|---|---|
| `install.yaml` | Namespaces `kairon-system` and `kairon-runtime`, CRDs, RBAC, `kairon-controller`, `kairon-node`, `kairon-runtime` and its ConfigMap | The Kairon baseline |
| `install-veyron.yaml` | Veyron, generated from its chart | Apply it if wanted |

```bash
kubectl apply --server-side -f install.yaml
kubectl label node worker-1 kairon.zyvor.dev/capable=true kairon.zyvor.dev/runtime=managed
kubectl apply --server-side -f install-veyron.yaml    # optional
```

Constraints found in the charts:

- A default `helm template` of the Kairon chart emits no Namespace, so the
  generator must add them, first in the file. Installing the namespace labelled
  for the `privileged` Pod Security level only on `kairon-runtime` keeps that
  grant narrow. (`kairon-node` uses `hostNetwork`, so `kairon-system` cannot
  be `restricted` or `baseline` either.)
- **A static manifest must contain no generated secrets.** Both charts use
  `lookup` and random generators, which in a rendered file would bake the same
  key into every install. Kairon's defaults render no Secret, but enabling the
  console or dashboard does. Veyron's `secret.yaml` renders a random JWT secret
  and falls back to the lab password `Admin@321` for the API key and admin
  login. Veyron therefore needs to generate its own secrets at first start (or
  the manifest must require a pre-created Secret) before
  `install-veyron.yaml` is safe to publish. CI should fail the generator on any
  `kind: Secret`.
- No webhook, migration TLS or other production-profile setting works without
  site-specific material, so `install.yaml` is the evaluation profile. Helm or
  `kaironctl` stay the way to do production values.
- `kubectl apply` never prunes. Objects removed in a later release stay until
  deleted; each release must list them.
- Moving between Helm and `install.yaml` is an ownership change and needs a
  documented procedure; do not support mixing them.

## Security

| Risk | Position and mitigation |
|---|---|
| The installer is root on every opted-in node. Whoever can edit its DaemonSet, its image reference or its ConfigMap has root there | Own namespace; tight RBAC; no ServiceAccount token in the pod; no listening port; opt-in label; the README says it plainly. ConfigMap keys that become command paths or bind mounts are validated against an allowlist |
| Anyone who can label a node can cause software to be installed on it | Treat node `patch` as privileged; document it. The label selects *where*, never *what* |
| The FluxVM API on loopback has no authentication by default (`AuthConfig`: empty tokens with `require = false` is admin). Any `hostNetwork` pod or local user can create privileged VMs | The managed config sets `auth.require = true` with a per-node random token in a root-owned file readable by group 65532. Needs `--fluxvm-token-file` in `kairon-node` and the same for the migration adapter. Adopted installs keep their auth until the operator changes it |
| A tampered or substituted payload | Image pinned by digest in the manifest. **And** the installer verifies an Ed25519-signed manifest (Go standard library, key built into the installer image, no network) covering every file, with a monotonic serial and a revocation list, as `fluxvm-bootstrap` does |
| The kubelet checks digests, not signatures | Document cosign verification of `install.yaml` and the images, and an optional admission policy. FluxVM's image is signed keyless and Kairon's release workflow uses keyless signing too; verifying those offline needs mirrored trust material, which has not been tested ([air-gapped](deploy/air-gapped.md)) |
| Signing key loss or theft | Two accepted keys for rotation; offline root key if possible; revocation shipped in the next installer image ([open decision 5](#open-decisions)) |
| Unpinned third-party binaries | Only `packaging/vendor.lock` entries, verified at image build; nothing is downloaded on a node. The firmware hash there is trust-on-first-download |
| Vulnerable QEMU or OVMF in a bundled tree | SBOM and scanning per runtime image, and a stated patch SLA. Running VMs keep the old binary until restarted or migrated: the status must show which VMs still run an old build |
| Weaker confinement than a hand-hardened host | Ship FluxVM's AppArmor profile and drop-in, adjusted for the new paths; report when a node runs unconfined |

## Upgrade and rollback with running VMs

**One node at a time.** `updateStrategy: RollingUpdate`, `maxUnavailable: 1`,
and readiness tied to the status file: a node that rolls back stops the
rollout. A canary is a second DaemonSet selecting a label value.

**What a restart does.** VMs, helpers and their trees stay. FluxVM's API is
unavailable for the restart, so `kairon-node` reports not ready and its calls
fail until it returns; `reconcile()` then re-attaches and repairs missing or
outdated eBPF attachment. Long-running operations through the daemon
(migration, backup, image import) can be cut. The installer therefore waits
while the node has such an operation in flight: `kairon-node` writes a hold
file on the host, with an expiry, that the installer honours.

**What a restart does not do.** A running VM keeps its old QEMU until it is
restarted or migrated. During a rollout, live migration can work in one
direction only: [`COMPATIBILITY.md`](COMPATIBILITY.md) records FluxVM refusing
a destination whose QEMU cannot boot the source's machine type. Upgrade
destinations first, and say so in `kaironctl migrate` errors.

**Order of components.** CRDs, then `kairon-controller`, then the runtime, then
`kairon-node`, but a single `kubectl apply` updates all at once. So each
release must keep `kairon-node` N working against runtime N-1 and the reverse,
and declare a minimum runtime version that `kairon-node` reports as a condition
instead of failing per Machine. The runtime DaemonSet's `updateStrategy` can be
set to `OnDelete` by operators who want to upgrade nodes by hand.

**Rollback.** The previous tree stays on disk, so rollback needs no network.
No downgrade guarantee for the records in `/var/lib/fluxvm` was found in
FluxVM's documentation.
Back up the state metadata (not disks) before each switch, support rollback by
one minor version only, and have CI prove it: start VMs on N-1, upgrade,
downgrade, check every VM is managed.

**Host-level changes** (kernel, `kvm` or `nbd` module reload, firmware) are not
the installer's job. They need the node drained first, with
[node maintenance](guides/node-maintenance-drs.md), which is experimental and
whose migration step has its own open qualification rows.

## Uninstall

| Action | Effect |
|---|---|
| Remove the `runtime` label | The installer pod leaves. **FluxVM and VMs keep running.** A pod that is being removed must never uninstall |
| Set `kairon.zyvor.dev/runtime=remove` | The DaemonSet selects `managed` and `remove`. Refuses while FluxVM has any VM record; otherwise stops and removes the unit, trees, token and module file it created |
| Same, plus an explicit purge setting | Also deletes `/var/lib/fluxvm` (disks). Never the default |

**`kubectl delete -f install.yaml` is dangerous**: it deletes the CRDs, which
deletes every Machine. Machines carry the
`kairon.zyvor.dev/runtime-cleanup` finalizer, so depending on ordering
`kairon-node` either destroys the VMs or is already gone and the deletion hangs.
`kaironctl uninstall` refuses while Machines exist; a static manifest cannot.
Options, to be decided ([open decision 6](#open-decisions)): ship CRDs in a
separate `crds.yaml` (two files to install, safe delete), or keep one file and
document the safe order. Either way deleting the manifest must leave host
FluxVM running.

An adopted install is uninstalled back to nothing only if asked; the saved
original unit and config are restored otherwise.

## Coexistence

| Found on the node | Behaviour |
|---|---|
| `fluxvm.service` or `/etc/fluxvm.toml` without the managed marker; a `.deb`/`.rpm` install in `/usr/bin`; something else on port 7788 | **Do nothing**, report `External`. `kairon-node` works with it as today |
| Same, with `kairon.zyvor.dev/runtime=adopt` | Refuse if `fluxvm-bootstrap.timer` is enabled or the version is outside the supported range; back up unit and config; keep `state_dir`, running VMs and the operator's config; replace the unit. Needs its own qualification: QEMU changes under existing VMs' next boot |
| A rootless `install.sh` install under a home directory | Report it; never adopt automatically (different `state_dir`) |
| FluxVM's `fluxvm-kube` DaemonSet (label `ragnarok.io/fluxvm-capable`) | Refuse: both own port 7788 and the host network objects |
| Kairon installed on the host by `scripts/deploy-remote.sh` (`kairon-node.service`) | Refuse and report: a host agent and the DaemonSet agent must not both reconcile one node, and a changed health port would let both start |
| K3s and Kubeza (built on K3s) | Supported target. Kubelet paths and containerd are untouched; images come through K3s's registry mirror or image import. To qualify: Kubeza's own CNI (nftables) and FluxVM's nftables NAT and bridges on one node; Cilium needs `dataplane.mode = "cilium"`. Removing K3s leaves FluxVM installed, so the docs need the `remove` step first |
| KubeVirt on the same node (Kubeza offers it as an add-on) | Both can use `/dev/kvm`; capacity accounting is not shared. Warn, do not block |
| Talos, Bottlerocket and other hosts without a writable systemd | Not supported; use external mode where FluxVM can be built in |

## Air-gapped sites

- Everything arrives as OCI images, so the mirrors a cluster already uses
  (for example K3s `registries.yaml` or an imported image archive) cover it.
  Whether Kubeza's offline bundle can carry these extra images was not checked. Release assets: `install.yaml`, its signature, an image list with
  digests, and the public keys.
- Verification uses the key inside the installer image: no Rekor, no mirror
  server, no GitHub.
- The installer never calls a package manager or downloads on the node in the
  self-contained mode. In host-packages mode the site's package mirror is a
  prerequisite and preflight says what is missing.
- VM images and the self-test image remain the site's job
  ([air-gapped](deploy/air-gapped.md)).

## Testing and status labels

The installer starts **Experimental** under
[feature stability](STABILITY.md). Proof needs real hosts: kind cannot show
that VMs survive a node-level upgrade. Minimum rows: fresh install (Ubuntu,
Debian, K3s, Kubeza), upgrade and forced rollback with running VMs checked by
PID and guest uptime, reboot, bad signature, failed health check halting the
rollout, adopt, remove, and air-gapped install.

## Phased plan

Sizes are rough estimates for one engineer: S under a week, M one to three
weeks, L three to six.

| Phase | Work | Size | Done when |
|---|---|---|---|
| 0. Publication (FluxVM and release owners) | Public or pull-secret Linux releases and image; package `fluxvm-tcx`; add `swtpm`, `virtiofsd`, OVMF and `vendor.lock` binaries to a runtime image; commit the release public key; define the compatibility range; fix Veyron's secret rendering and image access | M | An anonymous (or documented) pull and offline signature check work |
| 1. Spike | Self-contained tree under `RootDirectory=` on one disposable host; the unverified list above | S to M | Go or no-go on the payload, with evidence |
| 2. Fresh-node installer | Installer binary, runtime image, DaemonSet, preflight, verify, install, status; token auth and `kairon-node` changes | L | A labelled clean node passes `selftest --profile standard` |
| 3. Single manifest | Chart value, generator, no-Secret and digest checks, signing, `install-veyron.yaml` | M | Documented three commands work on a new K3s cluster |
| 4. Upgrade and rollback | Rolling update, halt on failure, state backup, migration interlock, version condition, old-tree cleanup | L | Upgrade and rollback drills pass with running VMs |
| 5. Uninstall, adopt, air gap | `remove`, `adopt`, conflict detection, offline rows | M to L | Rows pass on Ubuntu and Kubeza |
| 6. Fleet rollout (optional) | `kairon-controller` drives drain, migrate and upgrade, canaries and pauses; revisit a CRD | L | Only if 4 shows the DaemonSet rollout is not enough |

arm64 follows once FluxVM's arm64 package stops being marked experimental.

## Open decisions

1. **Payload:** self-contained tree (recommended, pending the spike) or host
   packages as the primary mode? The first makes Zyvor a QEMU distributor with
   a patching duty.
2. **Labels:** a separate `runtime=managed` opt-in (recommended), or `capable=true`
   alone for a closer KubeVirt feel, with detection as the only protection for
   existing hosts?
3. **Distribution and licence:** will FluxVM and Veyron images be public? If
   not, `install.yaml` needs a pull secret and is no longer one command. Who
   builds and signs the runtime image, FluxVM's pipeline (recommended) or
   Kairon's?
4. **Veyron:** a second file (recommended) or one combined file that always
   includes it?
5. **Keys:** which Ed25519 key signs runtime manifests, where it lives, and the
   rotation and revocation procedure.
6. **CRDs:** inside `install.yaml` (one command, unsafe delete) or in
   `crds.yaml` (recommended)?
7. **FluxVM API auth:** require a token on managed nodes from the first release
   (recommended)? It affects `fluxctl` use on the host.
8. **Upgrade default:** automatic rolling update on `apply` (recommended, with
   halt on failure) or `OnDelete`?
9. **Minimum platform:** which distributions and kernels are in the first
   support list, and is EL9 required (host-packages mode cannot serve it with
   today's glibc 2.35 build)?
10. **Kubeza:** should it ship the runtime as one of its verified add-ons?

## Not verified

No installer, runtime image or manifest was built. The behaviour of
`RootDirectory=` with FluxVM, VM loss under the existing FluxVM DaemonSet,
upgrade or downgrade compatibility of FluxVM state, K3s and Kubeza coexistence,
and the effort estimates are reasoning from code and documentation, not
measurements. Publication state was observed on one day and may change.

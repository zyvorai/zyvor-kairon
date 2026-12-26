# Kairon v0.11.0 (2026-12-26)

The release after v0.10.14: Pods and Machines share node capacity, live migration is safer, bridged Machines can have a static IP, nodes can
overcommit CPU, and several opt-in and experimental features are added.

## Security fixes

[GHSA-r3mw-q9g9-vrxj](https://github.com/zyvorai/zyvor-kairon/security/advisories/GHSA-r3mw-q9g9-vrxj): a namespace
could run more Machines than its `MachineQuota` allows, and a node could be overcommitted, in two ways:

- stopping a Machine, creating another in its place and starting the first one again;
- creating a Machine with `spec.nodeName` already set, which skipped placement.

A Machine in either state now has to fit its quota and its node before it starts. `kairon-controller` records the answer
in the new field `status.restart` and `kairon-node` waits for it, so **apply the CRDs first**: without them the field is
dropped and stopped or preassigned Machines never start. Then upgrade `kairon-controller`, then `kairon-node`. Starts
wait while the controller is down ([guide](docs/guides/machine-quotas.md#starting-a-powered-off-machine)).

Reported by [Safal Gupta](https://github.com/alphasafal).

## Also in this release

- **Blast radius preview.** Before stop, halt, power-cycle, delete, snapshot delete and evacuate, the dashboard's
  question lists what would be affected: the local root disk, volumes kept or deleted and their other users, port
  forwards, Services, MachineSet, pool and claim, disruption budgets and snapshots. `kaironctl` prints it with
  `--dry-run`, and before the delete and evacuate questions. What cannot be read is listed as "could not check"
  ([guide](docs/guides/dashboard-operations.md#blast-radius-preview)). New routes under `.../blast-radius`.
- **Upgrade note:** `kairon-ui` needs new read permissions: `list` on `services`, `persistentvolumeclaims` and
  `volumesnapshots`. The chart and `deploy/rbac.yaml` include them.
- **Delete question for Atlas volumes.** The dashboard said disks on claims are kept, but deleting a Machine deletes
  its Atlas volumes unless `atlas.retain` is set. It now says so.
- **Evacuate in the dashboard respects disruption budgets.** **Evacuate a node** migrated every Machine on the node,
  including ones a `MachineDisruptionBudget` protected or that were already migrating, which `kaironctl evacuate`
  leaves alone. Both now use the same code, with no override; the dashboard lists each Machine held back and why. API
  change: `POST /api/v1/migrations/evacuate` returns `skipped`, and 404 for an unknown node. Both also count a
  just-created migration against a budget. No new RBAC
  ([guide](docs/guides/machine-disruption-budgets.md#how-evacuate-uses-it)).
- **Show the command.** The dashboard shows the `kaironctl` or `kubectl` command behind a Machine's buttons and the
  New machine, migration and snapshot forms, with a copy button. A command that is not the same as the button (port
  forwards) is marked, and where there is none it says why. First-boot commands are never printed
  ([guide](docs/guides/dashboard-operations.md#show-the-command)).
- **Why is it stuck?** A Machine, migration or snapshot that is pending, failed, blocked or stuck deleting now gets
  one sentence, the evidence for it and a suggested fix, or `unknown` with the raw evidence. It is in the dashboard,
  in `kaironctl describe machine|migration|snapshot`, and as `why` in `diagnose` output. API change:
  `GET /api/v1/agent/diagnose/{namespace}/{kind}/{name}` also accepts `snapshot`, returns `why`, reports
  `healthy: false` when the object is stuck or its events or node could not be read, and no longer fails when only
  the events cannot be read. No new RBAC ([guide](docs/guides/dashboard-operations.md#why-is-it-stuck)).
- **Expiry in the dashboard and CLI.** `spec.lifecycle.maxLifetimeSeconds` was reachable only through
  `kaironctl create --max-lifetime`, YAML and the SDKs. The New machine form now offers never (default), 2, 8 or 24
  hours; the list and the Machine page show the time left, with Extend and Keep forever; and
  `kaironctl edit machine NAME --extend-lifetime 2h | --keep-forever` does the same. Extending raises the maximum,
  because the lifetime counts from creation or claim binding. Both need `patch` on `machines`
  ([guide](docs/guides/agent-sandboxes.md#max-lifetime)).
- **Expiry is re-checked before the delete.** `kairon-controller` reads an expired Machine again, so one extended or
  kept after the tick listed it is not deleted.
- **Missing data reads as unknown.** The Overview showed a failed attention check as a healthy fleet, `0` nodes to
  accounts that may not see nodes, and old numbers after a failed refresh without saying so. These now read
  `unknown`, or show how old the data is, and quota or node checks that cannot run are listed. API change:
  `GET /api/v1/overview` returns `"nodes": null` instead of `0` when the caller may not see nodes.
- **Static IP from the first boot.** A Machine with `spec.network.staticIP` asked DHCP on its first boot, because the
  address arrived as a file written after the network was up. `kairon-node` now also sends it as
  `cloud_init.primary_nic`, which needs a FluxVM newer than v0.4.36; an older one ignores it.
- **Guest agent after live migration.** FluxVM leaves the guest agent token out of VM records unless asked, and
  `kairon-node` did not ask, so an agent-enabled Machine moved by the FluxVM adapter kept running but its agent
  rejected the destination node (`unauthorized: missing or incorrect token`). `kairon-node` now requests the token
  for the migration receiver.
- **Per-Machine UEFI boot.** `spec.firmware: uefi` (qemu backend) boots a Machine with the node's `kairon-node --uefi-firmware` image (chart: `node.uefiFirmware`), so BIOS and UEFI Machines can share a node. `kaironctl import ova` sets it for an OVF with `firmware=efi`, and the KubeVirt converters map `firmware.bootloader.efi`. Unit tests only; not booted on a host ([guide](docs/guides/machine-image-import.md#uefi-guests)).
- **Upgrade note:** apply the new CRDs. Machines that `kaironctl` now creates from a UEFI source need `--uefi-firmware` on the node; setting only FluxVM's `qemu_ovmf_code` is no longer enough for them. Existing Machines are unchanged.
- **Upgrade fix.** The documented `kubectl apply --server-side` of the CRDs was refused on a Helm install
  (`conflict with "helm": .spec.versions`), leaving the changed CRDs on the old schema. The command now has
  `--force-conflicts`, including in `kaironctl upgrade --check` (which also pointed at the wrong repository), the CRD
  drift message and `kaironctl doctor`. CI now tests upgrades from v0.10.14 and v0.11.0-rc1
  ([upgrade testing](docs/guides/upgrade-testing.md)).

## Upgrading to v0.11.0

1. Apply this release's CRDs first; Helm does not upgrade `crds/`. Among the new fields is
   `spec.network.staticIP` and `status.restart` on Machines, which the old schema does not have:
   `kubectl apply --server-side --force-conflicts -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v0.11.0/deploy/crd.yaml`
2. Upgrade with `--reset-then-reuse-values` (Helm 3.14 or later), or with `kaironctl upgrade`:
   `helm upgrade kairon oci://ghcr.io/zyvorai/charts/kairon --version 0.11.0 -n kairon-system --reset-then-reuse-values`
3. **Do not use `--reuse-values`.** The new templates read values that older releases do not have, and the chart fails to
   render (`nil pointer evaluating interface {}.managed` from v0.10.14, `...{}.enabled` from v0.11.0-rc1).
4. `kairon-controller` now needs `list` on Pods across the cluster. The chart and `deploy/rbac.yaml` grant it; if you
   manage RBAC yourself, add it, or nothing new is placed.
5. Read the behaviour changes below before upgrading, in particular capacity reservation, the pre-copy migration
   timeout, the guest metadata guard and keeping the disk of a stopped image-booted Machine.

**What was run.** `helm template` of the new chart with the v0.10.14 and v0.11.0-rc1 default values (what
`--reuse-values` does) fails as above; with the chart's own defaults and with the production profile it renders. No
upgrade was run on a cluster. The `v0.11.0-rc1` candidate does not include the last changes in this release (#551 to
#558, among them the capacity and live migration fixes, static IP and CPU overcommit), and v0.11.0 was not installed from a published chart.

## Changes

- **Static IP for bridged Machines.** `spec.network.staticIP` (`address`, `gateway`, `dns`) fixes the address of a
  `tap` (with `bridge`) or `macvtap` Machine through cloud-init, for guests that use `systemd-networkd`. The same
  address on the same bridge or parent is refused. Not for user mode, `netns`, `VirtualNetwork` or Cilium.
  Apply the new CRDs before upgrading. Unit tests only; not booted on a host. See `docs/guides/machine-network.md`.
- **CPU overcommit per node (opt-in).** The node annotation `kairon.zyvor.dev/cpu-overcommit-ratio` (`1.0` to `8.0`,
  default `1.0`) sets how many shared vCPUs may be placed per CPU. Pods and `cpuPinning` Machines count in full, and
  one Machine larger than the node's allocatable CPU is still refused. It changes placement only, not cgroup weight or
  quota, so busy guests contend. `GET /api/v1/nodes/capacity` gains `cpuOvercommitRatio` and `chargedCpuMilli`. No CRD,
  RBAC or chart change; without the annotation nothing changes. Not run on a cluster. See `docs/guides/node-capacity.md`.
- **Fix: a node could be filled twice.** Kairon's scheduler ignored Pod requests, and kube-scheduler cannot see
  Machines. Placement, migration and evacuation targets, DRS, fleet balancing and the capacity views now subtract Pod
  requests, and `kairon-controller` keeps a placeholder Pod per Machine (on by default,
  `controller.capacityReservation.enabled`). See `docs/guides/node-capacity.md`.
- **Behaviour change on upgrade:** nothing running is stopped or evicted, but new placements on busy nodes are now
  refused, each Machine counts `256Mi` of hypervisor overhead (`controller.machineMemoryOverhead`), the controller
  needs `list` on Pods (without it nothing new is placed), and placeholder Pods appear in Kairon's namespace.
- **Live migration: fixes for ways it could lose or duplicate a guest, or never finish.** Cancel and the adaptive
  abort cancelled the source (which resumes a paused one) before destroying the destination; the destination is now
  destroyed and confirmed first, and a cancel that arrives after the transfer completed finishes the migration
  instead. The adapter keeps its sessions across a restart, no longer reports an abort or cancel that FluxVM refused,
  and treats a repeated adopt of an adopted VM as success. Peer, adapter and FluxVM timeouts are layered so a slow
  commit is answered instead of cut off.
- **Behaviour change: a plain pre-copy migration now gives up.** After 2 minutes per GiB of guest RAM (at least 10
  minutes) without converging it is aborted and the Machine stays on the source. `kairon-node
  --migration-precopy-timeout` changes it; a negative value waits for ever. An adaptive migration whose adapter
  cannot be tuned now honours its completion deadline too.
- **Behaviour change: an adaptive migration with no bandwidth limit is no longer capped at FluxVM's 1 Gbps default.**
  Set `spec.bandwidthMbps` or a policy `bandwidthMbps` to keep a limit.
- **CI: real QEMU live migration on one runner** (`live-migration.yml`, `test/migration/`). It is not a two-host test;
  see `test/migration/README.md`.
- **Services over several Machines (experimental).** `kaironctl expose --selector app=web --name web --port 80` (or a
  Service labelled `kairon.zyvor.dev/machine-service: "true"` with a `kairon.zyvor.dev/machine-selector` annotation)
  is backed by every matching Running `tap`/`macvtap` Machine with a routable IPv4 guest IP. Kubernetes NetworkPolicy
  still does not apply to Machines, and user-mode, `netns` and `VirtualNetwork` Machines are not reachable this way.
  Unit tests only; not run on a cluster. See `docs/design-machine-service-networking.md`.
- **Cilium status wording and limits.** `status.ciliumSyncMessage` no longer says only `synced`: the written
  `CiliumNetworkPolicy` is never enforced on Machines (it does apply to Pods that match). Cilium removed External
  Workloads in 1.18, so `spec.network.ciliumAttach` does not attach a Machine there.
- **Kubernetes RBAC roles and per-action checks (both opt-in).** New ClusterRoles `kairon-view`, `kairon-edit`,
  `kairon-admin` and `kairon-node-admin` (created by default, bound to nothing; `rbac.userRoles.aggregate=true` merges
  the first three into the built-in `view`/`edit`/`admin`). `ui.auth.rbacActions.enabled=true` makes `kairon-ui` ask a
  `SubjectAccessReview` for every guest-reaching and changing request, on top of its existing checks, mapping local
  accounts to `kairon-ui:<name>` and OIDC users and groups to `oidc:...`; the shared token is refused on those routes
  and session preview URLs are off. `KAIRON_RBAC_ACTIONS=true` adds the check to `kaironctl` power and freeze verbs.
  Defaults are unchanged. Tested against a fake API server only. See `docs/guides/kairon-ui-rbac-actions.md`.
- **Drain protection (experimental, off by default).** With `controller.drainProtection.enabled=true`, `kubectl drain`
  waits for Machines that set `kairon.zyvor.dev/eviction-strategy` (`block`, `cold` or `live`; or
  `defaultStrategy`): a guard Pod and PodDisruptionBudget per node refuse the eviction until those Machines have moved or
  stopped, also while `kairon-controller` is down. A drain or cluster upgrade can then wait until someone acts; see the
  escape hatches in `docs/guides/node-drain.md`. Nothing changes on upgrade unless enabled. Tested against a fake API
  server only.
- **Stop keeps the disk of an image-booted Machine (behaviour change).** A Machine without `spec.volumes` used to lose
  everything the guest wrote when stopped. `Stopped` now powers the VM off and keeps it until the Machine is deleted.
  Set the new `spec.image.onStop: Discard` for the old behaviour. A kept disk is never silently replaced: the Machine
  is `Blocked` if it moved node, the disk vanished or `spec.image` changed, and cold migration of it is refused
  (maintenance parks it). Spec edits that need a new VM are not applied by stop/start. Apply the new CRDs
  (`status.rootDisk`, `spec.image.onStop`) before upgrading. See `docs/guides/machine-halt.md#the-disk-across-stop`.
- **Security: the Cluster API provider no longer puts cluster CA keys and join tokens in `Machine.spec.cloudInit`.**
  Anyone who could read Machines could read them. A Machine can now take cloud-init from a Secret
  (`spec.cloudInit.secretRef`); `kairon-node` uses it only if the Secret has type `kairon.zyvor.dev/cloud-init` and an
  `ownerReference` to that Machine. The provider writes such a Secret and lets `kairon-node` `get` only it. Upgrade the
  CRDs, then `kairon-node`, then the provider: an older `kairon-node` boots such a Machine without cloud-init.
  Workload clusters created before this keep their keys in the Machine objects until their machines are replaced.
  FluxVM's files on the node still hold the data with ordinary file permissions. Not run on a Linux node. See
  `docs/guides/cluster-api.md`.
- **In-cluster install of FluxVM (experimental, off by default, no image published yet).** `runtime.managed.enabled=true`
  adds the `kairon-runtime` DaemonSet: on nodes labelled `kairon.zyvor.dev/runtime=managed` it installs FluxVM as a host
  systemd service from a self-contained runtime tree, with a per-node API token, upgrade with rollback that keeps
  running VMs, and removal by relabelling. A node that already has FluxVM is left alone. amd64 only. See
  `docs/guides/managed-runtime.md`.
- **Managed runtime: AppArmor, native containers and restarts.** On AppArmor nodes FluxVM now runs under the
  `kairon-fluxvm` profile (`runtime.managed.apparmor`, on by default), native Linux containers work, and
  `ip netns exec` into `tap` + `netns` Machines keeps working after a FluxVM restart.
- **Published ports and bind mounts for native Linux containers.** With `runtime: container`, `spec.sandbox.oci.ports`
  now accepts `[HOSTIP:]HOST:CONTAINER[/udp]` (`127.0.0.1` without `HOSTIP`, at most 32, not with `hostNetwork`), and
  the new `spec.sandbox.oci.mounts` (`source`, `target`, `readOnly`; `kaironctl container run --mount SRC:DST[:ro]`)
  binds node paths, for trust `dev` or `trusted`. Mounts are refused unless the node's operator lists the exact path for
  the Machine's namespace (`kairon-node --container-mount-allow`, Helm `node.containerMountAllow`, default empty) and
  FluxVM's `sandbox.container.mount_roots` covers it. Apply the new CRDs before using `mounts`. Tested against a fake
  FluxVM, not run on a Linux node. See `docs/guides/container-sandboxes.md`.
- **Fixed: `kairon-node` no longer logs `parse spec.resources.cpu: cpu quantity is empty` on every reconcile** for a
  Machine that leaves `spec.resources.cpu` or `memory` unset (typical for container sandboxes, where FluxVM picks the
  size). An unset quantity is never hotplugged, never written back by `kairon.zyvor.dev/hotplug-persist`, and gets no
  `status.appliedVCPUs`/`appliedMemoryMiB` unless FluxVM's record reports its size. The same empty value no longer stops
  a `MachineUsageLedger` (it meters what is known) or aborts a fleet balancing pass.
- **Cloud deployment guide, example values and cloud-aware `kaironctl doctor` (written, not run on any cloud).**
  New `docs/guides/cloud-deployment.md`: what Kairon needs from a cluster (KVM nodes, FluxVM on each node, labels and
  taints, storage classes, UID 65532 ownership of the image cache, FluxVM token Secret ordering, network ports,
  webhook certificate expiry), unverified node-pool recipes for EKS, GKE, AKS and k3s on a cloud VM (CLI and OpenTofu,
  marked `[verify]`), a verification checklist, and what is and is not proven. New
  `charts/kairon/examples/values-{eks,gke,aks}.yaml` (they pass `helm lint` and `helm template`; nothing was applied).
  No cloud account was used and nothing was run on EKS, GKE or AKS.
- **Chart: `tolerations` on every workload.** `node.tolerations`, `controller.tolerations`, `ui.tolerations`,
  `csiNode.tolerations` and `csiController.tolerations` (default empty, nothing rendered). Before this, `kairon-node`
  could not be scheduled onto a tainted node pool.
- **Guest cloud-metadata guard, on by default in the chart.** `node.guestMetadataGuard.enabled=true` runs
  `kairon-node --guest-deny-cidrs=169.254.169.254/32,fd00:ec2::254/128,168.63.129.16/32`, which adds those CIDRs to the
  VM network policy (`denyCidrs`) of every `tap` and `macvtap` Machine on the node, with or without a
  `MachineNetworkPolicy`, keeping a policy FluxVM already holds. **Behaviour change on upgrade:** `kairon-node` now
  writes a VM policy to tap and macvtap Machines that no policy selects. Turn it off with
  `node.guestMetadataGuard.enabled=false`. `user`-mode Machines are not covered (use `spec.network.egress`); IPv6
  CIDRs need FluxVM's eBPF dataplane and fall back to IPv4 only if refused. Tested against a fake FluxVM, not a real
  one. See `docs/guides/network-policy.md` and `docs/guides/cloud-deployment.md`.
- **`kaironctl doctor` knows about clouds.** When a node's `spec.providerID` or labels (`eks.amazonaws.com/*`,
  `cloud.google.com/gke-*`, `kubernetes.azure.com/*`) show AWS, Google Cloud or Azure, it prints the provider, and per
  capable node the instance type, zone and whether the `kairon.zyvor.dev/kvm=true` pool label is set, and warns, with
  remediation, when no node is capable or none has the pool label. It does not probe `/dev/kvm` (the node agent does not
  publish it). No change on clusters with no recognised cloud nodes.

- **`kairon-ui` can end the identity provider's session on sign-out (OIDC RP-initiated logout).** Opt-in:
  `ui.oidc.idpLogout=true` (`KAIRON_UI_OIDC_IDP_LOGOUT=true`), default off. Sign-out then sends the browser to the
  provider's `end_session_endpoint` with `id_token_hint` (kept in an `HttpOnly` cookie, not in the session token),
  `client_id` and `post_logout_redirect_uri`. The redirect comes only from `ui.oidc.postLogoutRedirectURL`
  (default: `ui.oidc.redirectURL`). With no `end_session_endpoint`, an ID token over 3500 bytes or a logout URL over
  3600 bytes, sign-out stays local as before. See `docs/guides/kairon-ui-oidc.md`.
- **`kairon-ui` trims the OIDC client secret.** `KAIRON_UI_OIDC_CLIENT_SECRET` (and `KAIRON_UI_ATLAS_TOKEN`,
  `KAIRON_NODE_CONSOLE_TOKEN`) are read with surrounding whitespace removed. A Secret created with
  `kubectl create secret --from-file` has a trailing newline, which was sent to the identity provider as part of the
  secret and answered `invalid_client` (found signing in with Haven, 2026-12-19). `KAIRON_UI_SESSION_SECRET` is left
  untouched. See `docs/guides/kairon-ui-oidc.md`.
- **Docs:** `docs/getting-started.md` installs v0.10.14 (was v0.10.12), says authenticated FluxVM works from v0.10.14
  and that the Kairon and Veyron GHCR images are public; the OIDC guide records that sign-out does not log out of the
  identity provider (no RP-initiated logout yet).

# Kairon v0.10.14 (2026-12-19)

The release after v0.10.13: `--wait` now waits for the controller and the node agent.

- **`kaironctl install --wait` and `upgrade --wait` now wait for the controller and the node agent.** Helm's own wait
  counts a DaemonSet as ready when `numberReady >= desired - maxUnavailable`; with the chart's default
  `maxUnavailable: 1` that is true with no ready pod on a one-node cluster, so the command returned while
  `kairon-node` was still 0/1 and the next `kaironctl doctor` or `selftest` failed with "Node agent ready 0/1". After
  Helm succeeds, `--wait` now polls the `kairon-controller` Deployment and the `kairon-node` DaemonSet until the rollout
  has finished (new spec observed, all pods updated and ready), within the same `--timeout`, and names the workload
  that is not ready if it times out. A node without a `kairon.zyvor.dev/capable` label (nothing to schedule) and a
  binary/systemd install (no such workload) do not block it.

**What was run.** The fix was run on a fresh single-node k3s VM with a `kaironctl` built from `main`: `upgrade --wait` returned only after the new `kairon-node` pod was 1/1, and `kaironctl doctor` straight afterwards had 0 failures. No release candidate of v0.10.14 was installed from the published chart.

# Kairon v0.10.13 (2026-12-18)

The release after v0.10.12: Kairon can authenticate to a FluxVM that requires a token, and --help no longer prints secrets.


- **Kairon can talk to a FluxVM that requires authentication.** `kairon-node` and `kairon-migration-adapter-fluxvm` take
  `--fluxvm-token-file` (re-read when the file changes, so a rotated Secret needs no restart), with
  `$KAIRON_FLUXVM_TOKEN` as the fallback. The token is sent on every FluxVM request, including the console WebSocket and
  the relays, and is never a flag value and never logged. A `401` is reported as `FluxVMAuthRequired` on the Machine's
  Ready condition (the phase is kept, not set to Error), names the flag to set, and backs off instead of retrying every
  pass. The chart has `fluxvm.tokenSecretName` / `fluxvm.tokenSecretKey` (unset by default: unchanged behaviour). See
  `docs/guides/fluxvm-authentication.md`. Upgrade `kairon-node` and the adapter, then enable FluxVM authentication.
- **`--help` no longer prints secret defaults.** `kairon-node --console-token` and `kairon-ui --token` showed the value
  of `$KAIRON_NODE_CONSOLE_TOKEN` / `$KAIRON_UI_TOKEN` as the flag's default; they now show no value (the environment
  fallback still works). The adapter's `--fluxvm-token` flag, which took the token on the command line, is replaced by
  `--fluxvm-token-file`; `$FLUXVM_TOKEN` in its environment still works.

**What was run.** No release candidate of v0.10.13 has been installed from the published chart. The change was unit-tested in CI; its behaviour against an authenticated FluxVM is covered by the v0.10.12 clean-room run only for the unauthenticated case.

# Kairon v0.10.12 (2026-12-10)

The release after v0.10.11, with the changes that went to `main` since: dashboard fixes and forms, sign-in, backups, and a round of command-line and node fixes found by walking `kaironctl` as a first-time user.

**What was run.** No release candidate was installed from published charts for this release. `main` at `129228c` (all five command-line and node fixes below) was built into a `kairon-node` image and run on a single-node cluster with FluxVM, where the new command-line behaviour was exercised. Treat the dashboard changes as tested by CI and the unit tests only.

- **Forking a flux-vm Machine no longer fails after 20 seconds.** FluxVM writes a memory snapshot of the parent before it starts any child, which takes longer than the 20 s default client timeout, and a client that gave up made FluxVM roll the whole fork back. The fork call now waits up to ten minutes. (A guest without FluxVM's own agent still needs `identity=best-effort`, which `kaironctl fork` cannot pass yet.)
- **Freeze, thaw and status of a guest filesystem wait 45 seconds** instead of 20, so a guest that takes longer to quiesce is no longer reported as failed while FluxVM is still working.
- **A freeze that fails says why.** `kaironctl freeze` quotes FluxVM's own error, the node records a `FreezeFailed` event (once per cause, every five minutes at most), and `kaironctl get snapshots` shows a MESSAGE column.
- **`kaironctl` first-run messages:** `wait NAME phase=Running` now says the condition is the `--for` flag; `wait --for ip` on a NAT Machine without the guest agent says why no address appears; `freeze` on a Machine with no phase says it has not started; every command that goes through kairon-ui names `KAIRON_UI_URL`, `KAIRON_UI_CA` and `KAIRON_UI_TOKEN` with an example; `create` mentions the guest agent.
- **Guest exec longer than 20 seconds works.** The client timeout is now the exec's own limit (default 60 s) plus 15 s.

- **A size the "Will it fit?" box cannot read no longer blanks the Nodes page.** An invalid memory size such as `8 gigs`
  emptied every node's CPU and memory reserved columns. They now keep showing what is reserved, with a note that the
  question could not be read. Upgrade the dashboard.
- **Backup policy errors name the field you filled in.** A message about `incrementalEvery` now says "Back up every",
  as on the form. Upgrade the dashboard.

- **An agent session with an invalid TTL is no longer created without an expiry.** A TTL of 0, a negative number or
  text was dropped and the session was created with no expiry and no error. The form now says what is wrong and does
  not offer to create it; an empty TTL still means no expiry. Upgrade the dashboard.
- **The self-test no longer warns that the dashboard has no usage samples when it only checked too early.** It now
  waits up to 20 seconds for the dashboard's next sample. Upgrade the dashboard and `kaironctl`.
- **An out-of-range scheduling priority is explained beside the field.** It was sent and came back as a Go decoding
  error at the top of the page. The form now states the allowed range and does not offer to save.
- **Diagnose no longer calls a stopped or paused Machine stuck.** A Machine that is Stopped, Halted, Hibernated or
  Paused because its spec asks for that is reported as not running, as requested. One asked to run is still a cause.

- **Remember me now keeps you signed in.** The sign-in was kept per tab, so a new or reopened tab started signed
  out. With **Remember me on this device** ticked it is shared by all tabs of the browser and survives closing them,
  until you sign out or it expires (12 hours). Unticked, it stays in that one tab, as before. The box used to save
  only your username.

- **Faster qcow2 exports, larger files:** exports that convert a disk no longer compress it. Compression ran inside kairon-node's CPU limit (250m by default) and took minutes for a small disk. Downloads and the export scratch space are now larger. Upgrade kairon-node.

- **Deleting a backup no longer pulls it out from under a restore:** deleting a MachineBackup with a restore still waiting or running removed the FluxVM copy first, so the restore failed and the backup was gone. The deletion now waits for the restore. Upgrade kairon-node and kairon-controller.

- **Dashboard search (⌘K) no longer offers unrelated machines:** letters were picked across a name, its status and its group, so `qa-ui` also found a Running `qa-fail`. Status and group text now match only when they contain the query. Upgrade the dashboard.

- **Resource usage after a start or pause:** a paused Machine is now sampled, so it no longer shows the figure read before the pause, and no sample is written for 30 seconds after a start (the dashboard shows none). Upgrade kairon-node.

- **Slow creates:** a Machine whose VM takes longer to create than kairon-node waits (20 s) showed `Error` and, with an older FluxVM, never started. It now shows `Starting` ("FluxVM is still creating the VM", Ready reason `Creating`) and no second create is made: kairon-node asks FluxVM to refuse a repeat of the name. **Needs a FluxVM that finishes a create after the client disconnects**; with an older one the create is still rolled back and retried, although the Machine shows `Starting`.


- **A silent guest agent no longer slows the whole node:** a running Machine with `spec.guestAgent.enabled` whose guest does not run the agent made every kairon-node reconcile pass wait 20 seconds, so power changes, creates and deletes of all Machines on that node took 20 to 40 seconds to start. Guest address queries, freeze and thaw, the graceful poweroff request and attestation now run beside the loop, and an unanswered address query is repeated after 10 seconds to 1 minute. New: `kairon_reconcile_phase_duration_seconds{phase}`, and `slow reconcile pass` and `slow FluxVM request` warnings from 2 seconds. Guest-agent health probes still run on the loop, each for at most its `timeoutSeconds`.

- **Stale resource usage fixed:** `status.resourceUsage` was only written when something else about a Machine changed, so the dashboard and `kaironctl top` could show figures from just after boot as current. It now carries `sampleTime`, is refreshed every `node.usageRefreshInterval` (default `1m`; one status write per running Machine each time), and is hidden when older than 3 minutes or the Machine is halted or hibernated. Node rollups add `reporting`. **Upgrading:** apply the updated CRDs (`helm upgrade` does not) and upgrade kairon-node, or no usage is shown.

- **Dashboard forms and lists:** Exports, Restores and the migration form offer a searchable list of machines or snapshots that says why an entry cannot be used or will wait (a name can still be typed). Empty lists show the next step instead of table headers, with a copyable command for read-only objects. Export phases **Preparing** and **Ready** are coloured as such, and the not-enabled Images and Fleet pages keep their setup steps collapsed.

- **Dashboard deletes:** a Machine or MachineSet being deleted reads **Deleting…** with its other actions disabled, and the dashboard says when it is gone (leaving the Machine's page). A Machine that could not be created offers **Delete and recreate…** (the New machine form filled in from it, listing what the form cannot carry over) and **Delete…**.
- **Uncontrollable VMs are no longer plain Running:** kairon-node passes on the error FluxVM keeps on a running or paused VM as the condition `RuntimeControllable=False` (`ControlSocketMissing` for a deleted QEMU control socket), with a Warning Event and an Overview alert. The Overview also flags Machines on unreachable nodes. Upgrade kairon-node as well as kairon-ui.
- **Dashboard fixes:** failed and unavailable states explain themselves and offer actions that work (power-cycle, checkpoint instead of an impossible snapshot, retry, delete record, discard hibernation, re-arm health restarts) or the exact administrator steps. New: Restart and Soft reboot, backup policy form, MachineSet pause, fleet delete, "Page not found". No new permissions. See `docs/guides/dashboard-operations.md`.
- **Dashboard API:** new `POST /api/v1/machines/{ns}/{name}/discard-hibernation` and `.../rearm-health-restarts`, `DELETE /api/v1/machinebackuprestores/{ns}/{name}` (finished restores only), `PATCH /api/v1/machinesets/{ns}/{name}/pause`; login returns `role`; `/api/v1/config` returns `assistantConfigured`.
- **Security, behaviour change:** `spec.image.catalogName` must be a plain catalog entry name (letters, digits, `.`, `_`, `-`; starting with a letter or digit; at most 128). It is not checked against `--image-root`, and FluxVM also takes a path in the same field. The CRD, admission webhook and kairon-node now refuse anything else. Apply the updated CRDs (`helm upgrade` does not). A Machine that has a path there can no longer be created on a node: use `spec.image.path` under `--image-root`, or register a catalog entry. Check existing Machines, since a running one is not stopped.
- **Self-test, behaviour change:** the network check no longer runs by default, because it opens a node port on all interfaces to the test guest's SSH. `standard` and `full` skip it unless you pass `kaironctl selftest --expose-network` or tick **Network check** on the dashboard; with `--strict`, add `--expose-network` or `--skip network`.
- **Dashboard backups:** the Backups page and **Back up now** say where a backup is stored; one without an S3 target stays on the Machine's node and is lost with it. **Restore** now asks first and says what is overwritten, including the Machine's VM-state checkpoints. A restore waiting on a running Machine says so and offers **Halt**. The table shows the consistency a backup got, not the requested quiesce mode. **Back up now** is disabled for Machines it cannot copy.
- **Dashboard API, security:** pool and catalog names in `/api/v1/nodes/{node}/...` can no longer address other node relay routes, and relay redirects are not followed. **Behaviour changes:** `viewer` accounts can no longer download packet captures, use `sandbox-http` or read agent session screens and files; scaling a MachineSet without `replicas` is refused instead of scaling to zero.
- **Sandbox HTTP proxy, security:** `sandbox-http` takes only a port of 1-65535 and a path without `.` or `..` segments, on kairon-ui and kairon-node; kairon-node no longer follows a guest's redirect with FluxVM's token, and the console and port-forward connections to the node no longer follow redirects. Upgrade both components.
- **Dashboard:** each Machine has its own page (`#/machines/<namespace>/<name>`, optionally with a tab); the side drawer is now a summary with the main actions and a link to it, and packet capture has its own tab. Pages other than the Overview have a compact heading, and the Migrations page lists migrations first and opens its form from a button.
- **Dashboard, New machine:** pick a `MachineImage`, an uploaded image or a node catalog entry instead of typing a path (still available as an advanced choice). New `GET /api/v1/machine-images`; `POST /api/v1/machines` also accepts `imageRef`, `catalogName` or `uploadedImage` in place of `image`.
- **Dashboard:** Machine actions are left-aligned with one-line disabled reasons that open for detail, and top-nav menus close on route changes and outside clicks.
- **Packet capture:** the dashboard disables **Start capture** (and the filter field) when FluxVM reports it would be refused, with its reason; shows how each session was captured and any note; and marks expired captures. Needs a FluxVM that reports `support`; older ones behave as before.
- **Dashboard:** asks before every action that can destroy data (cold or `auto` migration, evacuation, scaling a MachineSet down, deleting a backup or policy, replacing an image, writing a guest file) and says what is actually lost. Catalog **Clean** now says it only removes left-over downloads, read-only catalog entries show as such, and an empty replica box no longer scales to zero.
- **Dashboard:** a partly failed evacuation or fork is reported as a failure and lists what was already created; **Fork**, live migration and **Evacuate** are disabled where they can only fail; action errors appear next to the button that caused them.
- **Dashboard figures:** **Avg node CPU** is now **VM CPU** (it adds up what VMs report, not node load), unplaced Machines are no longer shown as a node, node Machine counts show `-` when usage cannot be loaded, and empty tables stay readable on phones.
- **Dashboard:** the **Snapshot** button of a Machine without PVC-backed volumes is disabled, with the reason beside it.
- **Dashboard, New machine:** size presets or custom CPU and memory, with a warning when no node has room; creating without an SSH key needs a confirmation (the form sets no password); backends no node can run are disabled (only Macs report this); "Advanced / telecom" is now **CPU pinning, hugepages and devices**. Administrators can boot an OCI registry image pinned by digest (`POST /api/v1/machines` accepts `ociImage` and `digest`; others get 403). Upgrade kairon-ui for the OCI choice.

# Kairon v0.10.11 (2026-12-05)

The first release after v0.10.6. Versions 0.10.7 to 0.10.10 are skipped because public images with the tags `v0.10.7` to `v0.10.10` had already been published to GHCR. v0.10.7 was prepared here but not released, and everything in that preparation is part of v0.10.11.

Read the password note, the behaviour changes and the [known issues](#known-issues-in-v01011) before upgrading. Features marked experimental stay experimental.

**What was run.** The release candidate `v0.10.11-rc1` (`ce5939a` plus the version bump) was installed from its published chart and images on a fresh single-node K3s VM with nested KVM and FluxVM built from `main`, using the released `kaironctl-linux-amd64` checked against `SHA256SUMS`. `kaironctl doctor`: 7 ok, 0 warnings, 0 failures, 2 skipped (dashboard and admission webhook not enabled). `kaironctl selftest --profile standard`: 6 passed, 0 failed, 2 skipped (serial console log, which needs the dashboard API; guest network, because the forwarded port was not reachable at the node address). The `full` profile, the dashboard and an upgrade from 0.10.6 were not run on the candidate.

Before the release commit, a customer-style test ran on a single-node Kubernetes cluster with FluxVM built from `main` and nested-KVM guests: the published 0.10.6 chart first, then images built from `main` with fixes added as they were written. Only some flows were repeated after the final rebase. Nothing needing a second node (including migration), SR-IOV or a GPU was tested. Test statements in the sections below apply to the change they describe.

## Reset passwords made with `kairon-ui -hash-password -`

Before v0.10.11, `-` did not mean "read standard input": `kairon-ui -hash-password -` hashed the literal one-character password `-`. If you ran it that way, for example by piping a password into it, and used the hash for a dashboard account, **that account's password is `-`. Reset it.** An admin can reset it through the dashboard's password API, or edit the `kairon-ui-users` Secret and restart `kairon-ui` ([how](docs/guides/kairon-ui-dashboard.md#adding-or-changing-operators-after-install)). On an existing install, changing `ui.auth.users` alone has no effect. Upgrading does not change a stored hash.

## Changes

**Dashboard passwords and halted-VM export.**

- The sign-in page has a **Don't have a password?** section with the command that reads the generated one (Helm: the `kairon-ui-session` or `kairon-ui-token` Secret; host install: `/etc/kairon/kairon-ui.env`), with a copy button. It shows no secret value.
- **Behaviour change:** `scripts/deploy-remote.sh --with-ui` without `--ui-admin-password` now seeds a random `admin` password on a fresh host instead of `Admin@321`. A password already in `kairon-ui.env` is kept, including with `--reseed-ui-auth`.
- Exporting a `Halted` Machine's disk, and cloning one, can now work on a Helm install. The `kairon-node` image ships `qemu-img`, and the new opt-in value `node.diskDirs` mounts the VM disk directories into it read-only. See the [export runbook](docs/runbook-vm-export.md). An export that cannot read its disk now says what to set.
- Fixed: on a node with an IPv6 `InternalIP`, `kairon-ui` built node relay URLs without brackets and answered 502; the in-cluster API client did the same with an IPv6 `KUBERNETES_SERVICE_HOST`.

**Fixes found by installing and using Kairon on a real single-node cluster.**

- Importing an OVA (`spec.image.source.format: ova`, `kaironctl import ova`) produced a disk that did not boot while the Machine showed `Running`: FluxVM got the cached file without its `.ova` name. See [image import](docs/guides/machine-image-import.md#converting-and-repairing) for Machines already imported that way.
- A `MachineNetworkPolicy` that selected a `user`-mode Machine could not be deleted: FluxVM refuses the reset too, and the finalizer stayed.
- The graphical console could not work on a Helm install, because `kairon-node` never saw FluxVM's sockets. New opt-in value `console.vmSocketDir`; the [node setup](docs/getting-started.md#vnc-console) is now written down. Failed console and port-forward relays are logged by `kairon-ui`.
- `kaironctl ssh MACHINE COMMAND` works; the command used to be passed to ssh as the host name.
- `kaironctl create --help` lists the Machine flags, and `kaironctl stop` warns when the Machine's disk will be discarded.
- `kairon-ui -hash-password -` reads the password from stdin. Earlier builds hashed the literal `-`; see the password reset note above.
- Dashboard: an operator scoped away from `default` starts in an allowed namespace; stopping a Machine without a volume says the disk is lost; Escape closes the log view; a console that cannot open says where to find the reason; the SSH key field names the `cloud` user.

**Dashboard and `kaironctl` usability pass**

- Destructive actions use an in-page confirmation instead of the browser prompt. Deleting a machine, MachineSet, agent session or warm pool now needs the resource name typed to enable the button; stop, halt, evacuate, restore and recovery actions state their consequence.
- Sortable table headers are real buttons, so keyboard users can sort; long lists show 50 rows with a "Show more" control; CSV export still exports every row.
- Timestamps in lists read as relative ("5m ago") with the exact time on hover; an unset or zero time shows "-" instead of "Invalid Date".
- A rejected session (HTTP 401) returns to sign-in with "Your session expired" and keeps the page you were on. A rate-limited or unreachable server no longer reports "Wrong username or password."
- Skip-to-content link, per-page browser tab titles, and focus moves to the page content after navigating.
- `kaironctl get|describe|delete` with a misspelt resource suggests the closest kind that verb handles and points to `kaironctl explain`.
- Accessibility: secondary text, link, danger and section colours are darker in the light theme (lighter in the dark one) to reach 4.5:1 contrast; the page declares its language; row-action columns, meters, two form fields and the account menu have names; the brand and search buttons' names match their visible text; tables that overflow can be scrolled from the keyboard.
- Covered by vitest and Go unit tests; checked with Playwright and axe-core on desktop and mobile in both themes against the sample API (`docs/ux/sample-api.go`), not a live cluster. axe still reports skipped heading levels on several pages.

**App icon.** Kairon has its own icon in the dashboard (favicon, header, sign-in and a new apple-touch icon) and on the docs site, replacing the shared orange "Z". Some screenshots and card images still show the old mark.

**`kaironctl` and dashboard fixes.**

- **Behaviour change:** flag-based verbs (`create`, `edit`, `migrate`, `scale`, `backup` and others) now fail on an unexpected argument. Before, parsing stopped there and every later flag, `--dry-run` included, was silently dropped.
- `--flag true|false` now works for boolean flags. Before, `kaironctl edit snapshotschedule NAME --suspend false` **suspended** the schedule and ignored the flags after it. Check schedules edited that way.
- `kaironctl get RESOURCE NAME...` shows only the named objects and fails if one does not exist; before, the name was ignored and everything was listed. `-o json|yaml` of one name prints the object itself.
- `kaironctl create machine NAME` works (it created a Machine called `machine`, or failed asking for `--image`).
- `kaironctl create` and the dashboard reject an unreadable CPU or memory quantity.
- `kaironctl get acceleratorprofiles -o json|yaml|name` uses the cluster-scoped path.
- Dashboard lists no longer keep a load error on screen after the next poll succeeds, and say "Could not load this list" instead of "none yet" while loading fails.
- `examples/machineset.yaml` and the MachineSet guide quote `maxUnavailable` and `maxSurge`; unquoted, the API server rejects them.
- Docs: multi-VM OVA output is piped to `kubectl apply -f -` (there is no `kaironctl apply`).

**Behaviour change: SR-IOV functions of one device are accounted together.**

- Pending vGPU instances on one virtual function now reduce what its sibling functions can take, in scheduling, joint device search and `MachineAcceleratorProfile` capacity. Before, one GPU could be allocated several times over and the extra Machines failed to start. With MIG-backed profiles on SR-IOV this in practice allows one pending instance per physical GPU, and a Machine asking for several needs several GPUs ([rules and assumptions](docs/guides/gpu-vgpu.md#sr-iov-virtual-functions)).
- A physical function is no longer passed through whole while a virtual function of it is held or is a vGPU parent; a physical function held whole or `Unhealthy` takes its virtual functions out of use; one Machine never gets both. kairon-node refuses to bind such a physical function to `vfio-pci` ([guide](docs/guides/machine-topology.md#devices)).
- GPU memory totals (`kairon_gpu_vram_mib`, `kaironctl node topology`) count an SR-IOV GPU once instead of once per virtual function.
- Placed Machines are not touched. No CRD change. Unit and simulated tests only; no SR-IOV hardware has run any of it, and the features stay experimental.

**Behaviour change: the dashboard's seeded `admin` password is random again.**

- `ui.auth.wellKnownDefault` now defaults to **`false`**. A fresh install that seeds the default `admin` account generates a random password; read it with `kubectl -n kairon-system get secret kairon-ui-session -o jsonpath='{.data.defaultAdminPassword}' | base64 -d; echo`. Labs that want `admin` / `Admin@321` set `--set ui.auth.wellKnownDefault=true`.
- **Existing installs are not changed.** The password stored in `kairon-ui-session` is kept on upgrade, including `Admin@321`; the upgrade notes warn about that and [getting started](docs/getting-started.md#dashboard-password) shows how to rotate it. There is no forced change.
- **Enabling the dashboard for the first time during an upgrade** with `--reuse-values` from `0.10.6` or earlier carries the old `true` over; use `--reset-then-reuse-values` or set `ui.auth.wellKnownDefault=false`.
- **Argo CD and other `helm template` pipelines** that relied on the default now get a new random password on every render. Set `ui.auth.users`, `ui.auth.existingSecret`, `ui.auth.defaultAdminPassword`, or opt back in.
- `scripts/deploy-remote.sh --with-ui` (systemd installs) also seeds a random password on a fresh host (see above).

Process-level VM-edge attribution hooks and richer `kaironctl network` / dashboard tables (optional FluxVM or PacketWolf process and RTT fields). Migration matrix tooling, Helm wiring for a bare-host migration adapter and multi-Mac tooling are the last **Added** entries, plus one chart **Fixed**. Also: Machine health probes (Go and CRD: `spec.healthCheck`, opt-in, unset by default). Observability and GitOps pack (chart values, dashboards and examples only, with no Go, CRD or default-render changes; every new value is off by default and a default `helm template` is identical to v0.10.6. Verified by `helm lint`, `helm template`, JSON/YAML checks and a LuaJIT run of the Argo CD health scripts; the dashboards were not loaded into a real Grafana, the monitors and health checks were not applied to a real cluster, and nothing was installed or upgraded (see [`TEST_REPORT.md`](TEST_REPORT.md))).

**Dashboard and `expose` fixes**

- **Install without a release.** While the repository had no GitHub release or tag, the README, docs and website were changed to build `kaironctl` from source and take `values-production.yaml` and the CRDs out of `helm pull oci://ghcr.io/zyvorai/charts/kairon`. The `releases/download/...` and versioned `raw.githubusercontent.com` URLs in older entries below do not resolve.
- Incident bundles have health metrics (`kairon_node_incident_bundle_*` on kairon-node, `kairon_ui_incident_bundle_requests_total` on kairon-ui), a `kairon-incident-bundles` alert group and a row on the fleet overview dashboard. Unit tests and `promtool` only; the feature stays experimental ([guide](docs/guides/machine-incident-bundle.md#metrics-and-alerts)).
- Fixed: a diagnostics request to kairon-ui that omitted `redact` collected an unredacted bundle. It is now redacted unless `"redact": false` is sent. kaironctl and the dashboard always sent the field.
- Fixed: `kaironctl diagnose machine --deep --memory-dump` now reports a dump that failed during collection as `not collected`, `diagnose memory-dump` removes a download that is incomplete or fails the sha256 check, and a node file over 256 MiB is left out instead of cut short.
- Lab: the incident bundle drill checks the non-admin refusal with an account you provide, `lab-features.yml` passes it the kairon-ui inputs ([runbook](docs/runbook-lab-setup.md#incident-bundle-drill)) and skips it with a warning without them, and `--write-compat` no longer replaces a `pass` row with `not run`.
- `kairon-node` now logs why it is NotReady when FluxVM's `/readyz` fails (once per change), and the README quickstart sets up the node image cache the self-test needs and the image its `create` example uses.
- Wide tables no longer make dashboard pages scroll sideways on a phone, and the Overview page no longer does on a desktop.
- Errors read as sentences: the dashboard unwraps `{"error": ...}` bodies and the Kubernetes status inside them.
- With `fleet.enabled=false` the Fleet page says fleet operations are not enabled (`GET /api/v1/fleet/...` answers 501) instead of showing a 403 from the API server. The page follows the namespace picker.
- Migration and snapshot forms suggest existing machine and node names; the export form suggests machines and the restore form suggests snapshots. Each form fetches only the names it uses.
- `kaironctl expose` on a guest whose only address is link-local (a tap network in its own namespace) warns and writes no endpoint, instead of failing with a 422 that kairon-controller retried on every pass.

**Added**

- **`kaironctl doctor --telecom` checks each capable node's telecom readiness from the API.** Opt-in, read-only: `numaBinding`, the `pinnable-cpus` label against the node's NUMA CPUs, 2Mi/1Gi hugepages per NUMA node, allocatable SR-IOV VFs, NICs and GPUs, and Machines using `spec.devices` or `spec.topology`, read from NodeTopology, Node labels and Machines only. It adds an `info` level (counted separately) and cannot see the kernel command line (`isolcpus`, `nohz_full`, IOMMU), a real-time kernel or PTP. Covered by unit tests with fake objects; not run against a real cluster ([plan](docs/telecom-qualification.md), [CLI](docs/CLI.md)).

- **`kaironctl machineset status NAME [-n NS]` prints a MachineSet's conditions in one table.** The header shows desired/ready/updated replica counts, `metadata.generation` versus `status.observedGeneration`, and `status.paused`. The table always lists `Progressing`, `Available`, `ReplicaFailure`, `Paused` and `ScaleDownBlocked` (Unknown/- when a type has not been recorded yet), plus any other condition on the object. AGE is `lastTransitionTime` when the controller set one (Paused and ScaleDownBlocked do; Progressing, Available and ReplicaFailure often have none today). No CRD or controller change. Covered by unit tests with a fake API server; not run against a real cluster ([guide](docs/guides/machineset-conditions.md)).

- **`kaironctl edit machineset NAME --max-surge N|N%`** changes `spec.maxSurge`, which until now needed `kubectl`; `--max-surge 0` turns surge off. Covered by unit tests with a fake API server; not run against a real cluster ([guide](docs/guides/machine-sets.md)).

- **MachineSet `status.observedGeneration` is now in the CRD schema.** #307 already added the Go field and had kairon-controller set it to `metadata.generation` on every successful status write (including while paused). This change declares the field in the MachineSet CRD status schema on v1, v1beta1 and v1alpha1 and regenerates `deploy/crd.yaml`, so the API server keeps the value instead of pruning it. `scripts/validate.py` checks it is present. Conditions were left unchanged: this project's `Condition` type has no `observedGeneration` field. Covered by unit tests with a fake API server; not run against a real cluster ([guide](docs/guides/machine-sets.md), [short note](docs/guides/machine-sets.md)).

- **`kaironctl machineset rollback NAME [--dry-run]` restores the previous MachineSet template.** Besides the `kairon.zyvor.dev/current-template-hash` and `previous-template-hash` annotations, kairon-controller now also stores a JSON copy of each template (`current-template`, `previous-template`; up to 64 KiB each, larger ones are hash-only). `rollback` checks the stored copy against its hash, restores it and swaps the annotations in one `resourceVersion`-guarded PATCH, so a second `rollback` goes forward again; replicas are replaced by the normal rollout. `kaironctl machineset history` gains a `STORED` column and now honours `-n`. Recording no longer fails the reconcile when the annotation patch fails. No CRD schema change. Covered by unit tests with a fake API server; not run against a real cluster ([guide](docs/guides/machineset-history.md)).

- **Hibernate in `get` and `edit`.** The Machine CRD has a `Hibernated` printer column (the `Hibernated` condition's status) on v1, v1beta1 and v1alpha1, `kaironctl get machines` a matching `HIBERNATED` column (`True`, `False` or `-`), and `kaironctl edit machine NAME --hibernate=true|false` sets `spec.powerState: Hibernated` or resumes a hibernated Machine with `Running`. It is a view of the existing `powerState: Hibernated`, not a new field, and changes nothing about how hibernate works. `--hibernate=false` never starts a `Stopped` or `Halted` Machine, and both directions pin the resourceVersion read. No CRD schema change beyond the printer column; `scripts/validate.py` checks the column. Covered by unit tests; not run on a live cluster ([guide](docs/guides/machine-hibernate.md)).

- **Process-level attribution hooks for the VM-edge, and richer network tables.** Flows and drops can carry optional `process` / `hostProcess` (PID, comm, cgroup, scope `guest` or `host`, source `fluxvm` or `packetwolf`) and `latency` (RTT) fields that FluxVM or PacketWolf supply. `internal/ebpfedge.Attributor` is the extension point; `DecodeFlowRecords` / `DecodeDropEvents` / `DecodeDataplaneStats` accept camelCase and snake_case aliases. `kaironctl network flows|drops|stats` print tables with PROCESS and RTT columns when those fields are present (JSON fallback otherwise), and the dashboard Network panel does the same, plus a max migration black-hole card on the Network overview. Kairon does not invent process or RTT data and does not add process labels to `kairon_net_drops_total`. Covered by unit tests on fixture dumps only; not run against a live FluxVM or PacketWolf dataplane ([integration](docs/ebpf-fluxvm-integration.md), [edge](docs/ebpf-edge.md)).

- **`kaironctl network stats` RTT summary, Attributor hook tests, and Network panel docs.** When FluxVM or PacketWolf includes latency fields or an RTT sample array, `kaironctl network stats` prints a one-line summary (sample count, min, avg, p50, p95, max) and hides it when no RTT data is present. Unit tests cover `Attributor` / `Chain` ordering, gap-only merge, nil/empty members, guest vs host scope, `MapAttributor` misses, and `AnnotateFlows` / `AnnotateDrops`. The dashboard guide documents the Network panel's PROCESS, HOST and RTT columns ([dashboard](docs/guides/kairon-ui-dashboard.md#machine-page-and-drawer)).

- **VM-edge Prometheus RTT and last migration-gap metrics, Network panel process badge, and Attributor contract docs.** kairon-node now records `kairon_net_flow_rtt_seconds{namespace,machine}` (histogram, seconds) and `kairon_net_flows_attributed_total{namespace,machine,source}` from the same FluxVM flow dump it already polls each edge tick; RTT is observed when a flow is first seen or its RTT changes, and PID/comm/`machineset` are never used as labels. `kairon_net_migration_blackhole_window_ms{namespace,machine}` is a gauge of the last recorded traffic gap (`status.network.edge.blackholeWindowMs` — last window, not a historical maximum); the existing unlabeled `kairon_net_migration_blackhole_ms` histogram is unchanged. Average RTT per MachineSet is the recording rule `kairon:machineset_flow_rtt_seconds:avg` in `charts/kairon/alerts.yaml`'s `kairon-network` group, joining the histogram to `kairon_machineset_machine_info` (kairon-node does not know MachineSet membership). The Network panel shows a comm/pid, guest-vs-host badge when process data is present. Docs spell out the exact next FluxVM/PacketWolf step (enrich existing `…/network/flows` and `…/drops` dumps) and [`ROADMAP.md`](ROADMAP.md) lists remaining eBPF gaps. Covered by unit tests on fixture dumps only; not run against a live FluxVM, PacketWolf or Prometheus ([integration](docs/ebpf-fluxvm-integration.md), [edge](docs/ebpf-edge.md), [observability](docs/guides/observability.md)).

- **Pausing a MachineSet.** `spec.paused: true` stops kairon-controller from creating or deleting that MachineSet's replicas (scale-up, scale-down and rollout); existing replicas keep running, edits to `spec.replicas`/`spec.template` (including HPA/KEDA `/scale` writes) wait until it is set back to `false`, and deleting the MachineSet still deletes its replicas. Status gains `paused` and a `Paused` condition, and `kubectl get machinesets` a `PAUSED` column on every served version (additive CRD change; both CRD copies updated). `kaironctl create machineset --paused`, `kaironctl edit machineset NAME --paused=true|false` and a `PAUSED` column in `kaironctl get machinesets`. Covered by controller and CLI unit tests and `scripts/validate.py`; not run against a live cluster ([guide](docs/guides/machine-sets.md#pausing-a-machineset)).

- **MachineSet `Paused` and `Resumed` Events.** kairon-controller records one Event each time `status.paused` changes, including when a MachineSet is created paused. Covered by unit tests with a fake API server; not run against a real cluster ([guide](docs/guides/machineset-conditions.md#events)).

- **MachineSet autoscaling with HPA or KEDA.** The MachineSet CRD's `/scale` subresource (already present: `kubectl scale machineset` works) can now be driven by load: kairon-controller exports `kairon_machineset_machine_info{namespace,machineset,machine}`, the new `kairon-autoscaling` recording rules in `charts/kairon/alerts.yaml` sum per-VM CPU and memory per MachineSet, and [`examples/autoscaling/`](examples/autoscaling/) has an HPA (Object metric, `AverageValue`), prometheus-adapter rules, a KEDA `ScaledObject` and a scale-only Role. No CRD schema or default-render change beyond the new recording rules inside the opt-in `PrometheusRule`. Covered by unit tests, `promtool check rules`/`test rules` and `scripts/validate.py`; not run against a live HPA, prometheus-adapter or KEDA ([guide](docs/guides/machineset-autoscaling.md)).

- **`scripts/macos-node.sh`: run `kairon-node` on a Mac as a launchd LaunchAgent** (`dev.zyvor.kairon-node`). `install`, `uninstall`, `status` and `render`; the tokens stay in a mode-0600 env file that the agent sources, never in the plist. `make test-macos-node` checks it offline. Not yet run against a live cluster. See [docs/runbook-macos-node.md](docs/runbook-macos-node.md).
- **`spec.healthCheck`: machine health probes with an opt-in auto-restart.** A Machine can declare `readiness` and `liveness` probes (`GuestAgent`, `TCP` or `Exec`, with initial delay, period, timeout and thresholds). kairon-node runs them while the Machine is Running and records them in `status.health`; the `Ready` condition now turns `False` while readiness is not passing or liveness is failing, and `kaironctl expose` EndpointSlices mark such a Machine `ready: false`. With `restartPolicy.enabled` (off by default), kairon-controller restarts a Machine whose liveness probe keeps failing, through the existing `restart-requested` annotation, with exponential backoff, a `maxRestarts` cap (default 3) and Events; at the cap it stops and records one Warning. The Machine CRD gains `spec.healthCheck` and `status.health` (additive; both CRD copies updated) and the admission webhook and `kaironctl preflight` validate the probes. A Machine without `spec.healthCheck` behaves as before. Covered by unit tests with a fake guest-agent client only; not run against a real VM, FluxVM or cluster ([guide](docs/guides/machine-health-probes.md)).
- **Helm value `metrics.grafanaDashboards.enabled`** renders four Grafana dashboards (fleet overview, machines, migrations, snapshots/backups/DR) from `charts/kairon/dashboards/*.json` as labelled ConfigMaps for the Grafana sidecar (`label`, `labelValue`, `namespace`, `folder` are values). Queries use only metrics registered in `internal/metrics`; there are no per-Machine network byte counters and no snapshot-state metric, so those panels show drops and reconcile errors instead ([guide](docs/guides/observability.md#grafana-dashboards)).
- **Helm value `metrics.serviceMonitor.enabled`** renders a `PodMonitor` for `kairon-controller` and `kairon-node` and, with `ui.enabled`, a `ServiceMonitor` for `kairon-ui`. Each is skipped when its CRD is not reported by the cluster unless `metrics.serviceMonitor.requireCRD=false`. The existing `metrics.prometheusRule` alerts are unchanged ([guide](docs/guides/observability.md#scraping-with-prometheus-operator)).
- **[`examples/gitops/`](examples/gitops/README.md)**: Argo CD `resource.customizations.health` Lua for `Machine`, `MachineMigration`, `MachineSnapshot`, `MachineSnapshotRestore`, `MachineBackup`, `MachineBackupRestore`, `MachineExport`, `MachineProtectionPlan`, `MachineImage` and `MachineSet`, a Flux `healthCheckExprs` example and an Argo CD `Application`. The Lua was run under LuaJIT on hand-written objects; phase names come from the Go sources, not a live cluster.
- **CI** renders the chart with the new values off (no new objects) and on (valid YAML, expected objects, dashboard JSON parses, every dashboard query metric is a known Kairon metric).
- **`scripts/migration-matrix.sh`**: one entry point for the multi-host migration matrix. `env` lists every input with its GitHub kind and the profile that needs it, `preflight` checks the cluster, Machines, kairon-ui and SSH targets read-only and lists every row that would be `not run`, `run --profile=core|full` runs the matrix (`core` is cold + live + live-eBPF), and `audit-ci` checks the workflows against the input table (run by `hardware-migration.yml`'s `validate` job) and, with a signed-in `gh`, lists unset repository values. `--dry-run` (on `preflight` and `run`) checks inputs only, without network access, and prints each missing input with its GitHub kind, the rows it gates and the exact `gh secret set`/`gh variable set` line, then the per-row plan. `scripts/migration-matrix-preflight.sh` is now a shortcut for `preflight --dry-run --profile=full`. Make targets `migration-env`, `migration-preflight`, `migration-dry-run`, `migration-matrix`, `migration-audit-ci`. `hardware-migration.yml` now runs preflight first, takes `profile`/`strict` inputs, and passes ten inputs the scripts read but the workflow never wired. The `live-ebpf` row is recorded `not run` without `KAIRON_HW_EBPF_MACHINE` instead of being skipped silently. Tested against a mock API only ([runbook](docs/runbook-migration-matrix.md)).
- **Helm drives a bare-host migration adapter**: `migration.adapter.hostEnvFile: true` makes `kairon-node` write `<adapterHostPath>/adapter.env` (socket, advertise host from `status.hostIP`, `KAIRON_MIGRATION_DATA_TLS`, cert paths, migration networks). `kairon-migration-adapter-fluxvm` reads these variables as flag defaults (`KAIRON_MIGRATION_ADAPTER_SOCKET`, `_ADVERTISE_HOST`, `_DATA_TLS`, `_NETWORKS`), and the new `systemd/kairon-migration-adapter-fluxvm.service.d/helm-env.conf` drop-in, together with `kairon-migration-adapter-fluxvm-env.path`, restarts the unit when the file changes. After a one-time unit install, `helm upgrade` turns data-plane encryption on or off with no `ExecStart` edit. `migration.dataplaneTlsRefreshSeconds` re-stages renewed certs without restarting `kairon-node`; it uses a native sidecar and needs Kubernetes 1.29+. Checked with `helm template`, a local run of the staging script and `systemd-analyze verify`; not yet run on the two-host lab ([guide](docs/guides/machine-migration-tls.md#host-systemd-adapter-driven-by-helm)).
- **`scripts/lab-secrets-checklist.sh`** prints the `gh secret set` and `gh variable set` commands (without values) for the hardware-migration inputs the repository still lacks, as a markdown checklist. It reads the input table in `scripts/migration-matrix.sh`, through the new `env --gh-commands`, and asks GitHub only for names, read-only ([runbook](docs/runbook-migration-matrix.md#what-is-still-missing-for-a-green-nightly)).
- **`scripts/lab-mac-fabric-hw.sh`**: the four Mac Fabric rows that need real Macs (discovery, vz Machines on several Macs, MacNetwork traffic over Thunderbolt, Rosetta and nested virtualization in a guest), driven from a workstation over kubectl and SSH, with `--write-compat`. Exercised with stubbed `kubectl`/`ssh` only; not run on Macs ([runbook](docs/runbook-multi-mac-fabric.md)).
- **`kaironctl import preflight SOURCE`** checks a disk or OVA before import, offline: the format, OVF firmware and OS, and a GuestKit doctor report (from `guestkit` on `PATH`, or `--from-json`). Exit status 1 on `FAIL`, or on `WARN` with `--strict`. Covered by unit tests on fixtures; not run against a real disk or a live `guestkit` ([guide](docs/guides/machine-image-import.md#pre-import-inspection)).

**Fixed**

- **The dashboard image had no logo or tab icon**: `web/public/` was not copied into the build.
- **MachineSet scale-down now honors `MachineDisruptionBudget`.** When `spec.replicas` drops (HPA, KEDA, `kubectl scale`), kairon-controller deletes not-`Running` replicas first and then only as many `Running` ones as every matching budget in the MachineSet's namespace allows, using the same `LoadBudgetStates`/`AdmitDisruption` check as `kaironctl evacuate` and the fleet `MachineAutoscaler`. Held-back replicas are retried every reconcile tick; the MachineSet shows `ScaleDownBlocked=True` (reason `DisruptionBudget`) in the new `status.conditions` (added to both CRD copies) and records one Warning Event when it becomes blocked. Rollout replacement of outdated replicas is unchanged (paced by `maxUnavailable`/`maxSurge`, not budgets). Example: [`examples/autoscaling/machinedisruptionbudget.yaml`](examples/autoscaling/machinedisruptionbudget.yaml). Covered by unit tests with a fake API server; not run against a live HPA, KEDA or cluster ([guide](docs/guides/machineset-autoscaling.md#real-limits-today)).
- **Chart: `kairon-node` could not start with `migration.dataplaneTls`.** The `migration-adapter-tls` init container (busybox, image user root) set `runAsNonRoot: true` but no `runAsUser`, so the kubelet refused to start it. It now runs as 65532:65532, which matches `kairon-node`, the 0440/`fsGroup` Secret volumes and the `adapterHostPath` ownership requirement.

- **A network policy that FluxVM rejected left VM traffic unrestricted.** A bare port such as `443` is now sent as `tcp/443`; when FluxVM refuses a restrictive policy (HTTP 400 or 422), kairon-node blocks all of that VM's traffic and sets the policy status to `Error`. Unchanged policies, security groups, CNP documents and VM-edge settings are written at most every 5 minutes instead of on every pass, and `observedMachines`, `appliedMachines` and `effectiveSynced` are now cleared when they drop to zero or false. Claim egress accepts `443` as `tcp/443`; port ranges, which never took effect, are now rejected ([guide](docs/guides/network-policy.md#when-a-policy-cannot-be-applied)).
- **Network policy status and reset on several nodes.** A node no longer overwrites another node's failure (new `status.machineIssues`), and after a selector edit each node still resets its own Machines. When several policies select one Machine, only the one whose name sorts last writes to it. A halted Machine that is still selected keeps its rules, and deleting a policy no longer resets a Machine another policy selects.
- **`kairon-node` noticed guest and policy changes only after minutes.** The default resync interval (`--interval`, chart value `node.interval`) is now 10s instead of 5m, and 30s in `values-production.yaml`; each node lists Machines and network objects that often.
- **`console.enabled=true` left `kairon-ui` crash-looping** because it could not read its TLS key. `kairon-node` and `kairon-ui` pods now set `fsGroup: 65532` when they mount TLS Secrets.
- **`-n NS` after the verb was rejected** by many `kaironctl` commands.
- **MachineSet scale events repeated on every reconcile** while a disruption budget held replicas back. One event is now recorded per `spec.replicas` change, tracked in the new `status.desiredReplicas`.
- **`kaironctl selftest` reported "never finished booting" when it could not read the serial console** (bad CA or token). It now says so.
- **`kaironctl network flows|drops|stats` and the dashboard Network panel showed dashes and zeros** for FluxVM's own field names.
- **Cloning or forking a running QEMU Machine ended in `Error`.** Both are now refused up front, using the new `status.backend`. A failed disk copy or runtime restart is retried once a minute, and an image import, or a download that failed after transferring data, every 5 minutes, instead of on every pass. Failures that cost nothing to repeat, such as an unwritable image cache, are retried on the next pass. The dashboard refuses the same forks.
- **Deleting a Machine** no longer fails with HTTP 422 when the finalizer list changed underneath it, and a Machine that never recorded a runtime ID now has its FluxVM record found by name and removed, unless another Machine may own it (deletion waits while FluxVM is unreachable).
- **`kaironctl diagnose` flagged a woken Machine as unhealthy**, and `kaironctl uninstall --dry-run` printed nothing.

Upgrading: apply the updated CRDs (`kaironctl upgrade` does; `helm upgrade` alone does not). Without them the three new status fields are dropped: kairon-node rewrites Machine status on every resync, MachineSet scale events are not recorded, and policy status can flip between nodes.

- **Lab drill scripts** that could not pass on a single node: `lab-run.sh` stopped without recording results on a note containing an apostrophe, `guest_exec` ignored `KAIRON_UI_CA`, the backup drill waited for the wrong phase after a halt, the hibernate drill's probe did not survive a fresh boot, and the incident drill could not capture packets. Single-node results of 2026-11-30 are in [`docs/COMPATIBILITY.md`](docs/COMPATIBILITY.md#single-node-re-run-2026-11-30).

- **A Machine booting from a PersistentVolume lost its disk writes on `Stop`.** Except for Atlas rbd, Kairon's own Block volumes and annotated shared hostPaths, the guest wrote to a qcow2 overlay beside the VM, which `Stop` and delete remove; the volume never changed. FluxVM now opens every `spec.volumes[0]` in place. A node-local volume still doesn't live-migrate (Kairon blocks it) and its hibernated state resumes only on its own node ([guide](docs/guides/machine-storage.md#where-the-guests-writes-go)).
  - **Before you upgrade or stop a volume-booted Machine:** a runtime created earlier keeps its overlay and is now marked `BootVolumePersistent=False`. `Stop` still deletes that data; [copy it to the volume first](docs/guides/machine-storage.md#machines-created-before-this-behaviour).
  - **Newly required:** a raw `disk.img` (qcow2 is refused), the `qemu` backend, FluxVM write access to the volume path, and one running Machine per volume. `spec.volumes[0].readOnly: true` keeps the old throwaway overlay, for example for a golden disk shared by several Machines.

## Known issues in v0.10.11

Found in the single-node test described above and not fixed:

- **Backing up a running VM can fail and leave the guest hung.** A running VM with 1.5 GiB of memory failed to back up in both of two attempts on a host with a slow disk (fsync p99 326 ms), with FluxVM QMP timeouts. After the second attempt the guest stayed hung while Kairon still showed the Machine `Running` and `Ready`; `kaironctl restart` recovered it with its data intact. Backup and restore passed on a halted VM and on a running 768 MiB VM. Do not take `Running`/`Ready` as proof that the guest responds after a failed backup.
- **The default `user` network blocks guest outbound traffic** with a current FluxVM until the Machine has an [egress policy](docs/guides/machine-egress.md) (`spec.network.egress`). cloud-init `packages` then fail inside the guest while the Machine shows `Running`, and forwarded ports answer only on the node itself.
- **Cloning a `Halted` Machine can exceed the wait time** on a slow disk; in the last test the data arrived later. Export and clone of a halted Machine need `node.diskDirs` on a Helm install.
- **Failed in a single-node VM drill on `main` on 2026-12-05** (106 checks passed, 20 failed; the causes are not all diagnosed, and some may come from the test host or the drill scripts): the graphical console and `vnc screenshot` (`kairon-node` got `permission denied` on FluxVM's VNC socket); the text console (the FluxVM WebSocket handshake answered 400); hot-adding a CPU from 2 to 3 (the self-test's hot-add from 1 to 2 passes); booting a Machine from a PVC volume, and with it the PVC hot-attach checks; starting with a CD-ROM attached; `machineset history`. `guestfs` needs libguestfs on the node, which the image does not include.
- **`scripts/deploy-remote.sh` does not give the services it installs access to a cluster.** On a fresh k3s host they keep restarting with `kubernetes endpoint not configured` and `--self-test` fails unless you also pass `--apply-crds --apply-rbac` and `--kube-url`, `--kube-token` and `--kube-ca`.
- **`spec.network.staticNetwork: true` on a `tap` network with `netns: true` does not work:** in the test the guest sent traffic from `0.0.0.0` and had only a link-local static address. The same network with DHCP passed.

Known before that test:

- An incremental S3 backup that a synthetic full was built from cannot be restored once an earlier backup of its chain is deleted, although it still shows `Succeeded`. Restore the synthetic full, which holds the same point ([guide](docs/guides/machine-backup-incremental.md)).

- The shipped `KaironMigrationDataPlaneUnencrypted` alert selects `kairon_migration_dataplane_encrypted{phase=~"Starting|Running"}`, but the metric has only `namespace` and `name` labels, so the alert cannot match.

# Kairon v0.10.6 (2026-11-18)

A feature release on v0.10.5: offline `kaironctl` commands for moving to and from KubeVirt and for checking and scaffolding Machines, multi-VM OVF import, and Helm pod-scheduling values (all default off). There are no CRD schema changes and no behaviour changes that need upgrade steps. It has been verified by unit tests, CI, and a build, test and offline-command run on a Linux dev host; no install, upgrade or self-test of v0.10.6 on a cluster has been recorded (see [`TEST_REPORT.md`](TEST_REPORT.md)).

**Added**

- **`kaironctl import kubevirt FILE...`** converts KubeVirt `VirtualMachine` manifests (YAML or JSON, multi-document, `-` for stdin) into Kairon Machine manifests, offline: it reads files only and never contacts a cluster. It maps name, namespace, labels, CPU, memory, run strategy, secure boot, TPM, PVC/DataVolume/containerDisk disks and `#cloud-config` user data; anything a Machine cannot express (Multus networks, host devices, SR-IOV, instancetype references, extra disks, ...) is reported as `warning: VM: PATH not converted: REASON` on stderr, and `--strict` exits non-zero. Covered by unit tests on hand-written fixtures only; not run against a real cluster or a real migrated VM ([docs/CLI.md](docs/CLI.md#resources--power)).
- **`kaironctl preflight FILE...`** checks Machine manifests (YAML or JSON, multi-document, `-` for stdin) offline, before they are applied: the embedded CRD schema (unknown fields, wrong types, bad enums, missing required), the stateless rules of the Machine admission webhook (called through the same functions), the `secureBoot`/`tpm` backend rules and hotplug headroom warnings, and with `--image-doctor` a read-only `guestkit doctor --json` boot score when guestkit is installed. Output is a table or `-o json|yaml`; exit 1 on errors, `--strict` also on warnings. It never contacts a cluster, does not know nodes, quotas or images, and is not a substitute for the webhook. Covered by unit tests only ([docs/CLI.md](docs/CLI.md#preflight-offline-manifest-check)).
- **`kaironctl export kubevirt FILE...`** converts Kairon Machine manifests (YAML or JSON, multi-document, `-` for stdin) into KubeVirt `kubevirt.io/v1` `VirtualMachine` manifests, offline, as an exit path with no lock-in: it reads files only and never contacts a cluster. It maps name, namespace, labels, CPU, memory, run strategy, secure boot, TPM, PVC volumes and disks, OCI images (as `containerDisk`) and cloud-init (as `#cloud-config` user data); anything KubeVirt cannot express here (hotplug bounds, accelerators, Mac fabric, network fabric, tenant fence, placement, ...) is reported as `warning: MACHINE: PATH not converted: REASON` on stderr, and `--strict` exits non-zero. Covered by unit tests on hand-written fixtures only; not applied to a real KubeVirt cluster ([docs/CLI.md](docs/CLI.md#resources--power)).
- **Helm pod knobs** `podAnnotations`, `podLabels`, `topologySpreadConstraints`, `priorityClassName`, `terminationGracePeriodSeconds`, `extraEnv` and `extraEnvFrom` for `controller`, `node`, `csiNode`, `csiController` and `ui`; all off by default, so the default render is unchanged. Checked with `helm template` only; not installed on a cluster ([Helm deploy](docs/deploy/helm.md)).
- **`kaironctl import ova` accepts multi-VM OVFs** (a `VirtualSystemCollection` or several `VirtualSystem` entries, which used to be rejected): it prints one Machine per VM as a multi-document YAML stream (DNS-safe, unique names; CPU, memory and the OVA image mapped as for a single VM) and reports startup ordering, vApp properties, shared disks and extra disks as `warning:` lines on stderr. Single-VM behaviour is unchanged. Covered by unit tests on hand-written OVF fixtures only; not run against a real VMware export ([guide](docs/guides/migrate-from-vmware.md#ovas-with-several-vms)).
- **`kaironctl new machine NAME --preset small|medium|large|gpu|windows|sandbox|database`** prints a commented starter Machine manifest, offline: it never contacts a cluster and needs no kubeconfig. Overrides: `--cpu`, `--memory`, `--disk-size`, `--image`, `--namespace`, `--ssh-key-file` (public keys only), `--cloud-init-file`, `--secure-boot`, `--tpm`, `--instance-type`, `--preference`, `-o yaml|json`; `--list-presets` lists the presets. The output is built from the real Machine type and checked with the webhook's Machine-create validators. Presets are untuned starting points; covered by unit tests only, including validation of every preset against the embedded CRD schema ([docs/CLI.md](docs/CLI.md#starter-manifests-offline)).

# Kairon v0.10.5 (2026-11-17)

A feature and chart-values release on v0.10.4: three new `kaironctl` commands/flags and chart values for flags that previously had no Helm setting. There are no CRD schema changes and no behaviour changes that need upgrade steps. It has been verified by unit tests, `helm template` and CI only; no install or upgrade of v0.10.5 on a real host has been recorded (see [`TEST_REPORT.md`](TEST_REPORT.md)).

**Added**

- **`kaironctl evacuate NODE --dry-run`** previews an evacuation: it lists the Machines on the node that would get a `MachineMigration` and those that would be skipped (blocked by a `MachineDisruptionBudget`, or already migrating), creates nothing and reads the cluster only. It cannot be combined with `--wait`. Covered by a unit test against a fake API server only ([docs/CLI.md](docs/CLI.md#migrate--recover--fence--snapshot)).
- **`kaironctl explain RESOURCE[.FIELD...]`** prints field documentation (type, required, enum values, descriptions) for any Kairon resource, offline, from the CRD schemas embedded in the binary; `-o json|yaml` gives a structured form and resource kinds complete in the shell. It documents the schema this build ships, not what a cluster serves. Covered by unit tests only ([docs/CLI.md](docs/CLI.md#meta)).
- **`kaironctl audit`** summarizes the MachineMigrations still present in the cluster: counts per phase plus a newest-first log with strategy, source/target node, downtime and message. Flags: `-n`, `--machine`, `--since`, `--limit`, `-o json|yaml`. Read-only; it cannot show migrations that were already deleted. Covered by unit tests against a fake API server only ([docs/CLI.md](docs/CLI.md#diagnostics)).
- **Helm value `node.imageMaxDownloadBytes`** sets `kairon-node -image-max-download-bytes` (the cap on one `httpURL` image download or OCI containerDisk pull). `0` (the default) renders no flag, so the 256 GiB default applies. Checked with `helm template` only; not installed on a cluster ([image import](docs/guides/machine-image-import.md#size-limit)).
- **Helm values `ui.rateLimit.rps` and `ui.rateLimit.burst`** set `kairon-ui -rate-limit-rps` / `-rate-limit-burst` (per-client-address limit; defaults 20 and 40 when left `null`, `rps: 0` disables it). Previously the chart had no way to set them. Checked with `helm template` only; not installed on a cluster ([dashboard guide](docs/guides/kairon-ui-dashboard.md#rate-limiting-and-login-lockout)).

**Fixed**

- **`kaironctl get protectionplans` and `kaironctl get macnetworks` now print tables.** [`docs/CLI.md`](docs/CLI.md) and the [Mac Fabric guide](docs/guides/mac-fabric.md#inspecting) listed both (and the `kmpp`/`kmn` aliases) but the table path answered `unknown resource`; only `-o json|yaml|name` worked. They reuse the tables of `kaironctl dr get` and `kaironctl mac networks`, take `-n` and `--selector`, and are covered by unit tests against a fake API server only.
- **Helm values `migration.requireEncryptedDataPlane` and `migration.heartbeatTTL`** set `kairon-node --migration-require-encrypted` and `--migration-heartbeat-ttl` (both off by default; they render only with `migration.enabled`). Until now only the flags existed and the chart had no way to pass them ([runbook](docs/runbook-migration-failures.md#unencrypted-migration-data-plane)). Checked with `helm template` only; not installed on a cluster, and no migration was run with either set.
- **Helm values `node.memoryReclaim.interval`, `node.pressureReport.enabled` and `node.pressureReport.interval`** set `kairon-node --memory-reclaim-interval`, `--pressure-report` and `--pressure-report-interval`. The guides named these flags but the chart had no way to pass them. Defaults render no extra flag (`pressureReport.enabled: false` renders `--pressure-report=false`). Checked with `helm template` only; not installed on a cluster ([DRS guide](docs/guides/node-maintenance-drs.md#pressure-signal), [elastic memory](docs/guides/machine-elastic-memory.md)).

# Kairon v0.10.4 (2026-11-12)

A security and reliability hardening patch on v0.10.3, from a review of the dashboard, node agent, migration peer and CSI node. No new features. It has been verified by unit tests and CI only; no install or upgrade of v0.10.4 on a real host has been recorded (see [`TEST_REPORT.md`](TEST_REPORT.md)).

**Upgrade notes / behaviour changes**

- **Backed qcow2 images are now refused.** A qcow2 boot image whose header names a backing file fails on the node. Flatten it first: `qemu-img convert -O qcow2 backed.qcow2 flat.qcow2`.
- **NaN, Inf and overflowing CPU/memory quantities are rejected** (for example `NaN`, `1e30Gi`), by the scheduler's parser and by the Machine admission webhook. Existing Machines that relied on such a value reading as "no request" must be given a real quantity.
- **`oidc:`-prefixed local usernames are rejected.** A `ui.auth.users` entry starting with `oidc:` stops the dashboard at startup and cannot log in; rename it before upgrading.
- **New flag `-image-max-download-bytes` (env `KAIRON_IMAGE_MAX_DOWNLOAD_BYTES`), default 256 GiB** on `kairon-node`. HTTP image downloads and OCI containerDisk pulls larger than this now fail; raise it if you legitimately use bigger images. The Helm chart has no value for this flag, so on a Helm install the default applies unless you add the environment variable to the `kairon-node` DaemonSet yourself; on a systemd host set it in `/etc/kairon/kairon-node.env` ([image import](docs/guides/machine-image-import.md#size-limit)).
- **X-Forwarded-For handling changed for `trustedProxyHeader`.** The rate limiter now uses the rightmost entry not inside `trustedProxyCidrs` instead of the leftmost. Make sure `trustedProxyCidrs` lists every proxy hop in front of `kairon-ui`, otherwise the last proxy's address becomes the client key and clients share one bucket.
- Apply the chart's CRDs when upgrading as usual (`kaironctl upgrade` does); there are no CRD schema changes in this release. With plain Helm, apply them first and keep your values: `kubectl apply --server-side -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v0.10.4/deploy/crd.yaml`, then `helm upgrade kairon oci://ghcr.io/zyvorai/charts/kairon --version 0.10.4 -n kairon-system --reuse-values`. A production install also needs its webhook TLS Secret and `kairon-migration-tls` ([getting started](docs/getting-started.md#evaluation-vs-production)); the production overlay alone does not install.

**Fixed**

- **Rate limiting behind a trusted proxy could be evaded.** The client address was taken from the leftmost `X-Forwarded-For` entry, which the client controls, so a client could choose its own bucket. It now walks from the right and skips trusted proxies.
- **Image downloads are size-capped.** A `spec.image.source.httpURL` download is limited to `kairon-node -image-max-download-bytes` (env `KAIRON_IMAGE_MAX_DOWNLOAD_BYTES`, default 256 GiB); a larger `Content-Length` or an over-long body fails cleanly and leaves no temp file, so an endless response cannot fill the image-cache disk. The per-download HTTP transport now also closes its idle connections.
- **Local usernames may not start with `oidc:`.** That prefix namespaces OIDC session subjects and those subjects are always treated as valid; `ui.auth.users` entries using it are now rejected at startup and refused at login. The seeded `admin` user and default login are unchanged.
- **Login-attempt counting is race-free.** The idle-entry sweep could evict a username's state while a failed login was being recorded on it, dropping that failure from the lockout count.
- **A qcow2 boot image with a backing file is refused.** The header's backing-file path is read on the node (by `qemu-img convert` and by the hypervisor), so an image author could pull any file `kairon-node` can read into the guest's disk; the pinned digest does not help because the author controls the bytes. Flatten such an image with `qemu-img convert` first. `qemu-img convert` for qcow2 seeding now also pins `-f qcow2` instead of probing the format.
- **Non-finite or overflowing CPU/memory quantities are rejected.** `NaN`, `Inf` and out-of-range values such as `1e30Gi` used to parse to an arbitrary integer (usually 0), which read as "no request" and skipped the scheduler's capacity check. The Machine admission webhook rejects them through the same parser.
- **Migration peer: concurrent `prepare` and `heartbeat` races.** Two simultaneous prepares of one session ran `Driver.Prepare` twice and leaked the first reservation; a heartbeat that read `Prepared` could write it back over a commit that finished in between, after which the reaper could abort a destination that had already committed. Prepare is now serialized per session and a heartbeat skips its write while a commit/abort/reap holds the session.
- **Machine finalizer adds are optimistic-locked.** `kairon-node`'s `runtime-cleanup` finalizer and the controller's atlas/cilium finalizers were added with whole-list merge patches from the same listing, so on a new Machine one could erase the other (a lost `runtime-cleanup` leaks the VM on delete). The add now carries `resourceVersion`; the loser gets a 409 and retries next tick.
- **CSI node hardening.** CHAP passwords no longer appear in `iscsiadm`/`targetcli` error text (which reaches kubelet and Pod events); iSCSI portals/IQNs, NVMe NQNs and `fsType` are validated before they reach a command line, a targetcli path or the NVMe-fabrics option string.
- **OCI containerDisk pulls are size-capped** by the same `-image-max-download-bytes` limit as HTTP downloads (compressed layer and extracted disk file).

# Kairon v0.10.3

A hardening and install-fix release, prepared from a review of the install, upgrade, reliability and security paths. The published `v0.10.3-rc2` build was installed fresh from the chart with default image tags and passed the standard self-test on a real KVM host (see [`TEST_REPORT.md`](TEST_REPORT.md) for exactly what was and was not verified).

**Install and upgrade (fixes for v0.10.2)**

- **The default image tag was wrong.** Release images are tagged `v0.10.2`; the chart asked for `0.10.2`, so a default `helm install` ended in `ImagePullBackOff`. Image tags now default to `v` plus the chart's `appVersion`. v0.10.2 installs need `--set controller.image.tag=v0.10.2 --set node.image.tag=v0.10.2 --set ui.image.tag=v0.10.2` (and the same for `csiNode`/`csiController` if enabled).
- **The production profile fails fast.** `-f values-production.yaml` enables the admission webhook, which needs `webhook.tlsSecretName` and `webhook.caBundle`; without them the controller got an invalid volume. The chart now stops with a message, and the README and getting-started list the prerequisite Secrets.
- **`kaironctl upgrade` applies the chart's CRDs first** (Helm never upgrades `crds/`). The release notes' upgrade command also applies CRDs and uses `--reuse-values`, so a production install is not reset to evaluation defaults.
- **Node image cache.** The `node.imageCacheDir` host directory must be owned by UID 65532; documented in the quick-start and `values.yaml`.
- **Raw manifests.** Releases attach `kairon-manifests-<tag>.tgz` with images pinned to the tag (the `deploy/*.yaml` files in the repo use `:latest`).
- **`kaironctl selftest`** no longer fails `boot` when the dashboard has serial logs disabled (HTTP 501).
- **`spec.network.egress` was missing from the Helm chart's CRDs.** The field (the VM's outbound policy, added after v0.10.2) was in `deploy/crd.yaml` only, so a Helm install had no schema for it and the API server would drop it when set. The chart's `machines` CRD now includes it and `deploy/crd.yaml` is regenerated from the chart again. **Apply the CRDs when upgrading** (`kaironctl upgrade` does this; with Helm use `kubectl apply --server-side -f .../deploy/crd.yaml`).
- `scripts/validate.py` now derives the expected chart version from `VERSION` instead of a hard-coded number.

**Security**

- OIDC: session subjects are `oidc:`-prefixed so an identity provider user cannot inherit a local account's rights; unverified emails are rejected; login is bound to the originating browser (login CSRF). **OIDC sessions issued by an older version stop working once; users sign in again.**
- A removed local user's session is rejected. The `viewer` role can no longer use port-forward tunnels or export downloads.
- Dashboard security headers; image downloads refuse link-local addresses (cloud metadata); `--image-root` is checked after resolving symlinks; privileged host-port forwards in dashboard creates need an admin; `seccompProfile: RuntimeDefault` on the non-root containers.
- `kaironctl mcp serve --allow-write` warns when the weak default approval mode is in use. The admission webhook warns when `spec.cloudInit`/`spec.network.forwards` of an existing Machine is edited (they are read only at create).

**Reliability**

- Leader-election renewals are bounded below the lease duration (a hung apiserver call could leave two active controllers); the dashboard reuses one connection pool to the nodes instead of leaking a TLS connection per proxied request; the webhook server has timeouts and graceful shutdown; a backup or restore that exceeds its deadline is now recorded as Failed; `qemu-img` conversions have a timeout; image-cache and login-attempt state no longer grow without bound.

**Release process**

- `latest` moves only after signing, the chart, the CLI and the MCP Registry entry all succeed. A tag with a hyphen (for example `v0.10.3-rc1`) is a GitHub pre-release and skips the MCP Registry and `latest`. The tag, `VERSION`, `Chart.yaml` and `server.json` must agree before anything is built ([`docs/RELEASING.md`](docs/RELEASING.md)).

**Known gaps** (unchanged or not addressed here): own-password changes do not revoke other sessions; machines created directly with `kubectl` bypass the dashboard's port-forward check; live migration, multi-node, GPU, NVMe-oF, DR and the macOS node have no new verification.

# Kairon v0.10.2

A patch on v0.10.1 that fixes the release pipeline. No runtime changes.

- **Release workflow.** `helm push` logs in to ghcr.io explicitly with
  `helm registry login` (it returned 403 on the shared self-hosted runners),
  and the MCP Registry step no longer fails a re-run when the version is
  already listed.
- **CI.** Jobs run on the `zyvor-build` self-hosted runners, with per-job
  docker config and cosign install directories.
- **Docs.** MCP Registry install, lab runner runbook, feature stability
  policy, and leaving Nutanix.

# Kairon v0.10.1

A patch on v0.10.0 that adds the MCP server image and the MCP Registry listing.

- **MCP server image.** `ghcr.io/zyvorai/kairon-mcp` is built and pushed with
  the other release images.
- **MCP Registry listing.** Kairon is listed as `io.github.zyvorai/kairon`. The
  server is read-only by default; write tools need `--allow-write`, which the
  image never sets.

# Kairon v0.10.0

Released 2026-10-14.

HTTPS by default for the dashboard and the console relay, `kaironctl selftest`,
virtctl parity in `kaironctl`, and a large set of experimental features: agent
sessions and agent sandboxes, Mac Fabric, cross-cluster DR, DRS and node
maintenance, per-disk I/O QoS, accelerator and vGPU profiles, NVMe-oF storage,
incremental S3 backups, topology-aware placement, elastic memory, virtual
networks, hibernate, adaptive live migration and incident bundles. Experimental
features are opt-in; what has run on real hardware is in
`docs/COMPATIBILITY.md`.

## Upgrade notes

- **Two breaking defaults**, described below: the dashboard serves HTTPS, and
  the kairon-ui to kairon-node console hop uses TLS. Upgrade kairon-ui and
  kairon-node together, and give clients `https://` and `KAIRON_UI_CA`.
- **Apply the CRDs and RBAC before the new binaries** (`kubectl apply
  --server-side -f deploy/crd.yaml` and `deploy/rbac.yaml` from the tag, or
  `deploy-remote.sh --apply-crds`; Helm applies `crds/` only on first install).
  New CRDs: `AgentSession`, `MachineAcceleratorProfile`, `MachineBackupPolicy`,
  `MachineExport`, `MachinePreference`, `MachineClusterInstanceType`,
  `MachineClusterPreference`, `MachineProtectionPlan`, `MacNetwork`,
  `NodeTopology` and `VirtualNetwork`; `Machine`, `MachineBackup`,
  `MachineMigration`, `MachinePool`, `MachineClaim` and `MigrationPolicy` gain
  fields. Without the new RBAC, the dashboard's Timeline, System and backup
  actions, `kaironctl expose`, `adm log-verbosity` and agent sessions fail with
  403.
- **FluxVM 0.4.8** has every route this release uses. The agent-session screen
  and `spec.engine` need a FluxVM newer than 0.4.8; older ones answer 404 or
  ignore the field.

## Breaking: the dashboard serves HTTPS by default

`kairon-ui` no longer serves plain HTTP unless asked to. With no certificate it
generates a self-signed one at startup; `-tls-cert`/`-tls-key`, Helm
`ui.tls.secretName` and `deploy-remote.sh --ui-tls-cert/--ui-tls-key` supply a
real one. What to change:

- **Clients**: use `https://` in `KAIRON_UI_URL` and set `KAIRON_UI_CA` to a
  self-signed certificate (`kaironctl`, the SDKs' `ca_file`/`fetch`, MCP, `curl
  --cacert`).
- **Ingress**: the chart now annotates the backend as HTTPS
  (`ui.ingress.backendProtocol`); other controllers need their own annotation.
- **Probes and Services** in the chart and `deploy/ui.yaml` use HTTPS and a port
  named `https`.
- **Uploaded images**: `kairon-ui` marks image sources
  `insecureSkipTLSVerify: true` when its own certificate is self-signed (the
  digest still guarantees the bytes).
- **Opt out** with `-insecure-http` / `KAIRON_UI_INSECURE_HTTP=true`,
  `ui.insecureHttp: true`, or `deploy-remote.sh --ui-insecure-http`; it conflicts
  with a certificate and logs a warning.

## Breaking: the console relay hop is TLS by default

With `console.enabled` (or `deploy-remote.sh --with-console`) the
kairon-ui to kairon-node hop now uses one-way TLS by default. Helm generates a
private CA and a server certificate for the fixed name `kairon-node`
(Secret `kairon-console-tls`, kept across upgrades) and kairon-ui verifies that
name, so it works for every node address. `console.tls.secretName` brings your
own; `console.tls.serverName` sets the verified name for it;
`console.tls.enabled: false` (or `--console-insecure-http`) keeps plain HTTP.
`deploy-remote.sh` now applies the TLS keys to existing env files too instead of
only warning. kairon-node and kairon-ui must be upgraded together: a new ui
dialling an old plaintext node (or the reverse) fails the console hop until both
match.

Also new: `kaironctl selftest` and the dashboard Self-test page,
`deploy-remote.sh --remote-build`, `--image-cache-dir`, `--self-test`.

## Added: Mac Fabric (experimental)

kairon-node on a Mac now publishes its capabilities on the Node:
- labels: `apple-chip`, `apple-chip-generation`, `macos-version`, `vz.rosetta`, `vz.nested-virtualization`,
  `thunderbolt` and `thunderbolt-fabric`;
- annotations: the model, the performance and efficiency cores, and the Thunderbolt Bridge addresses.

Rosetta, nested virtualization and the macOS version come from FluxVM's `GET /v1/host/apple`.

Scheduling:
- A Machine's new `spec.apple` asks for a minimum chip generation and macOS version, Rosetta, nested
  virtualization, and `networks`; the scheduler filters Macs on these.
- vz Machines go only to Macs and tolerate their `vm-only` taint automatically. Other backends never go to a Mac.

The new `MacNetwork` CRD (`kmn`) is a private Layer-2 network for vz Machines across Macs:
- kairon-controller gives it a subnet in `10.89.192-254.0/24`, a UDP port, and each member Mac a stable slice of
  guest addresses.
- With `spec.fabric` it runs over the Thunderbolt Bridge addresses of the Macs started with
  `--thunderbolt-fabric`.
- kairon-node with `--mac-fabric-secret-file` writes FluxVM's `overlay.json` and per-network keys, derived on each
  Mac from a shared secret so no key is stored in the API.

Also:
- `kaironctl mac nodes|networks|network`.
- The dashboard's Nodes page has a Platform column and Mac details.
- `deploy/macos/rbac.yaml` gives kairon-node read access to `macnetworks`.

No FluxVM change is needed. Do not run FluxVM's fleet agent overlay sync on the same Mac (use `--no-overlay-sync`).

The lab has no Macs. `scripts/lab-mac-fabric.sh` ran on a Linux cluster with three simulated Mac Nodes:
capability scheduling, backend isolation, network allocation, membership scheduling, the overlay files, key rotation
and a Mac leaving a network all passed. Booting on real Macs and traffic between them have not run. See
`docs/guides/mac-fabric.md` and the "Mac Fabric" section of `docs/COMPATIBILITY.md`.

## Added: DRS on measured pressure (experimental)

`-drs-signal pressure` (Helm `controller.drs.signal`) has DRS plan from
measured PSI instead of reservations. kairon-node publishes the host's PSI
(some avg60 of cpu, memory and io) and each local Machine's own cgroup PSI on
its Node's `kairon.zyvor.dev/pressure` annotation every 30 s
(`--pressure-report-interval`, `--pressure-report=false` to stop). A node at
or above `-drs-pressure-threshold-percent` (default 25) is hot; DRS moves its
most stalled Machine to the calmest node below half the threshold, through
the same hard filters, disruption budgets and cooldown as before. Nodes with
no sample newer than `-drs-pressure-max-age` (default 2m) are left out.
`kaironctl drs plan --signal pressure` shows per-node PSI and why each move
is planned, and the Events carry the same reason. New metric
`kairon_node_psi_some_avg60_percent`. The default signal stays `reserved`.

Needs FluxVM with `GET /v1/host/pressure`. With an older one kairon-node logs
a warning and publishes nothing, and DRS treats the node as unmeasured.

Ran on one real node against a synthetic calm node in recommend mode; an
automatic move between two real nodes has not run. See the "Pressure signal"
section of `docs/guides/node-maintenance-drs.md` and the "Node maintenance
and DRS" section of `docs/COMPATIBILITY.md`.

## Added: per-disk I/O QoS

`spec.image.io.throttle` (root disk) and `spec.disks[].io.throttle` cap a
disk's IOPS and bandwidth on the `qemu` backend: `iopsTotal` or
`iopsRead`/`iopsWrite`, `bpsTotal` or `bpsRead`/`bpsWrite`, and bursts with
`iopsTotalMax`/`bpsTotalMax` for `burstSeconds`. The CRD refuses
combinations QEMU would refuse and a throttle on a `vhost-user-blk` disk.
Changing or removing a limit on a running Machine takes effect without a
restart; `status.appliedDiskThrottles` shows what kairon-node last set.

Needs FluxVM with `DiskIo.throttle` and
`PUT /v1/vms/{id}/disks/{name}/throttle`. An older FluxVM refuses a create
or attach that carries a throttle (unknown field) and returns 404 for the
live update; Machines without a throttle are unaffected.

virtiofs DAX is not part of this: QEMU 10.2's `vhost-user-fs-pci` has no
`cache-size` and Cloud Hypervisor v53's `--fs` has no `dax`. See
`docs/guides/disk-qos.md` and the "Disk QoS" section of
`docs/COMPATIBILITY.md`.

## Added: accelerator profiles (experimental)

A cluster-scoped `MachineAcceleratorProfile` names an accelerator shape:
class, vendor and model or a vGPU profile, `count`,
`memory.minimumPerDevice`, `topology.p2pRequired` (one PCIe root),
`topology.sameNuma`, and an optional RDMA `nic` on the same PCIe root.
Machines ask for it with `spec.accelerators: [{name, profile}]`.
kairon-controller copies the profile into the Machine's `spec.devices` once,
before scheduling, and records `name=profile@generation` in the
`kairon.zyvor.dev/accelerators` annotation. Editing the profile later does
not change existing Machines. While a profile is missing, or asks for live
migration (`migration.required`, not possible with passthrough or vGPU
yet), the Machine stays Pending with `AcceleratorProfileUnavailable`.

Profile status has `Ready`, `Available`, `capacity`, and per node how many
more Machines its free devices could take. New metrics:
`kairon_accelerator_profile_capacity` and
`kairon_accelerator_profile_machines`. `kaironctl get acceleratorprofiles`
lists them. The chart grants kairon-controller access to the new CRD.

Also: vGPU instances on a parent that is not a PCI device (such as `mbochs`)
can now satisfy `samePcieRoot`, with that parent counting as their root.

On one node with the kernel's `mbochs` sample driver, profile status, CRD
validation, expansion and boot with two vGPUs, capacity, waiting and
unsatisfiable Machines, profile edits and delete have run. Whole GPUs with
`p2pRequired`, an RDMA NIC next to GPUs, multi-NUMA `sameNuma` and NVIDIA
profiles have not. See `docs/guides/accelerator-profiles.md` and the
"Accelerator profiles" section of `docs/COMPATIBILITY.md`.

## Added: DR networking and scheduled DR tests (experimental)

`MachineProtectionPlan` gains `spec.network` and `spec.test.every`:

- `network.preserveIP`: the standby pins each mirrored spec to the
  VirtualNetwork address the Machine has on the active site, so a failover
  brings it up with the same address. The `NetworkReady` condition says
  whether the standby's VirtualNetwork can take every address; a failover
  refuses to create a Machine whose address is unavailable.
- `network.dns`: the active site writes an external-dns `DNSEndpoint`
  `dr-<plan>` with an A record per protected Machine (floating IP,
  VirtualNetwork address or guest IP); the standby and a fenced site delete
  theirs, so names follow the Machines. Condition `DNSPublished`. Helm's
  `controller.dr.enabled` now also grants access to `dnsendpoints`.
- `test.every` (at least 5m): the standby runs a DR test by itself, ends it
  as soon as it has a result, and keeps it in `status.lastTest` (condition
  `LastTestSucceeded`) with the next one in `status.nextTest`.
- New metrics `kairon_dr_last_test_success`,
  `kairon_dr_last_test_timestamp_seconds` and `kairon_dr_dns_records`.
  `kaironctl dr status` shows the last and next test and the DNS records.

Fixed: the plan's status was written with a merge patch, so a field a new
run left empty kept the previous run's value. A second DR test on the same
plan inherited the first one's restored Machines and reported success
without restoring anything; `nextTest` and other cleared fields never
cleared. The status is now replaced as a whole (JSON patch).

Fixed: an S3 backup's `pointInTime` was the time kairon-controller accepted
it, but kairon-node captures the disk on a later tick, so a restore could
hold writes newer than its point in time (13s in the lab). kairon-node now
sets it when it starts the FluxVM job.

Fixed: a failover or DR test failed on a single API server timeout or 5xx;
it now retries on the next pass, with the error in the run's message.

Fixed: kairon-controller marked a MachineBackup or MachineBackupRestore
Failed on any reconcile error, including an API server timeout, and a
policy's retention then deleted the failed backup. In the lab this lost a
synthetic full and a planned failover's final backup, and the handoff then
waited for it forever. Timeouts, throttling and 5xx are now retried, and a
handoff takes a final backup again if it disappears.

Fixed: a VirtualNetwork Machine whose status write after create was lost
never reported `status.network.virtualNetwork`; kairon-node now fills it
in from the network's allocation.

The lab ran on one cluster with the two sites as namespaces and no
external-dns; moving a floating IP between real clusters and external-dns
writing to a real zone have not run. See `docs/guides/cross-cluster-dr.md`.

## Added: cross-cluster DR (experimental)

A `MachineProtectionPlan` (`kmpp`) protects a group of Machines across two
clusters. The same plan exists on both, each pointing at the other's API
server through a credentials Secret in kairon-controller's namespace
(`deploy/dr-peer-rbac.yaml` creates the ServiceAccount the peer uses). The
active site backs the Machines up to S3 with incremental backups; the
standby mirrors their specs and imports the restore points, and reports the
RPO against `spec.rpo`. `kaironctl dr failover` on the standby brings the
Machines up there in `dependsOn` waves from the newest restore points;
`--planned` halts the active site first and takes final backups, so nothing
is lost. An epoch fences the old site: when it reconnects and sees a higher
epoch, it halts its Machines and stops replicating. `kaironctl dr test`
restores copies into an isolated bridge while production keeps running.
New metrics: `kairon_dr_rpo_seconds`, `kairon_dr_active`,
`kairon_dr_peer_reachable`, `kairon_dr_last_rto_seconds` and
`kairon_dr_last_data_loss_seconds`. Off by default; Helm
`controller.dr.enabled`. No FluxVM change is needed.

The lab ran both sites as two namespaces of one k3s cluster, sharing one S3
gateway; two real clusters and a real network partition have not run. See
`docs/guides/cross-cluster-dr.md` and the "Cross-cluster DR" section of
`docs/COMPATIBILITY.md`.

## Fixed: backup policy consolidation

Retention consolidated a chain into a synthetic full whenever its base was
not itself a kept point, which with hourly retention meant after almost
every incremental: each one rewrote a full layer in S3 and deleted the
chain before it. Retention now consolidates only bases older than its
window (the longest of `hourly` hours, `daily` days and `monthly` months).
And once a chain was consolidated, a `MachineBackupPolicy` ignored the
synthetic full and took a new full every time; it now continues the chain
with an incremental on it.

## Added: vGPU profiles and GPU health (experimental)

`spec.devices[].profile` asks for a vGPU (mediated device) of a profile, such
as NVIDIA `GRID A100-3-20C`, instead of a whole GPU. kairon-node publishes
each node's mdev parents, profiles and free instances in `NodeTopology`
`status.mediatedDevices` (limit them with `--mdev-parents`, Helm
`node.mdevParents`). The scheduler places profiles by free instances and
GPU memory and gives each a UUID that is stable for the Machine.
kairon-node creates the instance through FluxVM when the Machine starts
and removes it when it stops or is deleted. MIG-backed profiles carry their
slices and memory.

GPUs carry `health` (`Healthy`, `Degraded`, `Unhealthy`) from FluxVM's AER,
PCIe link and `nvidia-smi` checks; `Unhealthy` GPUs and vGPU parents are not
handed out. New metrics: `kairon_gpu_vram_mib`, `kairon_gpu_devices` and
`kairon_vgpu_available_instances`. `kaironctl node topology` shows vGPU
parents, health and GPU memory. Needs FluxVM with `/v1/host/mdev`.

On one node with the kernel's `mbochs` sample driver, inventory, health,
boot with a vGPU, accounting, stop, start and delete have run. NVIDIA vGPU
and MIG need NVIDIA hardware and have not. On nodes that also run KubeVirt,
turn off its mdev management. See `docs/guides/gpu-vgpu.md` and the "GPU
and vGPU" section of `docs/COMPATIBILITY.md`.

## Added: node maintenance mode and DRS rebalancing (experimental)

`kaironctl node maintenance enter NODE` puts a node into maintenance. The
controller cordons it, migrates its Machines to other nodes (live, or cold
for Machines live migration refuses), and applies `--fallback` to Machines no
other node can take: `wait` (default), `stop` or `hibernate`. The node reports
`Entering` and then `InMaintenance` in annotations, Events and the
`kairon_node_maintenance` metric. `exit` uncordons the node if the controller
cordoned it and restores every Machine it parked. It is on by default
(`controller.nodeMaintenance.enabled`) and acts only on annotated nodes; the
chart now grants the controller `patch` on nodes and `create` on
machinemigrations while it is on.

DRS (`-drs-mode`, Helm `controller.drs.mode`, default `off`) plans
migrations that narrow the gap between the most and least utilized nodes,
measured on reserved CPU and memory. Every move passes the scheduler's hard
filters and disruption budgets, and each Machine has a cooldown. `recommend`
records Events and `kairon_drs_*` metrics; `automatic` also creates the
migrations, one round at a time. `kaironctl drs plan` shows the plan.

On one node, maintenance (cordon, the three fallbacks, exit) and DRS
recommend mode have run; migrating Machines away and DRS moves need two
nodes and have not. See `docs/guides/node-maintenance-drs.md` and the "Node
maintenance and DRS" section of `docs/COMPATIBILITY.md`.

## Added: NVMe-oF storage and raw Block volumes (experimental)

Kairon's CSI driver now provisions NVMe-oF volumes as well as iSCSI. Set
`csiController.nvmePortals` (`tcp:IP:PORT`, `rdma:IP:PORT`) and give a
StorageClass `transport: nvme-tcp` or `nvme-rdma`. The controller drives the
kernel NVMe target through configfs, and the node plugin connects through
`/dev/nvme-fabrics`, so no `nvme-cli` is needed. Every portal is a path, and
native NVMe multipath merges them.

`volumeMode: Block` now works on Kairon's own driver for both transports. A
Block boot volume is seeded from `spec.image.source` and booted in place. A
Block data disk attaches as the device itself. `spec.disks[].io` and
`spec.image.io` choose the bus (`scsi`, `virtio-blk`, `vhost-user-blk`) and the
`aio`, `cache`, `iothread` and `queues` settings. Machines report a
`StoragePaths` condition.

Needs FluxVM with per-disk `io`, `root_disk_io`, `disk_hotplug_ports` and the
block-device cgroup allowlist. What ran is in the NVMe-oF section of
`docs/COMPATIBILITY.md`; the limits (no DH-CHAP, soft-RoCE only, one node) are
in `docs/guides/machine-storage-nvmeof.md`.

## Added: incident bundles (experimental)

`kaironctl diagnose machine NAME --deep` writes one tar.gz for a Machine: its
Kubernetes state (Machine, events, migrations, Node, NodeTopology, the ranked
causes) and FluxVM's bundle from its node (QMP state, cgroup and PSI, console
log, dataplane, optional `--pcap`). `--memory-dump` also dumps guest memory on
the node (QEMU; the guest pauses while it is written) and
`kaironctl diagnose memory-dump` downloads it with a sha256 check. Secrets are
redacted by default (`--no-redact` keeps them). Needs FluxVM with
`/v1/vms/{id}/diagnostics`, the node console relay (`KAIRON_NODE_CONSOLE_TOKEN`)
and an administrator `KAIRON_UI_TOKEN` or account. See
`docs/guides/machine-incident-bundle.md`.

## Added: agent sessions (experimental)

An `AgentSession` wires a FluxVM agent session into Kairon: a sandbox VM with a
git workspace (cloned or read-only), a compiled egress, filesystem and
process policy, budgets, checkpoints, live forks and an event ledger. Sessions
are scheduled and counted against `MachineQuota` like Machines, and their
status mirrors FluxVM's (preview tokens and git URL credentials are never
written to status).

- Commands matching `policy.process.ask` wait for an admin's approval
  (`kaironctl session approve|deny` or the dashboard). Approving is admin-only
  even for sandbox operators, and there is no MCP approve tool, so an agent
  cannot approve its own commands.
- Resumable chunked uploads, an interactive shell over the console relay,
  `session probe` (the tools in the guest image), and admin-only credential
  grants that FluxVM's egress proxy adds to requests (the guest never sees the
  secret value).
- On Mac guests: `session screenshot` and `session input` (type, keys, clicks,
  drag, scroll), the MCP `session_screenshot` tool returning an image, and a
  Screen panel in the dashboard. `spec.engine: agent` refuses to fall back to
  SSH. Forks report how many files were cloned and how many had to be copied.
- `kaironctl session`, `session_*` MCP tools (typed text is kept out of the MCP
  audit log), Python and TypeScript SDKs and an Agent sessions page.

Exec, shell, screen and input need an administrator, or an operator when
`ui.auth.sandboxOperatorExec` is on. Needs FluxVM 0.4.8 on a Mac node; nothing
here has run on a real Mac yet. See `docs/guides/agent-sessions.md`.

## Added: agent sandboxes (experimental)

`spec.lifecycle` on a Machine: `idleTimeoutSeconds` with an `idleAction`
(Pause, Hibernate, Halt, Stop or Delete), `maxLifetimeSeconds` and
`wakeOnConnect`, which resumes a suspended Machine on console, exec,
port-forward and file requests. `MachinePool.spec.warmPowerState: Paused` keeps
warm members in memory without CPU. `MachineClaim.status.usage` records active
and suspended seconds and vCPU/GiB-memory seconds. Python and TypeScript
`Sandbox` classes. See `docs/guides/agent-sandboxes.md`.

## Added: virtctl parity in kaironctl

`kaironctl` now covers virtctl's verbs: `console` (Ctrl+] detach, `--log`),
`vnc` (macOS Screen Sharing, `--proxy-only`, `vnc screenshot`), `restart`,
`soft-reboot`, `stop --grace-period/--force`, `export` and `memory-dump`,
`guest osinfo|fslist|userlist`, `credentials add-ssh-key|remove-ssh-key|
set-password` (the password never goes on a command line), `expose` (a Service
whose EndpointSlice the controller keeps on the guest IP), `freeze`/`unfreeze`,
`create clone`, `guestfs` (admin only), `cdrom list|insert|eject`,
`objectgraph`, `permitted-devices`, `adm log-verbosity`, `start --paused`,
`create --dry-run -o yaml|json` for every kind, and `wait`. See the "Coming
from virtctl" table in `docs/CLI.md`.

Fixed: kairon-node's status patch never removed cleared fields, so a Stopped
Machine kept its old `runtimeID`, and `cdrom insert` was always refused.

## Added: hibernate (experimental)

`spec.powerState: Hibernated` saves guest memory to disk through FluxVM and
frees the node's capacity and quota. Resuming (`Running`) picks the same node,
or another node with matching CPU and QEMU facts when the root disk is on Atlas
RBD. The `kairon.zyvor.dev/discard-hibernation=true` annotation drops the state
and boots from disk. `kaironctl hibernate` and dashboard Hibernate/Resume.
Cross-node resume has not run on real hardware. See
`docs/guides/machine-hibernate.md`.

## Added: virtual networks (experimental)

`VirtualNetwork` (short name `vnet`): an overlay subnet with controller IPAM,
sticky cluster-wide VNIs, floating IPs and optional egress SNAT. Machines attach
with `spec.network.virtualNetwork`. kairon-node syncs each network to FluxVM,
and an announce-only BGP speaker (`--bgp-peers`) advertises floating IPs as /32
routes. See `docs/guides/virtual-networks.md`.

## Added: elastic memory (experimental)

`spec.resources.elasticMemory{min}` lets kairon-node inflate a QEMU guest's
balloon down to `min` under host memory pressure and deflate it when pressure
clears. A node annotated `kairon.zyvor.dev/memory-overcommit-ratio` (1–4)
admits Machines by guaranteed memory. When reclaim runs out, the node gets
`KaironMemoryPressure=True` and stops taking new Machines; opt-in
`--memory-pressure-evacuate` migrates the lowest-priority Machine away.

Behaviour change: `--memory-reclaim` is on by default, so a node whose FluxVM
reports balloon support can get `KaironMemoryPressure` from host pressure alone,
even with no elastic Machines. Set `node.memoryReclaim.enabled=false` to keep
the old behaviour. See `docs/guides/machine-elastic-memory.md`.

## Added: topology-aware placement (experimental)

`NodeTopology` (cluster-scoped) mirrors each node's NUMA, CPU, GPU, NIC and
NVMe graph. Machines ask for `spec.topology` (NUMA policy, guest NUMA shape,
hugepages) and `spec.devices` with locality; the scheduler filters and scores on
it, and the allocation is bound with the node. QEMU only. See
`docs/guides/machine-topology.md`.

## Added: incremental S3 backups (experimental)

`MachineBackup` can write to S3 as full, incremental (changed-block tracking) or
synthetic-full backups, with compression, encryption and Object Lock.
`MachineBackupPolicy` schedules them with GFS retention and consolidation.
Nodes need the `kairon.zyvor.dev/cbt=true` label, and the Machine must boot from
an image. `kaironctl backup chain`, `kaironctl backuppolicy` and a dashboard
Backup policies page. See `docs/guides/machine-backup-incremental.md`.

## Added: adaptive live migration (experimental)

`MigrationPolicy.strategy: adaptive` runs pre-copy, then auto-converge, then
relaxes the downtime target, then switches to post-copy, within
`maxDowntimeMs` and a per-GiB completion deadline, with optional compression and
adaptive bandwidth. Once post-copy starts, a failure goes to `NeedsRecovery`
instead of resuming the source, and cancel is refused. `kaironctl migrate
--strategy adaptive`, progress in `describe` and the dashboard. Upgrade the
source and destination nodes together: the peer `prepare` call rejects unknown
fields. Also fixes the receiver, finish and network-restore bugs that kept the
live-migration lab matrix from passing. See `docs/guides/migration-policies.md`.

## Added: dashboard live view

The dashboard updates from a server-sent event stream (`/api/v1/stream`), with
polling as the fallback. New Topology, System and Network pages; usage
sparklines, a Timeline and a placement fit list in the Machine inspector; a
"Needs attention" strip; a "Will it fit?" check on Nodes. Fork, hot-attach disk,
hot-add NIC, back up, restore and delete backups, and run snapshot schedules in
place. Needs the new kairon-ui RBAC (pods and events read; create and delete on
backups and backup restores).

## Security

- Removed an 11 MB binary that had been committed by mistake (it remains in git
  history) and ignored root build outputs.
- Bumped katex to 0.18.2 (prototype pollution, via mermaid in the website).
- Fixed a regex injection in `scripts/ghcr-set-visibility.mjs` and replaced
  `curl | python3` pipelines in scripts.

# Kairon v0.9.1

Released 2026-10-11.

A patch release: dashboard all-namespaces coverage, `kaironctl` fixes for binary/systemd installs, Machine lifecycle Events, and complete release checksums.

## Fixes and changes

- **`kaironctl doctor`** no longer reports hard failures for a controller or node agent that is not a Kubernetes Deployment/DaemonSet in the install namespace (binary/systemd installs from `scripts/deploy-remote.sh`); it warns, says the API cannot verify them, and points to `systemctl status`. `connectivity test` explains why pods were not probed.
- **Machine lifecycle Events**: `kairon-node` records a core/v1 Event on every Machine phase change (`PhaseRunning`, `PhaseStopped`, ... ; `Warning` for `Failed`), so `kaironctl events -n <namespace>` and `kubectl get events` show them. `kaironctl events` now says where Machine events live when the default namespace is empty.
- `kaironctl network observe`/`drops` error names an example `KAIRON_UI_URL` and `KAIRON_UI_TOKEN`.
- Release: `SHA256SUMS` now covers every attached asset (CLI binaries, Krew archives and manifest, Helm chart tgz), not only the four Linux CLI binaries; verify with `sha256sum -c --ignore-missing SHA256SUMS`.
- Dashboard: the all-namespaces view (nav selector **All namespaces**) now also lists Migrations and Snapshots, with a Namespace column; `GET /api/v1/migrations` and `/api/v1/snapshots` accept `?namespace=_all` with the same per-namespace authorization as Machines.
- Dashboard: list pages treat a `null` list from the API as empty instead of crashing.
- Docs: dashboard screenshots, interaction clips and animated architecture diagrams in the README and on the GitHub Pages site (gallery); reproducible from `docs/ux`.

# Kairon v0.9.0

Released 2026-10-11.

## Upgrade notes

- **Fresh Helm installs of the dashboard now seed `admin` / `Admin@321`** (`ui.auth.wellKnownDefault: true`) instead of a random password, and the sign-in page shows that hint. Existing installs keep the password they have; `values-production.yaml` sets it to `false`; an explicit `ui.auth.defaultAdminPassword` still wins. Set `ui.auth.wellKnownDefault=false` for a random password anywhere the dashboard is reachable by untrusted users.

- **`kaironctl upgrade` now keeps the previous release's values.** Before, an upgrade that did not restate `--set`/`-f` silently reset every override to chart defaults. It now applies Helm's reset-then-reuse (new chart defaults, then your previous overrides, then this call's flags). Pass `--reset-values` for the old behaviour.
- **`kaironctl status` exits non-zero while the control plane is not ready.** Scripts that relied on a zero exit should add `--wait` or ignore the code.

## Fixed

- The dashboard only ever showed (and acted on) namespace `default`: it never sent the `namespace` parameter the API scopes lists by, and hard-coded `default` in actions. It now has a Namespace selector in the account menu and uses the selected namespace for lists, creates, power/delete/scale actions, consoles, logs and the usage CSV.

## Added

- Dashboard: the active namespace is a visible selector in the nav bar (instead of hidden in the account menu); Stop and Halt ask for confirmation, and power actions show a result toast; the sign-in fields are stacked.
- Dashboard: "All (Machines)" in the nav namespace selector lists Machines from every namespace you may use (`GET /api/v1/machines?namespace=_all`, filtered per namespace when namespace scoping is on).
- Dashboard empty lists say which namespace they are scoped to and the first command to run (for example `kaironctl create machineset ...`, or how to label a node on the Nodes page).
- Dashboard: signing in with the well-known lab password (`Admin@321`) shows a banner linking to Account until it is changed; `POST /api/v1/auth/login` adds `defaultPassword: true` in that case.
- Dashboard Machines table: row checkboxes with bulk Start/Stop (one confirmation for a batch; per-Machine requests, failures reported by name and kept selected).
- Dashboard tables: a filter box (every column, all words must match, with an "N of M" count) appears on lists longer than five rows; the CSV export follows the filter.
- Dashboard sign-in: on screens 1000px and wider the credentials card sits beside the hero, so signing in no longer needs a scroll.
- Dashboard sign-in is one username and password form (no separate "API token" screen; the legacy shared token works as the password) and the nav uses the Zyvor Z logomark.

- Global `--kubeconfig` and `--context` for every `kaironctl` command (kubeconfig auth including client certificates and exec plugins); previously only `install`/`upgrade` read a kubeconfig and the other commands needed `KAIRON_KUBE_URL` or an in-cluster service account.
- `kaironctl connectivity test --machine --image PATH`: opt-in end-to-end Machine lifecycle check (create, wait for Running, delete).
- `kaironctl ui`: open the dashboard through the API server (loopback proxy confined to the kairon-ui Service); `kaironctl network observe`: drops ranked by reason, policy or Machine across Machines.
- `-o json|yaml` on `get`, `describe` and `top` (`-o name` on `get`); `kaironctl upgrade --check`; dynamic shell completion of resource kinds and object names.
- `kaironctl doctor` (health checks with hints, `--pre-install`), `connectivity test`, `logs`, `events` and `sysdump` (redacted support bundle). See `docs/CLI.md`.
- `kaironctl config view|get|set|unset`, `history` and `rollback` for the installed Helm release.
- `kaironctl version --server` (release, chart, controller/node/UI images) and `kaironctl status -o json|yaml` with a release row.
- `kaironctl install|upgrade --profile production` and `--chart oci://ghcr.io/zyvorai/charts/kairon --version X`.

# Kairon v0.8.0

Released 2026-10-11.

## Upgrade notes

- **API version `kairon.zyvor.dev/v1` is now the storage version.** `v1beta1` and `v1alpha1` are still served (identical schema, no conversion webhook) but deprecated: the API server prints a warning. Apply the CRDs before the new binaries (`deploy-remote --apply-crds`); clients, charts and examples now use `v1`. See `docs/guides/crd-versioning.md`.
- **`kairon-ui` default port is now `:18082`** (was `:8082`). Change it with `--ui-port`, `KAIRON_UI_LISTEN` or the chart's `ui.service.port`.
- `deploy/rbac.yaml` is now generated from the Helm chart; `deploy-remote --apply-rbac` applies it. The `kairon-ui` role gains read access for MachinePools, MachineClaims and MachineBackups.

## Added

- Dashboard redesign: grouped navigation, command palette, light-first theme, new sign-in page. New Storage (read-only Atlas via an allowlisted `/api/v1/atlas` proxy, `ui.atlas.*`), Pools & claims, Backups and Images pages. See `docs/guides/kairon-ui-dashboard.md`.
- Machine operations (network capture, guest `agent-exec`, file get/put, freeze/thaw, VM snapshots), node tools, usage CSV and agent tools in the dashboard, all over existing routes.
- `GET /api/v1/machinepools`, `/machineclaims`, `/machinebackups`, `/machinebackuprestores`.
- `scripts/deploy-remote.sh --ui-admin-password` / `--reseed-ui-auth` and chart `ui.auth.defaultAdminPassword` for a lab admin login. See `SECURITY.md` before exposing it.

## Fixed

- FluxVM client treats HTTP 400 "VM not found" on DELETE as already deleted.

# Kairon v0.7.2

Released 2026-10-09. Same features as v0.7.1.

## Security

- `golang.org/x/net` v0.59.0 → v0.60.0, fixing the HTTP/2 advisories GO-2026-6610 through GO-2026-6617. They are reachable from the FluxVM client, the Kubernetes client and the CSI gRPC server, so the v0.7.1 controller, node and CSI images carry them; use v0.7.2.

## Build and CI

- golangci-lint v2.14 (v2.13 cannot load Go 1.27.2 export data). The release workflow now attaches the Krew archives (`kairon_{darwin,linux}_{amd64,arm64}.tar.gz`) and a checksummed `kairon.yaml`; Krew URIs use the lowercase asset names the packaging script produces.

# Kairon v0.7.1

Released 2026-10-09. Same features as v0.7.0, rebuilt on Go 1.27.2.

## Security

- Built with Go 1.27.2, fixing CVE-2026-78667 (`net/http`) and CVE-2026-97031 (`crypto/tls`) in the standard library. The v0.7.0 tag's image scan failed on these, so no v0.7.0 images or release assets were published; use v0.7.1.

# Kairon v0.7.0

Released 2026-10-09.

## Upgrade notes

- **FluxVM native eBPF default.** Current FluxVM treats an omitted `[sandbox.dataplane]` table as `mode = "ebpf"`, `required = true`. Machines with an empty `dataplaneMode` follow the host setting, so `mode: tap` and `mode: macvtap` Machines fail to create or start on a node without the BPF objects. Before upgrading FluxVM, run its `scripts/network-fabric-preflight.sh --require-bpf` on each node, or pin `mode = "legacy"` in `/etc/fluxvm.toml`. See `docs/ebpf-edge.md`.

## Added

- **Native macOS node.** `kairon-node` registers an Apple silicon Mac as a Kubernetes Node (no kubelet needed: labels, allocatable unified memory, Ready heartbeat, a `kairon.zyvor.dev/vm-only` taint) and runs Machines with `runtime.backend: vz` through FluxVM's Apple Virtualization.framework backend. The Machine CRD enum gains `vz`; `internal/fluxvm/apple.go` rejects Linux-only features with a specific message; macOS path defaults and `vz` as the default backend on darwin. Verified on an Apple M4: build, vet and all tests on darwin, and `scripts/macos-e2e.sh` (Node Ready → Machine scheduled → Debian 13 booted by FluxVM → guest address in status → SSH → delete). See `docs/macos.md`. Not verified: macOS guests, migration, CSI, multi-Mac clusters.

- **Docs: Kairon on Macs.** `docs/macos-cluster.md` (Mac mini to Mac Studio cluster, placement by unified memory, the Velora/FluxVM stack, verified and not verified), `examples/macos-fleet.yaml`, README cards and a Mac section on the website home page.

- **Developer ecosystem kit.** Dependency-free Python/TypeScript SDKs for namespaced core/fleet CRDs and existing UI guest operations; digest-pinned recipe rendering, disposable VM GitHub Actions, an opt-in orphan sweeper, Terraform composition, partner metadata and single-VM lifecycle qualification. Existing authorization and controller/runtime paths are unchanged. See `ecosystem/README.md`.

- **Eject install media.** Removing an entry from `spec.cdroms` on an existing Machine now ejects that CD-ROM's medium through FluxVM (live when running), so an installed VM can live-migrate. The admission webhook allows only removals after creation. Needs FluxVM with the cdrom eject route (fluxvm PR #149). See `docs/guides/machine-install-media.md`.
- Experimental opt-in fleet automation: verified Redfish fencing, balancing, autoscaling, backup/recovery/import plans, immutable template claims, bridge-backed IPAM, usage CSV, trusted Kubernetes-identity action approvals and a Fleet dashboard. Scoped UI authorization now denies unnamed sessions and filters overview/evacuation access. See `docs/guides/enterprise-fleet.md` for feature boundaries and setup.

- **VM edge, enforced by FluxVM.** `spec.network.antiSpoof`, `learnIP` and `qos`, and a selecting MachineNetworkPolicy's `allowSNI`, `allowDNS` and `maxIngress*`, are posted to FluxVM as a per-Machine edge and enforced in its TC program (FluxVM dataplane schema 12): anti-spoof drops (`spoof_ip`, `spoof_mac`), DNS and TLS SNI allow lists (`dns_deny`, `sni_deny`), egress and ingress rate limits (`rate_limit`), guest-IP learning from ARP/ND/DHCP (`status.network.edge.guestIPSource`), attributed drops (`kaironctl network drops`), and live-migration conntrack export/restore with an identity check (`status.network.edge.conntrackRestored`, `blackholeWindowMs`). FluxVM persists the edge across its own restarts. See `docs/ebpf-edge.md`.
- **Policy-only VM edge.** A `mode: tap` Machine selected by a MachineNetworkPolicy with `allowSNI`, `allowDNS` or `maxIngress*` now gets the edge even without Machine edge fields (previously `dataplaneMode: cilium` alone left those policy fields unenforced). Uses the policy list the network reconcile already fetches; no extra API calls.
- **VM-edge Prometheus metrics.** kairon-node registers and feeds `kairon_net_drops_total{namespace,machine,reason,policy}` from FluxVM's attributed drops, and `kairon_net_conntrack_restored_total` / `kairon_net_migration_blackhole_ms` from migration restores.
- **Packet capture download.** `kaironctl network capture MACHINE --output FILE` waits for FluxVM's tcpdump capture and writes the pcap; `kaironctl network captures MACHINE` lists sessions. New kairon-ui routes `GET /api/v1/machines/{ns}/{name}/network-capture[/{token}]` relay through kairon-node to FluxVM (needs FluxVM with capture support and `tcpdump` on the node).

- **MCP server for AI agents.** `kaironctl mcp serve` speaks the Model Context Protocol over stdio, so Hermes Agent and other MCP clients can list and inspect Machines, network policies and VM-edge data (effective policy, stats, flows, drops, captures). `--allow-write` adds `set_power_state`, `create_snapshot` and `network_capture`; without it those tools are neither listed nor callable. No new dependencies. See `docs/guides/hermes-mcp.md` and `.hermes/config.example.yaml`.

- **Tenant fence.** `spec.tenant` plus `kairon.zyvor.dev/tenant-fence=true` makes the controller own `NetworkSecurityGroup/tenant-fence-<tenant>`, denying other tenants' observed guest addresses (`/32`, `/128`) in the same namespace; kairon-node merges the deny list into the policy it posts without replacing user policies. Admission rejects a malformed, renamed or cleared tenant. Not a VRF. The controller now needs `create`/`delete` on `networksecuritygroups`: re-apply `deploy/rbac.yaml` on upgrade. See `docs/guides/tenant-fence.md`.
- **Preemption by Halt.** A pending `kairon.zyvor.dev/preempt=true` Machine that cannot be placed halts one same-namespace, strictly lower-priority Machine annotated `kairon.zyvor.dev/preemption-policy=Halt` per tick, honoring MachineDisruptionBudgets and in-flight migrations, and resumes it when the preemptor is gone. `Pause` is rejected as a policy. See `docs/guides/preemption.md`.
- **Hotplug survives stop/start.** The next FluxVM create uses max(`spec.resources`, `status.applied*`), clamped to `maxCpu`/`maxMemory`. `kairon.zyvor.dev/hotplug-persist=true` also writes the realized size back into spec (raise only). A Halted resume boots at FluxVM's kept create-time size, so kairon-node hotplugs back to max(spec, the pre-halt applied size) right after the start; if that fails, status reports the boot size.
- **Discovered pinnable CPUs.** kairon-node can publish `kairon.zyvor.dev/pinnable-cpus` as online CPUs minus `--reserved-cpus` minus kubelet's exclusive pod CPUs, marked `pinnable-cpus-source=discovered`. Off until `--reserved-cpus` (`KAIRON_RESERVED_CPUS`) is set; `--cpu-manager-state` (`KAIRON_CPU_MANAGER_STATE`) picks the state file. Any unreadable or unparseable input refuses and clears only a discovered label; an operator label is never overwritten.

- **Pool claims carry the template.** A `createMachine: true` claim now builds the Machine from the pool's full template: resources and hotplug headroom, kernel, cloud-init (including static network), NUMA/cpuset/hugepages, secure boot/TPM, guest agents, TTL and user-mode port forwards, pinned to the claimed VM's node. VFIO devices, a non-user network, shared folders, data disks and storage overrides are not carried; the claim response lists them in `machineWarnings`.
- **Snapshot schedules at a time of day.** `MachineSnapshotSchedule` takes `spec.dailyAt: "HH:MM"` (UTC) instead of `intervalSeconds` (exactly one is required, enforced by CEL), `jitterSeconds` (a stable per-schedule offset so many schedules don't fire together) and `maxAgeSeconds` (prune schedule-created snapshots older than this, always keeping the newest). `kaironctl create|edit snapshotschedule --daily-at --jitter-seconds --max-age-seconds`; `get` shows `daily@HH:MM`. Re-apply the CRDs on upgrade; they also add the missing `status.lastHandledTriggerTime` field, which the API server was pruning.
- **CPU-pinning discovery is wired into deployment.** `deploy-remote.sh --reserved-cpus=LIST` (or `--cpu-pinning`/`--no-cpu-pinning`) sets `KAIRON_RESERVED_CPUS` and installs `kairon-cpustate.path`/`.service`, which copy kubelet's root-only `cpu_manager_state` to `/var/lib/kairon-node/cpu_manager_state` (`root:kairon 0640`) whenever it changes. Helm `node.cpuPinning.enabled` (with required `reservedCPUs`) adds a root `cpu-state-copier` sidecar that copies the file into a shared emptyDir. kairon-node logs at Info when discovery is off.
- **Human approval for destructive MCP tools.** `delete_machine`, `fork_machine` and `machine_backup` restore/delete are refused with an approval ID until an operator runs `kaironctl approve KIND/NS/NAME ID [--ttl 10m]`, which writes a single-use, expiring `kairon.zyvor.dev/mcp-approval` annotation; the agent's identical retry consumes it atomically. The ID binds the tool, its arguments and the MCP principal. Refusals and approvals (`approved:<who>`) go to the audit log. See `docs/guides/hermes-mcp.md`.
- **Opt-in stale evacuation.** `kairon-controller --stale-evacuation` (Helm `controller.staleEvacuation.enabled`) fences Machines annotated `kairon.zyvor.dev/evacuate=true` off a node attested dead with `kaironctl node fence NODE --reason ...` (`kairon.zyvor.dev/node-fenced`), once the node is NotReady or its kairon-node liveness Lease is stale. A fresh Lease, a Lease read error, an unfinished migration or an exhausted MachineDisruptionBudget refuses; `--stale-evacuation-max-per-tick` (default 10) caps each tick. It never migrates: the Machine is handed back to the scheduler, as `kaironctl fence` does. See `docs/guides/machine-fencing.md`.

## Changed

- **`kaironctl mcp serve --require-approval` defaults to true.** Agents that previously called `delete_machine`, `fork_machine` or `machine_backup` restore/delete under `--allow-write` now get an approval ID back first. Pass `--require-approval=false` to keep the old behaviour.
- **Fencing drops the `runtime-cleanup` finalizer.** `kaironctl fence` (and stale evacuation) now remove `kairon.zyvor.dev/runtime-cleanup` along with `spec.nodeName`; only the dead node's kairon-node could remove it, so deleting a fenced Machine before it was placed again used to hang. The next node adds it back.
- **Netns Machines no longer need `spec.network.mac`.** One is generated (`52:54:00:` plus an FNV-1a hash of namespace/name), stable across restarts and migrations.
- **kairon-controller health port is `:32301`, not `:8080`.** Changed in the binary default, systemd unit, `deploy/controller.yaml`, Helm `controller.healthPort` and `deploy-remote.sh`. Update probes or scrape configs that hard-code `:8080`.
- **`pinnable-cpus` label value joins entries with `_`** (`2-3_6-11`). A comma is illegal in a label value, so the old documented `2,3,4-8` form was rejected by the API server. Parsing accepts both; values over 63 characters are refused. `kaironctl`'s agent-plane projection emits the same form.
- **`maxMemory` at or below the boot memory is not sent to FluxVM**, which then uses its default headroom. QEMU refuses `maxmem` equal to the boot size when DIMM slots are configured.

## Fixed

- **A Machine hotplugged to `maxMemory` then restarted never booted** (QEMU: `maximum memory size ... is equal to the initial memory size`). Fixed by the `maxMemory` change above.
- **`deploy-remote.sh` treated a port held by the kairon service it was about to restart as busy**, so a redeploy moved ports to random values, or failed with `--node-port=N is already in use` after installing binaries but before restarting services. A port held by the same kairon binary now counts as free.
- **`examples/tenant-fence.yaml`, `preemption.yaml` and `hotplug-persist.yaml` used a string `spec.image.source`**, which the Machine CRD rejects; they now use `spec.image.path`.
- **`spec.tenant` descriptions** in the CRD and `kaironctl describe` no longer claim the field is never read.

## Build and CI

- Ecosystem test requirements are hash-pinned; website `tinypool` and `postcss-selector-parser` overrides patch Dependabot alerts; the MCP end-to-end test asserts the read-only/write split instead of pinning the full tool list; `anchore/sbom-action` bumped.

## Docs

- `docs/ebpf-edge.md` rewritten as the full VM-edge reference: example, fields, name matching, reconcile, status, drop reasons, migration, troubleshooting and limits.
- Machine networking and network-policy guides, CLI reference and compatibility matrix updated for the VM edge. Netns Machines get a generated MAC when `spec.network.mac` is omitted.
- Hotplug and halt guides: Halted resume restores the hotplugged size. Warm-pool (sandboxes), snapshot-schedule, CPU-pinning ("Turning on discovery"), Hermes MCP, AI agents, fencing and CLI docs cover the features above.
- New guides `docs/guides/tenant-fence.md` and `docs/guides/preemption.md`; hotplug, halt, placement, CPU-pinning, quotas, getting-started, `STATUS.md` and `WHAT_SHIPS.md` updated for the features above and the new controller port.

# Kairon v0.6.0

Production Foundations: the control plane stops hammering etcd and listing the whole cluster every few seconds, schedules against real node capacity, ships a hardened Helm profile, and publishes signed release artifacts with expanded GitHub CI.

## Added

- **Status write suppression**: shared Condition helpers preserve `LastTransitionTime` unless Status/Reason/Message change; `observedGeneration` on meaningful writes; volatile `ResourceUsage` alone does not force an etcd patch (live samples go to Prometheus `kairon_machine_resource_usage`).
- **Node-scoped reconcile**: `kairon.zyvor.dev/assigned-node` / `migration-source-node` labels, labelSelector list/watch in `internal/kube`, and a periodic safety resync (default `5m`) instead of a global list every few seconds.
- **Capacity-aware scheduling**: hard filters on node `status.allocatable` CPU/memory (and hugepages when requested), remaining-capacity scoring, in-tick reservations, and `Scheduled=False` Conditions with structured reasons when nothing fits.
- **Production Helm profile**: `charts/kairon/values-production.yaml` enables webhook, namespace-scoped UI auth, network default-deny, and migration dataplane TLS; image tags default to `.Chart.AppVersion`.
- **Release artifacts**: tag-triggered workflow publishes CLI binaries + `SHA256SUMS`, OCI Helm chart, cosign-signed images, and SBOM attestations; dry-run covered in CI.
- **Hardware migration matrix scaffolding**: `scripts/hardware-migration-matrix.sh`, `.github/workflows/hardware-migration.yml`, and `docs/COMPATIBILITY.md` (lab evidence still required before claiming production live migration).
- **Expanded GitHub CI**: `ci-extra` (boundary/license/shellcheck/kubeconform/Helm matrix/krew), `kind-smoke`, CodeQL, dependency-review, Scorecard, and stdlib-forbidden-deps gate for controller/node.

## Changed

- Default `kairon-node` safety resync interval is `5m` (was a few seconds when every tick listed the whole cluster).
- RBAC coverage checker understands thin `List*WithSelector` wrappers and `Watch*` methods.

## Docs

- Evaluation vs production install path in `docs/getting-started.md`.
- Compatibility matrix template in `docs/COMPATIBILITY.md`.

# Kairon v0.5.0

A batch of fixes from a code-level production-readiness audit -- each backed by a specific file:line finding, not a guess -- plus real day-2 VM operations (cloud-init, SSH forwards, a graphical VNC console) and a real per-operator login for `kairon-ui`. Since then, a broad KubeVirt-parity push (`MachineSet`, instance types, NUMA/hugepages, Windows guests, `MigrationPolicy`) and a full route-by-route audit of FluxVM's own API surface -- both guest-exec channels, guest file access, live resource limits/usage, pause/resume/halt, VM-state snapshot/restore, Machine logs, sandboxes/templates/an HTTP proxy relay, warm pools, the image catalog, an egress check, and runtime/network diagnostics -- closed most of the gaps this project had against KubeVirt one route at a time, each verified against FluxVM's own Rust source rather than assumed. Most recently: dashboard/CLI parity for the last list-only CRDs, a new `MachineSnapshotSchedule` CRD for periodic automated snapshots, `kaironctl top`, four real resource-leak fixes (culminating in `MachineSet` deletion finally cascading to its owned Machines), and a hardening pass aimed specifically at untrusted multi-tenant traffic (opt-in namespace-scoped `kairon-ui` authorization, opt-in network default-deny, quota-block visibility without the admission webhook, and closing the honesty gap around `spec.tenant`'s non-enforcement). See the "Production gaps" section of README.md for what's still open.

## Added

- **`kairon-ui` dashboard page for the real Kubernetes `Node`**: Node taints started actually gating scheduling, and `kaironctl get`/`describe node` then gave an operator a CLI way to see them, but the dashboard's `GET /api/v1/nodes` (added earlier only to back the Overview tile's plain node count) still had no page rendering the list itself -- an operator working only from the browser had no way to see which nodes exist, whether each is `Ready`, or what it's tainted with. The new **Nodes** page (`web/src/pages/Nodes.tsx`) shows exactly the columns `kaironctl get nodes` already prints -- name, `Ready` condition, `spec.unschedulable`, a `key[=value]:Effect` taint summary, and addresses -- reusing a from-scratch TypeScript reimplementation of kaironctl's own `nodeReadyStatus`/`nodeTaintsSummary` helpers (`web/src/lib/phase.ts`) so both surfaces render the identical answer. Read-only, matching `kaironctl`'s own node support exactly: no create/edit/delete action, since a real cluster Node's lifecycle stays `kubectl`'s job either way. No new REST route and no new RBAC needed -- both already existed for the Overview tile. See `docs/guides/machine-placement.md`'s "Taints and tolerations" section.
- **`kaironctl`/`kairon-ui` support for `MachineNetworkPolicy`/`NetworkSecurityGroup`**: these two CRDs drive FluxVM's real eBPF/TC network enforcement (see `docs/guides/network-policy.md`) but, unlike every other kind in this project, had zero human-facing tooling beyond raw `kubectl` -- no `kaironctl get`/`describe`/`delete`, and no dashboard/REST route (the existing network-observability endpoints only ever show a Machine's *effective*, already-merged policy, not the policy objects that produced it). `kaironctl get networkpolicies`/`securitygroups` (aliases `networkpolicy`/`machinenetworkpolicies`, `securitygroup`/`networksecuritygroups`), `describe`, and `delete` now work like every other kind. `GET /api/v1/network-policies`/`security-groups` back two new list-only dashboard pages (**Network policies**, **Security groups**). List-only in both places, matching four of the five previously-added policy-CRD dashboard pages -- `kaironctl`/`kubectl` remain how these get created or edited.
- **Fixed a real gap in `kairon-ui`'s own RBAC**: its `ClusterRole` never actually granted `get`/`list`/`watch` on `MachineQuota`/`MachineDisruptionBudget`/`MachineInstanceType`/`MigrationPolicy`, nor the extra `delete` (MachineSet) / `patch` (MachineSnapshotSchedule suspend/resume) verbs those two routes' mutations need -- every one of those already-shipped dashboard/REST routes has 403'd against a real Kubernetes apiserver since the day it shipped. Every `internal/uiapi` test runs against a fake `httptest.Server` double that never enforces RBAC, so nothing caught it until this pass. `charts/kairon/templates/all.yaml`'s `kairon-ui` `ClusterRole` now grants exactly the verbs each route needs.
- **Generic third-party CSI client, first cut** (`node.thirdPartyCSIDrivers`): `kairon-node` gained a second CSI-client path alongside its own iSCSI driver, dialing an operator-configured allowlist of `driverName=/socket/path` entries rather than reimplementing kubelet's own `plugins_registry/` registration listener. Scoped to `attachRequired: false`, no-secret drivers (Ceph-CSI/RBD is the conceptually-validated reference case; `Secrets` is always sent empty, the same RBAC-avoidance tradeoff Kairon's own driver already made) -- cloud block-storage drivers requiring a controller-side attach step (EBS-CSI, PD-CSI, Azure Disk CSI) don't work here. New `status.volumeDriver` field records which driver staged a Machine's volume. See `docs/guides/machine-storage-thirdparty-csi.md`.
- **Real CPU pinning, first cut** (`spec.resources.cpuPinning`, qemu-only): a real scheduler capacity model on top of FluxVM's existing `cgroup v2 cpuset.cpus` write. A new operator-asserted `kairon.zyvor.dev/pinnable-cpus` node label is the fail-closed source of truth for which host cores are safe to exclusively hand out; node assignment and the allocated core set are patched to the Machine atomically, in one call. Deliberately does not read kubelet's own internal CPU Manager state file to auto-avoid cores already claimed by real Kubernetes Pods -- a known, fragile, unsupported community pattern; the operator-asserted label carries that responsibility instead. See `docs/guides/machine-cpu-pinning.md`.
- **SR-IOV NIC passthrough** by reusing the existing GPU/VFIO DRA mechanism: an SR-IOV Virtual Function, once bound to `vfio-pci` on the host, passes through via the exact same allowlisted-BDF path GPU passthrough already uses, with zero new allocation code -- Multus doesn't apply here at all, since a Machine has no Pod for it to attach to. Also fixes `status.guestIP` potentially getting clobbered by a passthrough NIC's own DHCP lease: `BestGuestIPWithPrimary` now prefers the interface matching FluxVM's own known primary-NIC MAC when one is known. See `docs/guides/machine-sriov.md`.
- **CRD conversion webhook scaffold, first cut**: this project's own production-readiness review flagged that the first `v1beta1` bump would need conversion webhook machinery "built from scratch, with no prior art in the repo" -- this closes that specific gap without actually cutting a live second version. New `internal/conversion` hand-rolls the `apiextensions.k8s.io/v1` `ConversionReview` wire format (the same deliberate, documented exception `internal/admission` already makes for `AdmissionReview`, for the same reason: no `client-go`/`k8s.io/api` dependency for one small, stable JSON schema). `kairon-controller`'s existing webhook server (`webhook.enabled`) now also exposes `POST /convert/machinequotas` on the exact same TLS listener, certificate, and `Service` the validating admission webhook already uses -- no new listener, no new certificate to provision, no new trust boundary. It's backed by a real worked example, not a stub: `ConvertMachineQuota` converts a `MachineQuota` between today's `v1alpha1` and a hypothetical `v1beta1`, renaming `spec.maxTotalCpu`/`maxTotalMemory` and the matching `status` fields to `spec.maxCpu`/`maxMemory` (dropping the redundant "Total" qualifier) while leaving `maxMachines`/`usedMachines` untouched -- a plausible real API cleanup, not an artificial rename invented only to exercise the machinery. Proven with real tests: unit tests covering same-version identity, a full round trip, rejecting an unsupported version pair, and confirming the converter never mutates its input; plus `TestWebhookHandlerConvertMachineQuotaEndToEnd`, which drives the route through the real HTTP `ConversionReview` envelope end to end, not just the converter function in isolation. No CRD manifest actually registers `v1beta1` or a `spec.conversion` block yet -- this deliberately stays infrastructure-only rather than taking on the risk and churn of a live version bump nobody's asked for. `docs/guides/crd-versioning.md` is the blueprint for what a real cut still requires, including naming (not yet solving) one concrete remaining gap this scaffold surfaced: `charts/kairon/crds/*.yaml` lives in Helm's special `crds/` directory, which Helm never templates and never updates on `helm upgrade` -- wiring a live `webhook.caBundle` value into a real CRD's `spec.conversion` needs a deliberate follow-up choice (move that CRD's management into `templates/`, or apply the conversion block via a separate patch step) that this change intentionally leaves open rather than guessing at. See SECURITY.md's "CRD conversion webhook" section.
- **Per-Machine VNC console authorization, opt-in**: the VNC console used to be all-or-nothing -- any authenticated operator who could see a Machine could open its console. A new `kairon.zyvor.dev/console-allowed-users` annotation (comma-separated operator usernames) closes that: unset (the default) is unchanged, but set, `handleConsoleTicket` (`internal/uiapi/console.go`) denies ticket issuance with a `403` to anyone not listed. An admin account (`ui.auth.users[].admin`) always bypasses the allowlist, the same elevated-privilege tier that already lets an admin reset another operator's password -- break-glass access an allowlist author didn't have to anticipate. A caller with no real per-operator identity -- the legacy shared `ui.token`, or fully unauthenticated dev mode -- is denied outright whenever a Machine sets this annotation, since there's no identity to check against an allowlist: fail closed rather than silently allow (confirmed via direct code reading that `setContextUsername` is genuinely never called on either of those paths). Bundled with a real, previously-latent fix: console tickets are now bound to the one Machine they were issued for (`consoleTicketState`/`sharedTicketEntry` gained `namespace`/`name`, checked in `handleConsole` before ever dialing anything) -- without this, a ticket for a Machine the caller IS authorized to view could have been replayed against one they aren't, within the ticket's 30s TTL, which is what would have made the new per-Machine check meaningless. Verified against the real cluster: a real authenticated operator got a `403` when excluded from a Machine's allowlist, a `200` with a usable ticket once added, and a ticket minted for one Machine was rejected with `401` when presented against a different Machine's console URL -- using a throwaway `kairon-ui` instance with its own freshly-minted, narrowly-scoped Kubernetes credentials rather than touching the real deployment's stored secrets. See SECURITY.md's "VNC console" section.
- **`kairon-ui` per-address rate limiting**: every route (`-rate-limit-rps`/`-rate-limit-burst`, default 20 req/s sustained with bursts to 40, on by default) now bounds request volume per remote address, closing a real gap -- previously only repeated *failed logins against one username* were throttled at all; nothing bounded request volume against any other route, including an already-authenticated client hammering an unrelated one, or unauthenticated traffic against `/api/v1/auth/login`/`/api/v1/auth/config` themselves. New `internal/ratelimit`: a small, hand-rolled per-key token-bucket limiter, stdlib-only (no third exception to Go-stdlib-only needed for what a basic token bucket takes well under a hundred lines to get right). Applied outermost in `internal/uiapi.Server.Handler`, ahead of routing, so it also covers `/healthz`/`/readyz`/`/metrics`. `-rate-limit-rps=0` disables it. Deliberately scoped to `kairon-ui` only: the admission webhook and inter-component RPCs (migration control-plane mTLS, the console relay) are not rate-limited here -- throttling the webhook risks rejecting a legitimate bulk `kubectl apply` under `failurePolicy: Fail`'s fail-closed posture, and the RPCs are already restricted to mTLS/bearer-token-authenticated peers, not open to arbitrary traffic, so the risk/benefit is different. Keyed by `r.RemoteAddr` alone -- a real, documented limit behind a load balancer with no `X-Forwarded-For` trust configured. Verified against the real cluster: a deliberately low limit (1 req/s, burst 3) against the live `kairon-ui`, confirming real 429s with a correct `Retry-After` header after the burst, real recovery once the bucket refilled, and the expected log line -- then reverted. See SECURITY.md.
- **Real per-node live-migration data-plane TLS identity, opt-in**: the QEMU RAM/state stream (`migration.dataplaneTls`) could only ever use the same shared, cluster-wide cert every node also uses for control-plane peer RPCs -- a real weakness there specifically, since (unlike the control plane, which deliberately proves cluster membership rather than host identity) the data plane already does real per-connection hostname verification, so a shared identity defeats a check that otherwise works. New `migration.dataplaneTlsSecretName` points at an operator-supplied Secret bundling every node's own distinguishable cert (keys `<nodeName>-ca.crt`/`-tls.crt`/`-tls.key`); `scripts/gen-migration-mtls-certs.sh` now also emits a ready-to-`kubectl apply` Secret manifest in that exact shape (it already generated correct per-host certs for the bare-metal migration-test flow, just never packaged them for Helm). Each `kairon-node` pod's init container picks out only its own node's three files via the Downward API's `spec.nodeName`, and fails the pod outright -- never falling back to a shared or wrong identity -- if its own entry is missing, verified against a real cluster (a real pod correctly selected its own node's cert out of a multi-node Secret and ignored another node's; a Secret missing the scheduled node's entry produced a clear `FATAL` and the pod never started). Left unset (the default), `dataplaneTls` still falls back to staging the shared control-plane cert, exactly as before this field existed -- no existing deployment's `helm upgrade` changes behavior on its own. The control-plane cert stays deliberately shared regardless (see `internal/migration/tls.go`'s own reasoning) -- this only closes the data-plane half of the gap. See `docs/guides/machine-migration-tls.md`.
- **`topologySpreadConstraints.maxSkew` is now hard-enforced, opt-in per constraint**: `whenUnsatisfiable: DoNotSchedule` (mirroring the Kubernetes field exactly) turns a `topologySpreadConstraints` entry into a real filter -- `internal/scheduler.Choose` now drops any candidate node that would push that constraint's domain skew over `maxSkew`, on top of the scoring it already got. Omitted, or `ScheduleAnyway` (the default, and every constraint before this field existed), stays scoring-only, exactly as before -- no existing `topologySpreadConstraints` spec changes behavior. `maxSkew`'s zero value (there's no way to distinguish "unset" from "explicitly 0" through the field alone) is treated as a real "domains must stay perfectly balanced," not as silently disabling enforcement -- erring toward the stricter reading, matching this project's fail-closed posture elsewhere. The skew computation itself needed a real fix mid-implementation: an early version used one pre-placement global minimum for every candidate, which undercounts a domain that was itself the minimum (placing there raises its own count, so the true minimum-after-placement may shift to whatever was second-smallest) -- fixed to recompute the minimum per candidate domain, matching real Kubernetes' own definition, with tests that would have caught the original bug (a node forced despite a much better load score, and a case where no node can satisfy a strict constraint at all). See `docs/guides/machine-placement.md`.
- **`kaironctl evacuate --wait`**: the closest thing to an automatic node-drain Kairon has, matching `kubectl drain`'s own retry model. Plain `evacuate` always made exactly one pass -- any Machine `MachineDisruptionBudget` blocked that tick was left on the node for good, even though it might become disruptable moments later once an earlier migration from the same pass actually finished. `--wait` (`--timeout`, default 15m; `--poll-interval`, default 10s) re-runs the same pass until every Machine has actually left the node or the timeout elapses. Deliberately still an operator-invoked action, not something a background controller starts automatically the instant `node.spec.unschedulable` is set -- the same "operator attests, Kairon then follows through" shape as `kaironctl fence`/`recover`, chosen over silently migrating every Machine on a node the moment anything cordons it, for whatever reason. Closes a real, separate latent bug found while building this: nothing previously stopped `evacuate` from creating a second, conflicting `MachineMigration` for a Machine that already had a non-terminal one in flight (from a previous `evacuate` run, or created some other way) -- `evacuatePass` now skips those instead, a fix that applies to plain `evacuate` too, not just `--wait`. See `docs/guides/machine-disruption-budgets.md`.
- **`MachineDisruptionBudget` gets real `status`**: `kairon-controller` now reconciles `status.expectedMachines`/`currentHealthy`/`desiredHealthy`/`disruptionsAllowed` every tick, mirroring a real Kubernetes `PodDisruptionBudget`'s status -- previously the CRD's status subresource existed for schema consistency only, and `kubectl get mdb`/nothing showed anything but an empty `{}`. Computed from the exact same `LoadBudgetStates` logic `kaironctl evacuate` and the admission webhook already use (`internal/controller/disruption.go`), not a second implementation -- `BudgetState` now carries `total`/`healthy`/`desired` alongside its existing spend-as-you-go `allowed`, exposed via a new `Status()` accessor. Purely observational: `evacuate`/the webhook still each recompute their own allowance fresh at decision time rather than trusting this status, since it can be one reconcile interval stale. New `kaironctl get budgets`. `kairon-controller`'s ClusterRole gains a narrowly-scoped `patch` on `machinedisruptionbudgets/status` only (a separate rule from the existing read-only `machinedisruptionbudgets` rule, so this doesn't also grant patch on spec, which kairon-controller still never writes). See `docs/guides/machine-disruption-budgets.md`.
- **Observability beyond migrations (first cut)**: Prometheus metrics used to be `kairon-controller`-only and migration-lifecycle-only -- no signal at all if `kairon-controller`/`kairon-node` were unhealthy or wedged, and neither `kairon-node` nor `kairon-ui` exposed any metrics at all (`kairon-node`'s health server had a `Metrics` field that was simply never wired to anything). Every component now exposes `kairon_apiserver_request_duration_seconds` (every `internal/kube.Client` call, by method/outcome -- one instrumentation point in `Client.request` benefits all three binaries); `kairon-controller`/`kairon-node` also expose `kairon_reconcile_duration_seconds`/`kairon_reconcile_errors_total`; `kairon-controller` also exposes `kairon_webhook_decisions_total` (`webhook.enabled` only, via a new optional `observe` callback on `internal/admission.Handler`); `kairon-ui` exposes its own `kairon_ui_request_duration_seconds` on a new `GET /metrics` route (unauthenticated, same convention as `/healthz`). `internal/metrics.Recorder` gained `NewNodeRecorder`/`NewUIRecorder` constructors alongside the existing `NewRecorder`, each registering only the metrics relevant to that component (a node's `/metrics` doesn't claim to track migrations it has no way to observe) -- every `Observe*` method nil-checks its backing metric, so calling one a particular Recorder didn't register is always a safe no-op. Three new alerts (`charts/kairon/alerts.yaml`'s new `kairon-health` group): reconcile error rate, apiserver error rate, and admission-webhook deny-rate spikes. The optional `PrometheusRule` this renders (`metrics.prometheusRule.enabled`) is renamed `kairon-alerts` (from `kairon-migrations`, which no longer described its contents) -- `kubectl delete prometheusrule kairon-migrations` cleans up the orphaned old-named object after a `helm upgrade`. See `docs/guides/observability.md`.
- **Released container images are now signed and SBOM'd**: `.github/workflows/release.yml` closes what `SECURITY.md` previously flagged as "not yet implemented" -- every image it publishes to `ghcr.io/zyvorai/kairon-*` (by digest, not the mutable tag) is now signed with `cosign` (keyless: the job's own short-lived GitHub Actions OIDC token is exchanged for a Fulcio certificate scoped to this exact workflow/repo/ref, recorded in Sigstore's public Rekor transparency log -- no private key this project generates, stores, or can leak) and has a real SPDX SBOM (`anchore/sbom-action`/`syft`, generated from the exact pushed image) attested to it via `cosign attest`, plus uploaded as a plain build artifact for anyone who'd rather just read it. See `SECURITY.md`'s "Images" section for the `cosign verify`/`verify-attestation` commands to check both. Applies from the next tagged release forward -- `v0.4.0` and earlier were never signed or SBOM'd retroactively. The exact `cosign sign`/`cosign attest`/`cosign verify`/`cosign verify-attestation` command shapes were verified locally (a real SBOM generated with `syft` against a real image, signed/attested/verified with a local cosign key pair against a throwaway `ttl.sh` registry image) before wiring them into the workflow with GitHub's keyless OIDC signing -- the keyless-specific auth path itself can only be fully exercised by an actual tagged release run.
- **Backup/restore for Kairon's Kubernetes-level state (first cut)**: `scripts/backup-crds.sh`/`scripts/restore-crds.sh` close what was previously a real, undocumented gap -- no backup/DR story existed anywhere in this project, and a cluster-wide etcd/Kubernetes loss had no documented recovery path. `backup-crds.sh` dumps all eight `kairon.zyvor.dev` CRD kinds (`Machine`, `MachineMigration`, `MachineSnapshot`, `MachineSnapshotRestore`, `MachineNetworkPolicy`, `NetworkSecurityGroup`, `MachineDisruptionBudget`, `MachineQuota`) cluster-wide to a tarball, plus opt-in (`KAIRON_BACKUP_SECRETS=true`) chart-managed Secrets, since those hold live credentials. `restore-crds.sh` defaults to a dry run (`kubectl apply --dry-run=client`); `--yes` actually applies. Verified against `internal/agent/agent.go`'s real reconcile logic, not assumed: `kairon-node` re-adopts an existing FluxVM runtime by its deterministic name (`RuntimeName()` = `kairon-<namespace>-<name>`) when `status.runtimeID` is absent (as it always is after a restore), so restoring Machine objects into a cluster whose hosts/VMs are still alive correctly re-adopts them without creating a duplicate -- no `adopt-only` annotation needed, that mechanism is for migration-cutover ambiguity, a different problem. If the named runtime is also gone, a restore just creates a fresh VM from `spec.image`/`spec.resources`, same as any new Machine -- whether that's real recovery depends on whether the boot disk itself survived independently. Deliberately doesn't cover VM disk content (the CSI driver's/storage backend's own export tooling owns that) or FluxVM's own per-host runtime state. Verified end-to-end against a real cluster (a real `MachineQuota`, backed up and restored), which surfaced two real bugs before this shipped: `backup-crds.sh` initially fed `kubectl get` the CRD object's own `TYPE/NAME` identifier (from `kubectl get crd -o name`) instead of the plain `resource.group` form, so it silently backed up each CRD's schema instead of any actual Machine/quota/etc. instances; and `restore-crds.sh` aborted outright on any backed-up kind with zero real objects (`kubectl apply` refuses an empty `items: []` list) instead of skipping it. See `docs/runbook-backup-restore.md`.
- **`kairon-controller` HA (first cut)**: `controller.replicaCount` can now go above 1, closing what was this project's clearest remaining single point of failure -- previously hardcoded to `replicas: 1` with nothing stopping a second instance from racing the first on the same Machines/MachineMigrations if you raised it anyway. A new `internal/leaderelection` package coordinates replicas via a `coordination.k8s.io/v1` Lease, hand-rolled on top of the existing `internal/kube` REST client rather than pulling in `client-go`'s much larger `tools/leaderelection` -- only the elected leader's reconcile loop runs; the admission webhook and health/metrics server are deliberately unaffected, since both are stateless per-request reads safe to serve from every replica regardless of who holds the Lease. `internal/kube.Client` gained `GetLease`/`CreateLease`/`UpdateLease` and an `IsConflict` helper (paired with the existing `IsNotFound`) for the resourceVersion-based optimistic-concurrency check leader takeover relies on. On by default in the Helm chart (`controller.leaderElection.enabled`, a small namespaced `Role`/`RoleBinding` on `leases`) even at `replicaCount: 1`, where it's a harmless no-op single-writer race -- so scaling up later never means also remembering to flip on a setting. Off by default at the binary/flag level (`-leader-elect`), the opposite default from the chart, specifically so an existing bare-metal/systemd deployment's binary upgrade keeps working with zero configuration changes rather than refusing to start over a namespace/RBAC it doesn't have yet; `deploy/rbac.yaml` ships the equivalent static RBAC for anyone who wants to opt in there too. Every failure mode (a Lease read/write error, ambiguity about the current holder) resolves to "not leader," never "reconcile anyway" -- the same fail-closed posture the webhook's TLS cert/key pairing already has. See `docs/guides/kairon-controller-ha.md`.
- **Admission webhook: `MachineQuota` now also enforces hotplug resizes, not just `Machine` `CREATE`**: `webhook.enabled`'s `MachineQuota` check now also evaluates `UPDATE`, denying a `spec.resources` change that would grow an already-scheduled Machine past its namespace's quota via `admitQuotaResize` (`internal/controller/quota.go`, `webhook.go`) -- closing what was a real, documented gap ("an already-scheduled Machine growing past quota via hotplug isn't caught by either the webhook or the reconcile loop"). This is the one quota check with no reconcile-loop equivalent to backstop it: `kairon-node`'s hotplug reconciliation (`internal/agent/hotplug.go`) is per-node and has no cluster-wide `MachineQuota` visibility of its own, unlike the `CREATE` case (which the reconcile loop's own scheduling-time `admitQuota` call already covers, making the webhook's `CREATE` check pure defense-in-depth). A shrink, a no-change update, or a resize of a Machine that isn't yet scheduled are all always allowed without even listing quotas -- only a genuine growth past the limit is denied. `MachineDisruptionBudget` enforcement stays `CREATE`-only, unaffected (disruption budgets concern migrations, not hotplug). `internal/admission.Request` gained an `OldObject` field (set by the API server for `UPDATE`/`DELETE`, mirroring the real `AdmissionRequest` shape) so a validator can diff against what's actually changing. See `docs/guides/machine-quotas.md`.
- **Machine affinity/anti-affinity** (`spec.placement.affinity`/`antiAffinity`, required constraints only): a term is `{labelSelector, topologyKey}`, satisfied when at least one (`affinity`) / no (`antiAffinity`) other Machine matching `labelSelector` shares the candidate node's value for the `topologyKey` label -- deliberately shaped like Kubernetes Pod affinity terms. No preferred/soft affinity or topology spread constraints yet: Kairon's scheduler is "least-loaded, deterministic tie-break," not a weighted scorer, and both of those need one. See `docs/guides/machine-placement.md`.
- **Guest agent (`spec.guestAgent`)**: `status.guestIP` now resolves via FluxVM's real `qemu-guest-agent` (`guest-network-get-interfaces`) whenever a Machine has no DHCP lease to parse -- `spec.network.mode: user` (SLIRP, Kairon's default) in particular has no lease file at all today, so `status.guestIP` simply stayed empty forever for it. Required a small FluxVM-side addition (`GET /v1/vms/{id}/qga/network-interfaces`, shipped upstream as [zyvorai/fluxvm#63](https://github.com/zyvorai/fluxvm/pull/63)). Also confirmed FluxVM's `stop`/`delete` already does a graceful ACPI shutdown (with a wait-then-force fallback) for every VM regardless of guest-agent presence, so no separate Kairon-side shutdown wiring was needed. See `docs/guides/machine-guest-agent.md`.
- **CPU/memory hotplug**: growing `spec.resources.cpu`/`.memory` on an already-`Running` Machine now actually does something -- `kairon-node` computes the delta against `status.appliedVCPUs`/`appliedMemoryMiB` and calls FluxVM's real QMP hotplug (`device_add`/`object-add`), not a reboot. Required a small FluxVM-side addition first (`POST /v1/vms/{id}/hotplug/{cpu,memory}` -- FluxVM already reserved the hotplug headroom at boot, nothing previously issued the actual QMP calls to use it; shipped upstream as [zyvorai/fluxvm#62](https://github.com/zyvorai/fluxvm/pull/62)). Grow-only (FluxVM has no CPU/DIMM unplug); every hotplugged resource is lost across a stop/start cycle, same as real QEMU. See `docs/guides/machine-hotplug.md`.
- **`MachineSnapshotRestore`**: restores one volume of a `Succeeded` `MachineSnapshot` into a brand-new `PersistentVolumeClaim` via the standard CSI `spec.dataSource` restore flow -- there's no such thing as an in-place PVC restore in Kubernetes, so this is also the "clone-from-snapshot" operation. Deliberately doesn't also create a Machine (point the existing PVC-backed-disk feature at the restored PVC instead, avoiding duplicate Machine-spec templating logic and working even when the original Machine no longer exists -- the actual disaster-recovery case that matters). New `kaironctl restore SNAPSHOT --target-claim NAME` and `kaironctl get restores`. `kairon-controller`'s ClusterRole gained `get`/`create` on `persistentvolumeclaims`. See `docs/guides/machine-snapshot-restore.md`.
- **`MachineQuota`**: a namespace-scoped `maxMachines`/`maxTotalCpu`/`maxTotalMemory` cap -- Kairon's equivalent of a Kubernetes `ResourceQuota`, scoped by namespace since `Machine.spec.tenant` turned out to be unused dead code, not a real tenancy boundary. `kairon-controller`'s existing scheduling loop leaves an over-quota Machine `Pending` with a clear message instead of scheduling it; an opt-in validating admission webhook (below) can additionally reject the create outright. `status.usedMachines`/`usedTotalCpuCores`/`usedTotalMemoryMiB` are patched every reconcile tick, mirroring a real `ResourceQuota`'s `status.used`. New `kaironctl get quotas`. See `docs/guides/machine-quotas.md`.
- **`MachineDisruptionBudget`**: `kaironctl evacuate` now checks a `minAvailable`/`maxUnavailable` budget (Kubernetes PDB-style: plain integer or `"N%"`, percentages round up) before creating each `MachineMigration`, refusing once a matching budget's allowance is exhausted instead of firing every migration on a node at once. `evacuate` now exits non-zero if anything was skipped. By default this remains a client-side `kaironctl` check only, but see the admission webhook below. See `docs/guides/machine-disruption-budgets.md`.
- **Weighted scheduler scoring**: `internal/scheduler` now does real weighted scoring on top of its existing least-loaded/hash-tiebreak baseline instead of pure hard filtering. New soft `spec.placement` fields: `preferredAffinity`/`preferredAntiAffinity` (weighted, add/subtract a term's `weight` when satisfied) and `topologySpreadConstraints` (minimizes matching-Machine count per topology domain; `maxSkew` accepted for shape-familiarity but not yet hard-enforced). Also a best-effort DRA topology-awareness scoring hint: for a Machine with `spec.deviceClaims`, `kairon-controller` reads back an already-allocated `ResourceClaim`'s device pool and, if a `ResourceSlice` ties that pool to a specific node, nudges scoring toward it -- `kairon-controller` still has no role in DRA allocation itself. A Machine using none of the new fields schedules identically to before this scoring pass existed (verified: every pre-existing scheduler test passes unchanged). `kairon-controller`'s ClusterRole gained read-only `resourceclaims`/`resourceslices` access. See `docs/guides/machine-placement.md`.
- **CSI node-plugin integration for network-block volumes (first cut)**: `csiNode.enabled` deploys `kairon-csi-node`, Kairon's own CSI node plugin (`internal/csinode`), so a Machine's `spec.volumes[0]` can boot from a real network-block `PersistentVolume` (iSCSI, the one backend this first cut supports) instead of only a `hostPath`/`local` one -- see `docs/guides/machine-storage-csi.md`. This is the second deliberate exception to Kairon's Go-stdlib-only design guarantee (the first is `kairon-ui`'s OIDC/SSO): the CSI protocol itself is a gRPC/protobuf wire contract kubelet speaks to a Unix socket, so there's no stdlib-only way to implement it at all (`google.golang.org/grpc`, `github.com/container-storage-interface/spec`). No Controller service and no dynamic provisioning -- every `PersistentVolume` is created statically, naming `csi.kairon.zyvor.dev` directly with the iSCSI portal/IQN/LUN in `spec.csi.volumeAttributes`. `kairon-node` never routes this through kubelet's Pod volume machinery at all (a `Machine` has no backing Pod for kubelet to trigger `NodeStageVolume`/`NodePublishVolume` against) -- it dials `kairon-csi-node`'s local Unix socket directly as its own CSI client instead, the same way it already reads a `hostPath`/`local` PV's directory directly. `MachineStatus` gained `volumeStagingPath`/`volumePublishPath`/`volumeHandle` so this only happens once per Machine, not every ~3s reconcile tick (`NodeStageVolume`/`NodePublishVolume` have no query for "already done"). The upstream, Kubernetes-maintained `csi-node-driver-registrar` sidecar still registers the plugin with kubelet, so a real, unrelated Kubernetes Pod can also use it normally. `kairon-csi-node` runs `privileged: true` and is the one Kairon-built image not based on the minimal distroless base every other component uses -- a real iSCSI initiator (`iscsiadm`) and filesystem tooling (`blkid`, `mkfs.*`) aren't things this project reimplements. Verified against a real Kubernetes cluster: the plugin starts, the upstream registrar sidecar registers it with kubelet (`kubectl get csinodes` lists `csi.kairon.zyvor.dev`), and a real bug surfaced and got fixed in the process -- on a node that already runs its own `iscsid` (open-iscsi installed at the OS level, common on storage-capable hosts), the container's own `iscsid` collided with it (both bind the same *abstract* Unix socket namespace, which `hostNetwork: true` shares with the node), silently killing the entrypoint before `kairon-csi-node` ever started; the entrypoint now probes (`iscsiadm -m iface`) and reuses an already-running `iscsid` instead of starting a redundant one. Real, documented first-cut limits (iSCSI only, no CHAP on Kairon's own consumption path -- deliberately, to avoid a cluster-wide Secret-read RBAC grant --, no volume expansion/health/stats, the actual attach/mount path still not verified against a real iSCSI target) are in `docs/guides/machine-storage-csi.md`.
- **OIDC/SSO for `kairon-ui` (first cut)**: `ui.oidc.enabled` adds "Sign in with SSO" (Authorization Code + PKCE) against an external OpenID Connect identity provider, alongside -- not instead of -- `ui.auth.users`/`ui.token`. This is the one place Kairon deliberately breaks its own Go-stdlib-only design guarantee: real JWT/JWK verification (`golang.org/x/oauth2`, `github.com/coreos/go-oidc/v3`) isn't something this codebase hand-rolls; `kairon-controller`/`kairon-node`/`kaironctl` stay exactly as stdlib-only as before, with or without this enabled. Provider discovery happens once at startup (fail-closed on a misconfigured issuer, not a confusing runtime 500). The OAuth2 `state` parameter carries a PKCE verifier and nonce, signed with a key *derived* from `sessionSecret` (domain-separated so it can never be replayed as a real session token). A successful callback issues a normal kairon-ui session token via the exact same primitive `POST /api/v1/auth/login` already uses -- `withAuth`'s session verification never had to change. An OIDC-authenticated username is never treated as an admin account (no group/role claim mapping in this first cut) -- that stays exclusively a `ui.auth.users[].admin: true` capability, since an OIDC identity has no password in Kairon to begin with. New frontend: a "Sign in with SSO" button and a minimal `/oidc/callback` landing page (this app has no client-side router otherwise). Verified end-to-end against a real Kubernetes cluster and a real (mock) OIDC provider, real browser and all -- and a real frontend bug surfaced in the process: the page stayed blank after a successful login until a manual reload, because `App.tsx`'s "are we on the OIDC callback path" flag was a one-time `useState` initializer that never got cleared once the callback finished, so it kept rendering the (now-empty) callback page forever instead of falling through to the dashboard. Fixed by letting the callback's completion handler turn that flag back off. See `docs/guides/kairon-ui-oidc.md`.
- **Multi-replica `kairon-ui` (first cut)**: `ui.replicaCount` can now go above 1. Session revocation, login lockout, and console tickets all used to live purely in one process's memory -- with more than one replica behind one `Service`, a logout or lockout on one pod never affected another, and a console ticket minted on one pod was simply unusable if the browser's WebSocket upgrade landed on a different one. A new shared `kairon-ui-shared-state` ConfigMap (created by the chart regardless of replica count, so scaling up later needs no chart change) now carries that state across replicas -- deliberately a plain Kubernetes object, not a new Redis dependency, merge-patched one key at a time so concurrent writers touching different keys never conflict. Every credential-shaped value (a session token, a console ticket) is stored under a one-way hash of itself, never in readable form. Propagation is eventually-consistent (~15s poll, the same "interval poll, not watch" posture `kairon-controller`/`kairon-node` already use), except console tickets, which need a synchronous lookup instead since their 30s TTL is shorter than any reasonable poll interval. Separately fixes a real correctness gap this work surfaced: `Server.Users` was only ever loaded once at process startup, so a password reset on one replica silently never took effect on another -- replicas now periodically re-read the backing `kairon-ui-users` Secret too. Real, documented first-cut limits (login-lockout's failure count is per-replica not cluster-wide-atomic; concurrent password changes to two different accounts on two different replicas can still race) are in `docs/guides/kairon-ui-ha.md`.
- **Node fencing and migration preflight (first cut)**: `kairon-controller` now sets a `NodeUnreachable` condition on any Machine whose `spec.nodeName` stops naming a `Ready`, present Kubernetes Node, every reconcile tick -- detection only, since automatically rescheduling risks running the same VM twice if the node is merely unreachable, not actually dead. New `kaironctl fence MACHINE --reason REASON`: refuses to run unless `NodeUnreachable=True`, and requires the operator's own out-of-band attestation that the node is truly gone before clearing `spec.nodeName`/runtime status for rescheduling -- same "detect automatically, act only on operator attestation" shape as `NeedsRecovery`. Separately, `migrationTarget` now blocks a chosen live/cold-migration destination when two opt-in node labels (`kairon.zyvor.dev/storage-domain`, `kairon.zyvor.dev/network-domain`) are both set and disagree between source and target -- can only catch a *confirmed* mismatch, can't prove compatibility when the labels are unset. See `docs/guides/machine-fencing.md`.
- **TLS certificate hot-reload** (`internal/tlsreload`): migration mTLS, the VNC console relay, and the admission webhook all used to load their certificate exactly once at startup -- a renewal (cert-manager or anything else) only took effect after a manual restart. A stdlib-only polling watcher (no fsnotify) now reloads the leaf certificate/key within 30s of a change, for all three, via `tls.Config`'s `GetCertificate`/`GetClientCertificate` callbacks -- no restart, no dropped listener. Only the leaf cert/key reload this way; a CA bundle still loads once at startup.
- **Multi-NIC/IPv6 guest-IP reporting and periodic re-resolution**: `status.guestIPs` (new, alongside the existing single-string `status.guestIP`) reports every address `spec.guestAgent` finds across every non-loopback interface, IPv4 first then IPv6 -- previously an IPv6-only guest reported no address at all. Once first resolved, the address is now re-verified every 5 minutes instead of never again, so it's noticed if it changes. See `docs/guides/machine-guest-agent.md`.
- **Admission webhook (`webhook.enabled`, off by default)**: a real `ValidatingWebhookConfiguration` on `kairon-controller` closes the direct-API bypass both objects above previously had -- rejects a `Machine` create that would immediately exceed a `MachineQuota`, and a `MachineMigration` create that would violate a `MachineDisruptionBudget`. Reuses the exact enforcement logic the reconcile loop and `kaironctl evacuate` already had (`internal/controller/quota.go`, the now-shared `internal/controller/disruption.go`) rather than a second implementation; only evaluates `CREATE`, matching each check's existing scope exactly. Requires an operator-supplied TLS certificate (`webhook.tlsSecretName`, `webhook.caBundle`) -- this chart doesn't mint one, same posture as `migration.tlsSecretName`/`console.tls.secretName`. `webhook.failurePolicy` defaults to `Fail`. `kairon-controller`'s ClusterRole gained read-only access to `machinedisruptionbudgets`.
- **`kairon-ui` in-place password management**: a signed-in operator can change their own password (`POST /api/v1/auth/password`, re-proving the current one), and an admin account (`ui.auth.users[].admin: true`) can reset another operator's password (`POST /api/v1/users/{username}/password`, which also immediately invalidates that operator's outstanding sessions) -- replacing "regenerate a bcrypt hash and redeploy" for named `ui.auth.users` accounts. Persists back into the `kairon-ui-users` Secret via a new, narrowly-scoped `Role` (`get`/`patch` on exactly that Secret); the chart's Secret template now preserves a runtime password change across `helm upgrade` instead of resetting it from `ui.auth.users` every time. Not available for the Helm-seeded random-password default `admin` account -- graduate to a named `ui.auth.users` entry for that.
- **`scripts/deploy-remote.sh --console-tls`**: automates TLS for the kairon-ui-to-kairon-node console relay hop, previously a fully manual step even when the underlying feature already supported it. With no `--console-tls-cert`/`-key`/`-ca`, generates a private CA and server certificate locally (`openssl`) and installs it on the remote host; accepts those three flags to bring your own instead.
- **Helm chart hardening**: `PodDisruptionBudget` for `kairon-controller`/`kairon-ui` (on by default -- `*.podDisruptionBudget.enabled`), and opt-in `NetworkPolicy` for both (`*.networkPolicy.enabled`, `*.networkPolicy.allowIngressFrom` for cross-namespace scraping/ingress). Neither covers `kairon-node`: a PDB isn't a meaningful concept for its DaemonSet, and standard `NetworkPolicy` doesn't apply to its `hostNetwork: true` pods in most CNIs.
- **Supply chain**: `Dockerfile`'s base images (`gcr.io/distroless/static-debian12`, `golang`, `node`) are now pinned to a resolved digest, not a floating tag. CI's `container` job scans every built image with Trivy (HIGH/CRITICAL fails the build). A new tag-triggered workflow (`.github/workflows/release.yml`) publishes to `ghcr.io/zyvorai/kairon-*` -- previously nothing in this repo's CI published anywhere; this is now the one place that mints an "official" tag, and it scans the exact bits it pushes rather than a separate build.
- **PVC-backed boot disk**: `spec.volumes[0]` now resolves through a `Bound` `PersistentVolumeClaim` to a real host directory and boots the Machine from `<directory>/disk.img`, instead of requiring a hand-placed image file under `spec.image.path` -- the first real step off "someone SSHes a qcow2 onto the right node" and onto Kubernetes-native storage. First cut: one boot volume per Machine, `Filesystem`-mode `PersistentVolume`s only, and only `hostPath`/`local` volume sources (Kairon has no CSI node plugin of its own to attach network-block volumes) -- see `docs/guides/machine-storage.md`. `kairon-node`'s ClusterRole gained `get` on `persistentvolumeclaims`/`persistentvolumes`.
- **VNC console** (`console.enabled`, off by default): a "Console" button per Machine opens a real graphical VNC session in the browser (noVNC), relayed `browser -> kairon-ui -> a new kairon-node listener -> the VM's local QEMU VNC socket` -- FluxVM's own VNC is a Unix-socket-only, unauthenticated RFB server with no remote-facing endpoint of its own, so this is a real relay Kairon built end-to-end, not a wrapper around an existing FluxVM API. QEMU-backend Machines only (Cloud Hypervisor/Firecracker have no display device), and the dashboard now hides the button proactively (via the new `GET /api/v1/config`) rather than only failing after the click. Gated by kairon-ui's normal operator auth plus a single-use connection ticket plus a shared cluster-wide token to kairon-node -- read SECURITY.md's "VNC console" section before enabling on a shared cluster, since FluxVM's socket itself has no auth of its own. Every ticket is now bound to the username that requested it, and each session logs a `uiapi console opened`/`uiapi console closed` audit line (username, namespace, name, duration). The kairon-ui-to-kairon-node hop can now optionally run over one-way TLS (`console.tls.enabled`/`console.tls.secretName`) instead of plaintext HTTP. `scripts/deploy-remote.sh --with-ui --with-console` (`--console-port` to override the auto-picked port) wires the same feature end to end on the bare-metal install path.
- `kairon-ui` real username/password login: bcrypt-hashed accounts (`ui.auth.users`, or a pre-created Secret via `ui.auth.existingSecret`), a two-step "Apple ID style" sign-in screen (brand header, a one-line "what is Kairon" tagline, and a "Connecting to `<host>`" indicator so an operator juggling multiple deployments knows which one they're signing into), signed 12-hour session tokens, a working `POST /api/v1/auth/logout`, and per-operator attribution in the audit log -- closing this project's longest-standing known auth gap. A fresh `helm install` with no `ui.*` values now seeds one default `admin` account with a random, generated-once password (see NOTES after install/upgrade) instead of failing or coming up unauthenticated. New `kairon-ui -hash-password PASSWORD` mode generates a hash for `ui.auth.users`. The legacy shared `ui.token` keeps working unchanged, accepted alongside the new login. The login screen itself is now a two-column layout (brand/tagline panel + card) with a per-step transition, an avatar on the password step, and a proper loading/error state. Repeated failed logins against one username are now rate-limited (5 failures -> 5-minute lockout, tracked per requested username including unknown ones so the lockout itself can't be used to enumerate accounts).
- `spec.cloudInit` (`hostname`, `user`, `sshAuthorizedKeys`, `packages`, `runCmd`): forwards operator-supplied guest customization into FluxVM's own cloud-init seed image, previously entirely unreachable through Kairon (only `staticNetwork` was exposed). New `kaironctl create --hostname/--user/--ssh-key/--package/--runcmd` flags and matching dashboard create-form fields. Only applied at Machine creation -- see `docs/guides/machine-network.md`.
- `kaironctl create --forward=hostPort:guestPort[/proto]` (repeatable) and a dashboard create-form field for `spec.network.forwards` -- the SLIRP port-forward mechanism already worked end-to-end, it just had no way to set it besides hand-writing a Machine manifest.
- `kairon-ui` now logs every mutating `/api/v1/...` request (method, path, remote address, resulting status), including rejected-auth attempts against destructive routes -- a partial fix for having had no audit trail at all.
- `ui.existingSecret` / `ui.existingSecretKey`: reference a pre-created Secret for the dashboard token instead of passing it through `helm --set`/stored release values, mirroring the escape hatch `migration.tlsSecretName` already requires.
- CPU/memory `resources:` requests and limits on all three workloads (`controller.resources`/`node.resources`/`ui.resources` in `values.yaml`), in both the Helm chart and the raw `deploy/*.yaml` manifests.
- `govulncheck` in CI's `lint` job.
- **CSI Controller for dynamic iSCSI provisioning, with CHAP and volume expansion**: `csiController.enabled` adds a real `ControllerServer` driving a Linux LIO iSCSI target directly -- `CreateVolume`/`DeleteVolume` provision/tear down a real portal/IQN/LUN per `PersistentVolumeClaim`, a provisioner Secret configures real LIO CHAP auth instead of demo mode, and `ControllerExpandVolume` grows an existing LUN in place. `CreateSnapshot`/`DeleteSnapshot` followed as a separate cut: a snapshot is a real file clone (`cp --reflink=auto`, instant copy-on-write where the filesystem supports it) into a `.snapshots/` subdirectory. See `docs/guides/machine-storage-csi.md`.
- **KubeVirt-parity feature set**: `MachineSet` (Deployment/ReplicaSet-shaped fleets, `RollingUpdate`/`Recreate` rollout), `MachineInstanceType` (a reusable named CPU/memory shape via `spec.instanceTypeName`), NUMA/CPU-set/hugepages passthrough (`spec.resources.numaNode`/`.cpuSet`/`.hugepages`, qemu-only, refused with a clear error elsewhere -- not real host-core pinning, a documented limit), Windows guest support (legacy-BIOS + cloudbase-init works today; `spec.security.secureBoot`/`.tpm` now refused outright since no FluxVM backend implements UEFI/vTPM), and `MigrationPolicy` (selector-scoped migration bandwidth/concurrency). See `docs/guides/machine-sets.md`, `machine-instance-types.md`, `machine-cpu-numa.md`, `machine-windows-guests.md`, `migration-policies.md`.
- **Guest quiesce (`fsfreeze`/`fsthaw`) around `MachineSnapshot`**: application-consistent snapshots instead of merely crash-consistent ones, coordinated via a request/response annotation pair on the Machine (`kairon-controller` has no network path to FluxVM; only `kairon-node` does). A freeze that never confirms within 30s falls back to an unquiesced snapshot rather than blocking forever. QEMU only. See `docs/guides/machine-snapshot-quiesce.md`.
- **Guest exec** (`spec.guestAgent.enabled`, admin-only): a one-shot command inside the guest via real `qemu-guest-agent` guest-exec -- no SSH/console needed, synchronous request/response. See `docs/guides/machine-guest-exec.md`.
- **Live host resource limits** (`spec.resources.limits`): a real, kernel-enforced cgroup v2 cap (CPU quota %, memory ceiling, I/O weight, PID count) on a running Machine's VMM process, backend-agnostic, freely adjustable at any time -- distinct from `spec.resources.cpu`/`.memory` hotplug, which grows what the *guest* sees. See `docs/guides/machine-resource-limits.md`.
- **Interactive text console** (`spec.guestAgent.console`): an in-browser shell (xterm.js) over FluxVM's own proprietary vsock guest agent (`fluxvm-guest-agent`, a genuinely new guest-image dependency, distinct from `qemu-guest-agent`), working on every backend. See `docs/guides/machine-text-console.md`.
- **Configurable hotplug headroom** (`spec.resources.maxCpu`/`.maxMemory`) and **`spec.cloudInit.writeFiles`** (drop files into the guest before first boot, e.g. a systemd unit or app config, no custom image build needed).
- **Guest file access** (`spec.guestAgent.console`, admin-only): read or write a file inside a `Running` guest at runtime over the same vsock agent channel the text console uses. ~3MB effective read ceiling (base64 inflates a 4MiB response cap). See `docs/guides/machine-guest-agent-files.md`.
- **Pause/resume** (`spec.powerState: Paused`): suspends a running Machine's guest CPUs via FluxVM's real QMP `stop`/`cont` -- backend-agnostic, RAM and device state fully resident, Kairon's `virtctl pause`/`unpause` equivalent. See `docs/guides/machine-pause-resume.md`.
- **Network policy read-back, guest fsfreeze-status, and guest firewall toggle**: `status.effectiveSynced` is now a real confirmation (FluxVM's policy is read back and compared, not just "the POST returned success"); `qga/fsfreeze-status` and `qga/firewall/{open,close}` are admin-only REST endpoints alongside guest exec.
- **Live resource usage** (`status.resourceUsage`): real, cgroup-derived CPU/memory/disk-I/O usage refreshed every reconcile tick, shown inline in the dashboard. See `docs/guides/machine-resource-limits.md`.
- **Machine logs**: a **Logs** button streams a Machine's real captured serial console output, with a live-tailing **Follow** toggle -- Kairon's `kubectl logs`/`-f` equivalent. Caught and fixed a real, separate bug along the way: `internal/uiapi`'s `statusRecorder` didn't implement `http.Flusher`, which would have silently broken incremental streaming whenever `ui.metrics` is enabled. See `docs/guides/machine-logs.md`.
- **VM-state snapshot/restore** (admin-only, API-only): a full hypervisor-level checkpoint (RAM, CPU, device state via QEMU's real `savevm` or a Cloud Hypervisor snapshot) of a Machine's running state, restored back into the same Machine -- completely distinct from `MachineSnapshot`'s disk-content-only CSI snapshot. Restoring always stops the Machine first, since FluxVM's own `start-from-snapshot` silently ignores the tag on an already-Running VM; a reconcile self-heal recovers a Machine left stopped mid-restore. Firecracker doesn't support this at all. See `docs/guides/machine-vm-state-snapshot.md`.
- **`spec.powerState: Halted`**: powers a Machine's VMM process off while FluxVM keeps its own record/disk intact -- frees node capacity like `Stopped`, but resumes via FluxVM's own kept config instead of a full recreate. A spec edit made while Halted doesn't apply on resume, the same "read only once" caveat `spec.cloudInit`/`spec.network.forwards` already carry. See `docs/guides/machine-halt.md`.
- **Backend-agnostic guest exec** (`spec.guestAgent.console`, admin-only, API-only): a second guest-exec mechanism over the vsock agent, distinct from the QEMU-only `qemu-guest-agent` one -- the only guest-exec path that works on Cloud Hypervisor, Firecracker, or a FluxVm-backend sandbox. See `docs/guides/machine-guest-agent-files.md`.
- **Sandboxes** (`spec.sandbox`, admin-only, API-only): run a Machine on FluxVM's own lightweight, fast-boot in-tree hypervisor track for short-lived ephemeral workloads, optionally from a pre-built template (a node-scoped admin API); an HTTP proxy relay (`ANY .../sandbox-http/{port}/{path}`) reaches a service running inside one directly. See `docs/guides/machine-sandboxes.md`.
- **Image catalog** (`spec.image.catalogName`, admin-only for mutations, API-only): reference a named, checksummed (optionally signed) FluxVM image-catalog alias instead of a raw path; node-scoped register/rename/clone/export/read-only API. See `docs/guides/machine-image-catalog.md`.
- **Egress check** (admin-only, API-only): ask a node whether a sandbox's outbound request to a host would be allowed under its static allowlist -- any matched credential-vault secret is reported only as a boolean, never the real value, backed by a dedicated regression test. See `docs/guides/machine-sandboxes.md`.
- **Warm pools** (admin-only, API-only): create a FluxVM pool of pre-booted, `Paused` VMs for instant claiming instead of a cold create. Deliberately API-only, not a new Kairon CRD/controller -- FluxVM already ships its own competing `MicroVMPool` operator reconciling the identical state. A claimed VM is real FluxVM state, not automatically wired into a Kairon `Machine` object. See `docs/guides/machine-sandboxes.md`.
- **Runtime diagnostics** (freeze/thaw admin-only, rest any-operator, API-only): a node's real FluxVM capability manifest, a Machine's cgroup-derived PSI pressure stats and effective host CPU set, and a kernel-level cgroup freeze/thaw distinct from `spec.powerState: Paused` (works even when a VM's own control channel is unresponsive). See `docs/guides/machine-diagnostics.md`.
- **Network observability** (any-operator, API-only): a Machine's fully-resolved effective network policy, real drop-reason/flow/stats data straight from FluxVM's eBPF dataplane -- the direct answer to "why is my `MachineNetworkPolicy` blocking traffic." See `docs/guides/network-policy.md`'s "Troubleshooting" section.
- **`kairon-node` self-checks `MachineQuota` on hotplug resize, independent of `webhook.enabled`** (default on, fail open): the admission webhook's own `MachineQuota` `UPDATE` check only ever caught a resize-past-quota when `webhook.enabled` was set; with it off (the default), a resize past quota went uncaught anywhere, since `kairon-node`'s own hotplug reconciliation had no cluster-wide quota visibility of its own. `internal/controller/quota.go`'s admission primitives are now exported and reused directly by a new `internal/agent` self-check, so it can never drift from what the webhook itself would decide. Fails open on any lookup error (most commonly missing `machinequotas` RBAC on a binary upgraded ahead of its chart) rather than newly blocking a resize that worked before this existed. See README.md's "Guarding the fleet" section.
- **`spec.security.secureBoot`/`.tpm` wired through to FluxVM's real UEFI/vTPM support** (backend-scoped): these fields used to be refused outright, since no FluxVM backend implemented UEFI/OVMF or a vTPM device at the time Windows guest support first shipped. FluxVM has since shipped real support for both -- `secureBoot` is enforced qemu-only (Cloud Hypervisor has no documented vars store to enroll Secure Boot keys into); `tpm` works on qemu or Cloud Hypervisor. Kairon doesn't add a `Machine`-spec field for the OVMF firmware/vars-template path -- that stays a FluxVM node-level operator responsibility, and setting `secureBoot: true` against an unconfigured node fails closed with FluxVM's own clear error. See `docs/guides/machine-windows-guests.md`.
- **`kairon-ui`'s rate limiter can trust a forwarded-for header, opt-in**: previously keyed purely by `r.RemoteAddr`, so every real client behind a `Service`/`Ingress`/load balancer collapsed into that one proxy's address -- one noisy client could throttle everyone else behind the same LB. New `Server.TrustedProxyHeader`/`.TrustedProxyCIDRs` (both empty by default, byte-for-byte prior behavior) only trust the configured header's leftmost entry when the direct TCP peer itself falls inside the trusted CIDR list, preventing header spoofing from an untrusted direct client.
- **`kairon_ui_request_duration_seconds` gained a bounded-cardinality `route` label**: resolved via Go 1.22's `http.ServeMux.Handler(r)` against the actually-registered pattern (e.g. `/api/v1/machines/{namespace}/{name}`), not the raw dynamic path -- inherently bounded, no per-Machine cardinality blowup.
- **Every `kairon-ui` JSON request body is now capped** (1MiB default via `http.MaxBytesReader`, a 6MiB override for guest-file writes sized to the read side's own documented ceiling): closes a gap where an authenticated caller could send an arbitrarily large body and have it buffered fully into memory before decoding even started.
- **New `kairon_reconcile_item_errors_total{kind}` metric**: the existing `kairon_reconcile_errors_total` only ever incremented when a whole reconcile tick failed outright (a `List*` call itself failing) -- the far more common case, one Machine/MachineMigration/MachineSnapshot/MachineSnapshotRestore among many failing its own reconcile step inside a loop, was caught, logged, and status-patched without the tick returning an error, so it never moved any counter. A batch of Machines all failing simultaneously used to show this metric steady at 0. New `charts/kairon/alerts.yaml` alert (`KaironReconcileItemErrorRateHigh`) alongside the existing whole-tick one. See `docs/guides/observability.md`.
- **`kaironctl get` gained `machinesets`/`instancetypes`/`migrationpolicies`**: three CRDs added during the KubeVirt-parity push had no `kaironctl get` case at all, even though they're plain Kubernetes resources reachable through the same `internal/kube.Client` every other resource already uses -- an operator had to fall back to `kubectl` to see them.
- **`kairon-ui`'s own REST API gained read routes for five CRDs it never wrapped**: `MachineQuota`, `MachineDisruptionBudget`, `MachineSet`, `MachineInstanceType`, and `MigrationPolicy` had zero visibility through the dashboard/API -- an operator using only `kairon-ui` had no way to see quota usage or disruption-budget state, both concerns central to "Guarding the fleet." List-only, no create/update/delete route and no dashboard button yet, a first cut.
- **The scheduler's "no eligible node" error now names the specific blocking constraint(s)**: previously one generic "no Ready Kairon-capable nodes match placement constraints" message regardless of which of 6 possible hard filters (unschedulable/not-Ready, capable-label, architecture, nodeSelector, affinity, anti-affinity, cpuPinning capacity) actually excluded every node. Now aggregates a specific, human-readable reason per distinct cause across every filtered node, e.g. `2 node(s): nodeSelector zone=us-east not satisfied; 1 node(s): cpuPinning requests 8 vCPU(s), only 4 free`. See `docs/guides/machine-placement.md`.
- **`kairon_quota_resource`: `MachineQuota` utilization now has a Prometheus metric, plus a near-limit alert**: previously the only way to see a namespace approaching a `MachineQuota` limit was to watch `status.usedMachines`/`usedTotalCpuCores`/`usedTotalMemoryMiB` by hand, or wait for a Machine to actually land `Pending` (or, with `webhook.enabled`, get denied outright) with a `MachineQuota ... reached` message -- there was no proactive signal at all, even though `kairon-controller`'s reconcile loop already computes these exact tallies every tick to enforce the quota and patch that same status. New `kairon_quota_resource{namespace, quota, resource, type}` (`resource` is `machines`/`cpu_cores`/`memory_mib`, `type` is `used`/`hard`) mirrors `kube-state-metrics`' own `kube_resourcequota{resource, type}` shape, recorded once per tick (`internal/metrics.Recorder.ObserveQuotas`) from the same `QuotaTracker` values `internal/controller/controller.go` is about to patch onto `status`, so the two can never disagree. A dimension a `MachineQuota` doesn't cap at all (no `maxTotalCpu`, say) never gets a `type="hard"` series -- only `type="used"`, never a misleading "capped at zero." `kairon-controller`-only, like migration-lifecycle metrics: neither `kairon-node` (only ever self-checks quota for its own node's hotplug resizes, no cluster-wide visibility) nor `kairon-ui` (no reconcile loop) has an equivalent tally to report. `charts/kairon/alerts.yaml` gained a third rule group, `kairon-quotas` (`KaironQuotaNearLimit`, `used`/`hard` >= 0.9 for 10 minutes) -- it fires *before* the limit is actually reached, unlike every existing signal. See `docs/guides/machine-quotas.md` and `docs/guides/observability.md`.
- **A prepared destination live-migration session's lifetime is now bounded independent of the source, opt-in**: `internal/migration/server.go`'s `Prepare` reserves a real incoming-QEMU process on the target; every normal exit path (success, blocked, unsupported, failed, cancelled) already released it, but a source `kairon-node` crashing or being fenced between a successful `Prepare` and ever calling `Commit`/`Abort` left the destination's reservation with nothing to release it -- no lease, no heartbeat, no reaper. A new `POST /internal/v1/migrations/{id}/heartbeat` endpoint is renewed by the source once per reconcile tick while a transfer is in flight; an opt-in, off-by-default `Server.HeartbeatTTL` (`--migration-heartbeat-ttl`) makes the destination self-abort a "Prepared" session whose heartbeat has gone stale past the TTL, on the working theory that a source this quiet for this long has crashed or been fenced. A genuine race was identified and closed during design -- a concurrent reap could otherwise abort a destination that's mid-legitimate-commit -- fixed with a per-session-ID lock held for the full Get-Driver-call-Put critical section in both paths, proven by a dedicated test that forces the exact interleaving and passes repeatedly under `-race`. Zero TTL (the default) disables reaping entirely, byte-for-byte prior behavior. Closes the last open item in ROADMAP.md. See `docs/runbook-migration-failures.md`.
- **`kairon_machineset_status`: `MachineSet` rollout status now has a Prometheus metric, plus a stuck-rollout alert**: the same follow-on as `kairon_quota_resource`/`kairon_disruption_budget_status` applied to a third resource that already computed real status every tick but never exposed it as a metric -- previously the only way to see a rollout stalled partway was polling `kaironctl get machinesets`/`kubectl get machinesets` and noticing `READY` never catches up to `REPLICAS`. New `kairon_machineset_status{namespace, machineset, field}` (`field` is `replicas`/`ready_replicas`/`updated_replicas`) mirrors `kube-state-metrics`' own `kube_replicaset_status_replicas`/`kube_replicaset_status_ready_replicas`/`kube_deployment_status_replicas_updated` gauges, collapsed into one vector via the `field` label. Recorded once per tick (`internal/metrics.Recorder.ObserveMachineSets`) from the exact same tally `internal/controller/machineset.go`'s `reconcileMachineSets` patches onto `status`, observed even on a tick whose create/delete step itself failed (the tally is computed from the Machine snapshot before that step runs, so it stays accurate regardless). `kairon-controller`-only, same reasoning as the other two: `kairon-node` never lists `MachineSet`s cluster-wide, and `kairon-ui` has no reconcile loop. `charts/kairon/alerts.yaml` gained a fifth rule group, `kairon-machinesets` (`KaironMachineSetRolloutStuck`, `ready_replicas` below `replicas` for 30 minutes). See `docs/guides/machine-sets.md` and `docs/guides/observability.md`.
- **`kaironctl top machines`/`top nodes`**: a `kubectl top`-style live usage view over `status.resourceUsage` -- `top machines` prints each Machine's own CPU%/memory/disk-I/O row (`--selector k=v` narrows which ones count, exactly like `get`'s own selector); `top nodes` rolls those same per-Machine samples up by `spec.nodeName` into a per-host hotspot view `kaironctl get machines` alone can't answer without an operator manually grouping and summing rows. The grouping logic lives in a new, shared `model.AggregateUsageByNode` rather than inline in `cmdTop`, specifically so the dashboard's **Nodes** page could reuse the identical rollup (`GET /api/v1/nodes/usage`) instead of growing a second copy that could drift from the CLI's own answer -- the Nodes page now shows Machines/CPU/Memory columns alongside its existing Ready/taints/addresses ones, with a usage-fetch failure degrading to `-` cells rather than hiding the Node list behind an error. No new metrics pipeline: both surfaces just render data every Machine already reports. See `docs/guides/machine-resource-limits.md`'s "Watching live usage" section.
- **`kairon-ui`'s MachineSets dashboard page gains a Scale action**, alongside the pre-existing Delete: a per-row replica input + Scale button (`PATCH /api/v1/machinesets/{namespace}/{name}/scale`, reusing the same `kube.Client.PatchMachineSet`/`GetMachineSet` methods `kaironctl scale machineset` already relies on), with in-progress edits kept in their own draft state so a 5s poll tick can't clobber what an operator is mid-typing. Found and fixed a real RBAC gap in the same pass: `kairon-ui`'s `ClusterRole` had no `patch` verb on `machinesets` at all, so the new button would have 403'd against a real apiserver despite passing every httptest-based unit test.
- **`kaironctl edit machineset`** (`--strategy RollingUpdate|Recreate`, `--max-unavailable X`): the one CRD kind this project offers a `kaironctl edit` verb for that `MachineSet` was still missing -- `create`/`scale` already existed, only rollout-strategy/maxUnavailable tuning after creation still needed `kubectl edit`/`patch`. Same `fs.Visit`-only-patches-what-was-passed convention every sibling `edit` verb already uses; `Replicas` deliberately stays out of scope (`kaironctl scale machineset` already owns it) and `Template` stays create-time-only through this CLI, same as `edit machine`'s own narrower-than-create precedent.
- **`kairon-ui` namespace-scoped authorization, opt-in** (`ui.auth.namespaceScoping.enabled`, default `false`): closes a real gap -- every authenticated `kairon-ui` operator (password, legacy shared token, or OIDC) could previously see and act on *every* namespace's Machines/quotas/policies, since the only authorization axis was global admin-vs-non-admin, never *which namespaces*. New `User.Namespaces`/`OIDCAuth.NamespaceGroups` give an explicit per-operator or per-IdP-group namespace allowlist, enforced per-route at registration inside `Handler()` (not one outer middleware -- `withAuth` wraps the mux from *outside*, before `r.PathValue("namespace")` is ever populated) via a `requireNamespace` wrapper on every namespaced route. Off by default so an existing deployment's `helm upgrade` changes nothing; admins and the legacy shared token stay unrestricted regardless (no per-caller identity exists to scope the latter by). A dedicated static-analysis test parses `Handler()`'s own route table and asserts every `{namespace}`-bearing or `namespaceParam`-reading registration is actually wrapped, directly targeting the "missed a call site" failure mode that has bitten this project's own RBAC coverage twice before. Deliberately unwrapped, and documented as such: `GET /api/v1/overview` (still cluster-wide), node-scoped routes (Node isn't a namespaced kairon object), and account-scoped routes (password management). See README.md's "Production gaps" section.
- **`Machine.spec.tenant`'s non-enforcement is now impossible to miss**: the field has been dead weight since before this release (read by nothing -- no admission check, no controller logic, not even forwarded to FluxVM, which derives tenant from the Kubernetes Namespace instead), but was previously documented in exactly one guide, absent from README's own "Production gaps" list. `kaironctl describe machine` now appends a one-line note naming the Machine's real namespace whenever `spec.tenant` is set but doing nothing; the CRD schema and the Go field itself both gained a doc comment saying the same thing `kubectl explain machine.spec.tenant` now shows directly.
- **MachineQuota-blocked scheduling is now surfaced without requiring the admission webhook**: enforcement already worked webhook-off (an over-quota Machine simply stayed `Pending` with `status.message` set to the blocker reason, every tick) -- the actual gap was discoverability, since that message wasn't in `kubectl get machine`'s columns and there was no Kubernetes Event, so `kubectl describe machine`'s Events tab -- where any k8s operator already looks -- stayed silent. `machines.yaml` gained a `Message` printer column; a new, hand-rolled `Client.RecordEvent` (no `client-go` dependency, matching every other method in `internal/kube/client.go`) posts a real `Warning`/`QuotaBlocked` Event with the same already-computed blocker string, best-effort (a failure here never blocks scheduling or the existing status patch).
- **Opt-in network default-deny for Machines matched by no policy** (`node.networkDefaultDeny`, default `false`): a Machine matched by zero `MachineNetworkPolicy`/`NetworkSecurityGroup` objects was previously never touched by `reconcileNetworkResources` at all, silently keeping FluxVM's native `defaultAllow: true` -- since these CRDs' selectors have no namespace-awareness as a match criterion, the practical effect was that any Machine in any namespace could reach any other Machine in any other namespace by default, cluster-wide, until a tenant wrote a policy. When enabled, every Machine matched by nothing gets pushed a synthetic `DefaultAllow: false` instead, failing closed (logged, retried next tick) on a push error. A coarse, cluster-wide toggle, not per-namespace isolation -- enabling it requires a policy for same-namespace traffic too, and is disruptive by design on a cluster with no policies written yet, same "off is safe, on requires you've done your homework" posture `webhook.enabled` already has. See `docs/guides/network-policy.md`.
- **`scripts/gen-webhook-tls-certs.sh`**: `webhook.enabled` requires an operator-supplied TLS Secret with no chart-side minting, and until now no generator script either, unlike `migration.tlsSecretName`'s `gen-migration-mtls-certs.sh`. Mirrors that script's structure -- self-signed EC P-256 CA, a serverAuth-only leaf cert (kube-apiserver is the webhook's only TLS client), a ready-to-apply `tls.crt`/`tls.key` Secret, and the base64 `caBundle` value to paste into `webhook.caBundle`. Same "evaluation/self-service, use cert-manager for a real deployment" disclaimer; names the two manual steps it doesn't automate (a Service and `ValidatingWebhookConfiguration`, neither chart-managed) explicitly rather than implying it did more than it has.

## Changed

- **CI's container image scan actually runs and gates on findings now, and found 3 real CVEs**: `csi-node`/`csi-controller`'s Dockerfile stages now run `apt-get upgrade` alongside `apt-get install` -- their `debian:12-slim` base image is pinned to a resolved digest for reproducibility, which freezes whatever package versions were current the day that digest was built, so a plain `apt-get install` alone never picks up security patches published since. The container job's Trivy scan had never actually executed before (gated behind CI's `lint` job, which had been failing separately for unrelated reasons) -- its first real run caught 3 HIGH-severity `libpcre2-8-0` CVEs (CVE-2026-86145, CVE-2026-89157, CVE-2026-89161), all with a fixed Debian package already available, now closed. See SECURITY.md's "Images" section, also corrected to name all five built images (`csi-controller` was missing from that list) and their actual base images.
- `kairon-controller`/`kairon-node` ClusterRoles no longer grant the `update` verb on Kairon CRDs -- `internal/kube.Client` only ever issues `PATCH`, never a full-object `PUT`.
- `controller.go`/`agent.go` no longer silently swallow a *secondary* status-patch failure (the follow-up write that records a reconcile error) -- both the primary and secondary failures are now logged.
- `go.mod` gained `golang.org/x/crypto` (bcrypt password hashing for `kairon-ui`'s new login) and `github.com/coder/websocket` (the VNC console relay; stdlib `net/http` has no WebSocket support) -- otherwise still a dependency-light module (Prometheus client + stdlib + these two additions).
- `web/package.json` gained `@novnc/novnc` (the browser VNC/RFB client the new Console view renders into a `<canvas>`).
- `kairon-node`'s VNC console listener no longer takes the whole node agent down if it can't bind its port (e.g. a port collision on a shared host) -- found via a real deployment, where this silently stopped all Machine reconciliation, not just the optional console feature. Fixed by checking the bind synchronously and logging-and-skipping on failure instead of canceling the process.
- Every listen port the Helm chart's workloads use is now a `values.yaml` setting, not a compiled-in default: `controller.healthPort` (8080) and `node.healthPort` (8081) join the already-configurable `migration.port`/`console.port`, and `ui.service.port` now also drives the container's actual internal `-listen` port, not just the Kubernetes Service. Prompted directly by a real port collision (`console.port`'s default 8090 was already in use by an unrelated Docker container on a real host).
- `scripts/must-gather.sh` was silently collecting each Kairon CRD's own schema object instead of any real Machine/migration/quota/etc. instances -- the same `kubectl get crd -o name` `TYPE/NAME`-vs-`resource.group` argument mixup found and fixed in `scripts/backup-crds.sh` (see above), present here since before this release. Verified fixed against a real cluster (a real `MachineQuota`, correctly captured after the fix).
- Fixed a real production bug: several `status.message`-shaped fields across `MachineStatus` and sibling structs were tagged `omitempty`, which RFC 7386 JSON merge-patch silently drops from the patch body once cleared back to `""` -- an *absent* key means "leave unchanged," not "clear," so a Machine/Migration/Snapshot that recovered from an error could never have its own status message cleared back to empty. Now covered by a direct regression test (`TestStatusMessageFieldsAlwaysSerialize`), found while building `internal/integration`'s upgrade/scale/failure-injection test suites.
- `internal/fluxvm.CreateWithVFIO`'s own Machine-to-FluxVM-request mapping was extracted into a shared `buildCreateRequest` helper, used by both the plain VM create path and sandbox creation, so the two can't drift apart on what a given spec field maps to.
- Corrected SECURITY.md/docs claims left stale by OIDC group-to-admin mapping: three sections still flatly stated an OIDC-authenticated username is never treated as an admin account, which stopped being true once `ui.oidc.adminGroups` shipped -- `handleExec`, `handleAgentPutFile`/`handleAgentGetFile`, and `handleConsoleTicket` all correctly grant admin (including password-reset, guest exec, and guest file access) to an OIDC session in a configured admin group via `Server.isAdminIdentity`; the docs just hadn't caught up.
- Fixed a real correctness bug: `MachineSet`'s `RollingUpdate` paced itself purely by replica *count*, not readiness -- a current-template replica counted as available capacity the instant its object existed, not once it actually became `Running`, so a rollout could delete an old-template replica before its intended replacement had actually come up. Now gated on `status.phase == "Running"`.
- Fixed a real bug in `kaironctl describe`/`delete`: both ignored the resource-kind argument entirely and always acted on `Machine`, regardless of which of the nine kinds `kaironctl get` already recognizes -- `kaironctl delete my-snapshot`, meant to delete a `MachineSnapshot`, would silently delete an unrelated same-named `Machine` instead if one happened to exist. Both now dispatch on the same resource-kind aliases `get` uses, disambiguated purely by positional-argument count, never by matching a name's text against the alias list.
- Fixed a real security-relevant bug: `issueConsoleTicket` discarded `crypto/rand.Read`'s result -- a failed read only guarantees a full unpredictable fill when it returns `nil`, so a failure could have left the ticket buffer partially or entirely zero, silently minting a predictable ticket that grants a live VNC/text console session. Now fails closed (`500`, no ticket issued) on a `rand.Read` error.
- Fixed a race: a `MachineSnapshotRestore` created even slightly before its `MachineSnapshot`/underlying `VolumeSnapshot` finished became permanently `Failed` and needed a manual delete-and-recreate, even though the snapshot went on to succeed moments later. Both "not ready yet" cases now park `Pending` and retry automatically instead of erroring, matching how the identically-shaped case in `reconcileVolumeSnapshots` was already handled elsewhere in the same file.
- Bounded that same grace period to also cover a `MachineSnapshotRestore` whose `spec.snapshotName` doesn't resolve to any `MachineSnapshot` at all (not just one that exists but isn't ready) -- previously failed permanently immediately, since there was no way to tell "will exist later" from "will never exist." Now parks `Pending` for up to 30 seconds (bounded by the restore object's own `creationTimestamp`) before falling back to `Failed`.
- Fixed a real leak: `NetworkSecurityGroup` deletion discarded `Flux.DeleteNetworkGroup`'s error entirely and removed the finalizer regardless, letting the Kubernetes object vanish while its FluxVM-side security group state stayed orphaned on a transient error -- with nothing left in the cluster to ever retry the deletion through. Now fails closed, the same posture `Agent.cleanup`'s own Machine-deletion path already has.
- Fixed the same leak shape for `MachineNetworkPolicy`'s own delete-time network-policy-reset path.
- Fixed a race: a Machine's FluxVM runtime could be deleted the instant `deletionTimestamp` was set with zero check for an in-flight `MachineMigration` still targeting it -- a live QEMU migration transfer runs asynchronously on the hypervisor side once started, so deleting the source mid-transfer raced `cleanup`'s `Flux.Delete` against that stream with no coordination and no path into `NeedsRecovery`, the mechanism that exists specifically to name this class of ambiguity. `reconcileMachine` now refuses to delete while a non-terminal migration still targets the Machine.
- Fixed a severe bug: `MachineSnapshot` had no finalizer at all, so deleting one while it held a Machine's guest filesystem frozen (`guest-fsfreeze-freeze`, via `kairon.zyvor.dev/quiesce-request`) removed the object with nothing left to ever clear that annotation -- since `kairon-node` only thaws in response to the annotation being cleared, this left the guest filesystem frozen *indefinitely*, every write blocked, with no object left in the cluster to even explain why. `MachineSnapshot` now carries a proper finalizer that requests a thaw on deletion and holds until `kairon-node` confirms it, before ever releasing the object.
- Fixed a real gap: a live migration that quiesces the source Machine's network (`NetworkMigrationQuiesce`/`Export`) but then doesn't commit -- blocked, unsupported mode, transfer never started, or (the common case) a transfer that fails or is cancelled mid-flight -- never resumed the source's network quiesce on any of those four exit paths, leaving it stuck quiesced indefinitely while the source stayed the live, running VM. All four non-commit exit points now call the matching resume.
- **Fixed four instances of the same "resource-leak on external-system state" bug shape**: a Machine's spec changes, or the Machine/owning object is deleted/stopped/halted, but code that registered state with an *external* system (FluxVM's own state, not Kubernetes') never told that system to update or clean up, leaking state indefinitely. (1) `reconcileServiceFabric` now prunes a stale Service Fabric backend on a membership/`guestIP` change, not only at delete/stop/halt -- diffed against a new, durable `status.appliedServiceFabricMemberships` (the field FluxVM itself has no query to reconstruct, so this is kairon-node's own ground truth) rather than current spec, and deregistered on the Machine's guest going away too. (2) A Machine's stale CSI volume is now pruned when `spec.volumes` resolves to a different one than what's currently attached. (3) A Machine's network policy is now reset back to `defaultAllow: true` the moment it drops out of a `MachineNetworkPolicy`'s selector, not only at the policy's own delete. (4) Most severe: deleting a `MachineSet` previously did nothing but skip past every owned Machine, forever -- since this project deliberately has no ownerReference/garbage-collection mechanism (Go-stdlib-only, no `client-go`), every Machine a deleted `MachineSet` had created kept running orphaned indefinitely, along with its live FluxVM VM, consumed quota, attached volumes, and network policy. `MachineSet` now carries a real finalizer (`model.FinalizerMachineSet`) that cascades deletion to every owned Machine, fails closed on the first delete error (finalizer stays, retried whole next tick), and only releases once a fresh listing confirms zero Machines remain. Each fix follows the same fail-closed design: an error during cleanup blocks finalizer removal or the new status write, so the previous, accurate state is retried whole next tick rather than silently losing track. See `docs/guides/machine-sets.md`'s "Deleting a MachineSet deletes its replicas too" section.
- Fixed a stale docs/UI-text bug found during the `MachineSet` cascade-delete fix above: the dashboard's own MachineSet delete confirmation dialog, and a nearby doc comment, both still claimed deletion "doesn't cascade" and leaves owned Machines running -- true when originally written, but no longer true once the fix above shipped. The confirm prompt now says explicitly that deleting cascades to every Machine the set created.
- **Fixed a real, silent data-loss bug**: `reconcileMachineSnapshotSchedules` generated each fired `MachineSnapshot`'s name from only the schedule name and a reconcile-tick timestamp computed once, outside the per-Machine loop -- any `MachineSnapshotSchedule` whose `spec.selector` matched more than one Machine therefore produced the *exact same object name* for every match on every fire. A real apiserver enforces per-namespace name uniqueness, so only the first Machine's `MachineSnapshot` actually got created each tick; every other match's create call failed with `409 AlreadyExists`, silently dropping snapshots for every Machine after the first one, on every single scheduled fire, since the day this feature shipped. Unnoticed because the fake `httptest` servers this reconciler's own unit tests run against don't enforce apiserver-style name uniqueness. Fixed by including the Machine's own name in the generated `MachineSnapshot` name; ownership/pruning logic already keys off a label and `spec.machineName`, not the object name, so this is a pure bugfix with no other behavior change.

# Kairon v0.4.0

Kairon v0.4.0 turns v0.3.0's secure migration *control plane* into a working live-migration *backend*, and adds the operational tooling (metrics, alerting, a concurrency quota, a web dashboard) needed to actually run it. No CRD version bump; every new field is additive.

## Added

- A real FluxVM-backed migration adapter (`cmd/kairon-migration-adapter-fluxvm`), implementing the destination/source adapter contract (`docs/migration-adapter.md`) against real FluxVM migration/QMP endpoints -- previously only a defined contract with a test-double stub (`cmd/kairon-migration-adapter-stub`).
- Per-migration migration network selection (`spec.migrationNetwork`) and adapter-side `-migration-network name=ip` address policy.
- Opt-in authenticated/encrypted migration data-plane transport (`migration.dataplaneTls`, adapter `-migration-data-tls`), with `MachineMigration.status.dataPlaneEncrypted` reporting whether a given migration's RAM/state stream was actually encrypted (distinct from the always-on mTLS control-plane RPCs). A loud startup warning logs from the adapter whenever data-plane TLS is disabled.
- Operator recovery commands for `NeedsRecovery` (`kaironctl recover`), with CRD schema for `spec.recovery`/`status.recovery`, and `docs/runbook-migration-failures.md` documenting the decision tree.
- `kairon-ui`: an optional web dashboard (Go backend in `cmd/kairon-ui` + `internal/uiapi`, a React/TypeScript SPA in `web/`) for Machines, Migrations, Snapshots, and operator-attested `NeedsRecovery` recovery. Static bearer-token auth, opt-in via `ui.enabled` in the Helm chart (first Service/Ingress in this chart).
- Prometheus metrics (`internal/metrics`) on `kairon-controller`'s existing health port: migration counts by phase, phase age, transfer/downtime duration histograms, completion counters, and a data-plane-encryption gauge. Example alert rules (`charts/kairon/alerts.yaml`), optionally rendered as a `PrometheusRule` via `metrics.prometheusRule.enabled`.
- `migration.maxConcurrentPerNode` / `migration.maxConcurrentCluster`: an opt-in per-node/cluster concurrency quota on non-terminal migrations, admitted through the existing `Blocked` phase.
- `internal/integration`: a CI-runnable test package driving the controller and node agent together through a real migration pipeline (Starting → Running → Cutover → Adopting → Succeeded, and the `NeedsRecovery` path), against one shared fake Kubernetes backend.
- `docs/runbook-multi-host-migration-test.md` and `docs/runbook-recovery-drill.md`: real two-host live-migration testing and a live `NeedsRecovery` drill, as runbooks and helper scripts.
- `systemd/kairon-migration-adapter-fluxvm.service` and `scripts/gen-migration-mtls-certs.sh`: closes a gap in `scripts/deploy-remote.sh`, which previously only supported installing the test-double adapter stub.
- Apache-2.0 SPDX headers across source and manifests; the project is now open-sourced under zyvor.dev.

## Changed

- `go.mod`'s `go` directive is now `1.27.1` (previously `1.23`); CI's `go-version` pins updated to match.
- `Dockerfile` gained a `ui` build target (a Node stage building `web/dist`, copied into the same distroless image as the Go binary) and its base Go image was bumped to `golang:1.27-bookworm`.
- CI gained a `web` job (typecheck/test/build the dashboard) and a fourth `container` build step for the `ui` image target.

## Runtime boundary

A real migration adapter now exists (see Added, above), but it is not installed automatically by `scripts/deploy-remote.sh` or the Helm chart today -- see `docs/runbook-multi-host-migration-test.md` for how to deploy and wire it up. Real two-host live migration and a live `NeedsRecovery` drill are documented as runbooks with helper scripts but have not yet been exercised against real hardware in this repository's own CI, which has no second host.

# Kairon v0.3.0

Kairon v0.3.0 replaces the provisional live-migration transport from v0.2 with a secure backend-neutral control plane.

## Added

- TLS 1.3 mutual-authentication node peer service on port 9443.
- Target-first `prepare -> transfer -> commit` migration protocol.
- Atomic per-node session journal with idempotency/conflict detection.
- Unix-socket migration adapter contract for VMM-specific implementation.
- Rollback/abort when source transfer fails.
- `NeedsRecovery` state for ambiguous post-transfer target commit failures.
- Target node `InternalIP` discovery from the Kubernetes Node API.
- Helm settings for migration TLS, state storage and optional adapter socket.

## Changed

- `MachineMigration.spec.destination` was removed. Users select only a target node.
- `auto` uses cold migration until cluster-wide live-backend capability discovery exists.
- Live status uses backend-neutral `sessionID`, `transferID`, `transferPhase`, and `backend` fields.
- The node RBAC role can read Node addresses for peer discovery.

## Removed

- Unverified FluxVM `/migration/start`, `/migration/status`, and `/migration/cancel` client calls.
- User-provided raw `tcp:host:port` migration transport.

## Runtime boundary

The current FluxVM source tree does not expose a verified migration/QMP API. Therefore Kairon's secure orchestration is implemented and tested, but real VM memory-state live transfer requires a migration adapter. Without one, live migration is blocked before source transfer; cold migration is unaffected.

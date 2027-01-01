# Unreleased

- **Stricter image import.** kairon-node validates OVA archives and disk headers before handing them to FluxVM; a self-contained `monolithicSparse` or `streamOptimized` VMDK is accepted, text descriptors and delta disks are refused ([guide](docs/guides/machine-image-import.md#backing-files-are-refused)).

## New

- `kaironctl discard-hibernation NAME` throws away a hibernated Machine's saved memory so that it boots from disk, and
  `kaironctl rearm-health-restarts NAME` lets the health restart policy restart a Machine again after it gave up. Both
  were dashboard buttons that needed `kubectl annotate` on the command line; "Show command" now prints these.

## Fixes

- `kaironctl`: global flags work before the action of every command, for example `kaironctl -n NS backup create M`
  (it failed with `unknown backup action "--namespace"`), `--color never backup list` and `-n NS import kubevirt`.
- `kaironctl get -A` columns line up across namespaces, and the not-enforced quota and Machine error lines name the
  namespace.
- `kaironctl get -lapp=web` is accepted without a space.
- Dashboard: a malformed Machine or migration link shows "Page not found" instead of an error from a wrong address,
  and switching namespace closes the old namespace's migration detail.
- Dashboard, Topology: a node whose status could not be read (for example by a namespace-scoped account, which may not
  list nodes) is shown as "Status unknown" with the reason, no longer as "Not ready". The migration confirmation is
  laid out as readable text with its buttons beside it.
- Dashboard: `#/migrations/<namespace>/<name>` opens that migration, and choosing a row puts its link in the address bar.
- Dashboard: a `viewer` account is no longer offered controls that the server refuses. An admin account with the
  `viewer` role keeps its controls, as the server does not limit it.
- `kaironctl migrate` fails for a Machine that does not exist, and refuses a cold or auto migration of a Machine whose
  root disk exists only on its node instead of creating one the controller leaves `Blocked`.
- `kaironctl get` accepts `-A`/`--all-namespaces` and `-l`; `get quotas` has an `ENFORCED` column and says why a quota
  is not enforced.
- `kaironctl <command> <unknown-subcommand>` exits non-zero instead of printing help and exiting 0.
- The hint after a missing node points to `kaironctl get nodes`.
- A fleet resource without a `spec` is rejected with "spec is required" instead of "EOF".
- `kaironctl doctor` and `selftest` no longer say installed CRDs have every field when no Kairon CRD is installed.

# Kairon v0.11.1 (2026-12-26)

A patch release with fixes for the shared dashboard token, `kaironctl agent audit-verify` and several dashboard and
status problems.

## Upgrading

- There are no CRD, RBAC or chart template changes since v0.11.0.
- Upgrade with `kaironctl upgrade`, or with `helm upgrade ... --version 0.11.1 --reset-then-reuse-values`
  ([guide](docs/getting-started.md#upgrade-rollback-and-node-drains)).
- **Shared dashboard token on v0.10.13, v0.10.14 and v0.11.0:** `kairon-ui` in these versions ignores
  `$KAIRON_UI_TOKEN`. Upgrading to v0.11.1 fixes it. If you have to stay on an affected version, use the
  [workaround](docs/getting-started.md#upgrade-rollback-and-node-drains):

  ```bash
  kubectl -n kairon-system patch deploy kairon-ui --type=json \
    -p '[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"-token=$(KAIRON_UI_TOKEN)"}]'
  ```

## Fixes

- `kairon-ui` reads the shared token from `$KAIRON_UI_TOKEN` again. In v0.10.13, v0.10.14 and v0.11.0 it did not, so
  `ui.token`, `ui.existingSecret` and `deploy/ui.yaml` did not work. An explicit `-token` still wins.
- `kaironctl agent audit-verify` fails on a missing log. A deleted log or a mistyped `--file` printed
  `audit log ok: 0 records` and exited 0; it now exits non-zero, also for the default path before any write has
  been logged.
- The dashboard no longer offers "Stop and migrate" for a cold or auto migration that the controller would leave
  `Blocked` because the Machine's root disk is only on its node.
- A Machine waiting for capacity now reaches "Needs attention" on a busy cluster. A condition's `lastTransitionTime`
  moves when its Status or Reason changes, no longer when only its Message does.
- Snapshot schedules show the daily time of a `dailyAt` schedule, and "pending" rather than a year-1 date before the
  first run. `status.lastRunTime` and `status.nextRunTime` are left out until then.
- The Quotas page marks a quota with `Valid=False` or one that cannot be read as not enforced, with the reason.

## Not tested

The fixes are covered by automated tests (unit, dashboard and kind). None of them was run against real VMs, and the
published v0.11.1 chart and images have not been installed on a host.

# Kairon v0.11.0 (2026-12-26)

The release after v0.10.14: Pods and Machines share node capacity, live migration is safer, bridged Machines can have a static IP, nodes can
overcommit CPU, and several opt-in and experimental features are added.

## Security fixes

[GHSA-r3mw-q9g9-vrxj](https://github.com/zyvorai/zyvor-kairon/security/advisories/GHSA-r3mw-q9g9-vrxj): a namespace
could run more Machines than its `MachineQuota` allows, and a node could be overcommitted, in two ways:

- stopping a Machine, creating another in its place and starting the first one again;
- creating a Machine with `spec.nodeName` already set, which skipped placement.

A Machine in either state now has to fit its quota and its node before it starts, and `kairon-node` waits for both.
While the quota has no room, the Machine reports `Ready=False` with reason `QuotaBlocked`. For node capacity,
`kairon-controller` records the answer in the new field `status.restart`, so **apply the CRDs first**: without them the
field is dropped and stopped or preassigned Machines never start. Then upgrade `kairon-controller`, then `kairon-node`.
Starts wait while the controller is down ([guide](docs/guides/machine-quotas.md#starting-a-powered-off-machine)).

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

## Known issues

Found in a v0.10.11 pre-release single-node test and not re-tested since:

- **Backing up a running VM can fail and leave the guest hung.** A running VM with 1.5 GiB of memory failed to back up in both of two attempts on a host with a slow disk (fsync p99 326 ms), with FluxVM QMP timeouts. After the second attempt the guest stayed hung while Kairon still showed the Machine `Running` and `Ready`; `kaironctl restart` recovered it with its data intact. Backup and restore passed on a halted VM and on a running 768 MiB VM. Do not take `Running`/`Ready` as proof that the guest responds after a failed backup.
- **The default `user` network blocks guest outbound traffic** with a current FluxVM until the Machine has an [egress policy](docs/guides/machine-egress.md) (`spec.network.egress`). cloud-init `packages` then fail inside the guest while the Machine shows `Running`, and forwarded ports answer only on the node itself.
- **Cloning a `Halted` Machine can exceed the wait time** on a slow disk; in the last test the data arrived later. Export and clone of a halted Machine need `node.diskDirs` on a Helm install.
- **Failed in a single-node VM drill on `main` on 2026-12-05** (106 checks passed, 20 failed; the causes are not all diagnosed, and some may come from the test host or the drill scripts): the graphical console and `vnc screenshot` (`kairon-node` got `permission denied` on FluxVM's VNC socket); the text console (the FluxVM WebSocket handshake answered 400); hot-adding a CPU from 2 to 3 (the self-test's hot-add from 1 to 2 passes); booting a Machine from a PVC volume, and with it the PVC hot-attach checks; starting with a CD-ROM attached; `machineset history`. `guestfs` needs libguestfs on the node, which the image does not include.
- **`scripts/deploy-remote.sh` does not give the services it installs access to a cluster.** On a fresh k3s host they keep restarting with `kubernetes endpoint not configured` and `--self-test` fails unless you also pass `--apply-crds --apply-rbac` and `--kube-url`, `--kube-token` and `--kube-ca`.
- **`spec.network.staticNetwork: true` on a `tap` network with `netns: true` does not work:** in the test the guest sent traffic from `0.0.0.0` and had only a link-local static address. The same network with DHCP passed.

Known before that test:

- An incremental S3 backup that a synthetic full was built from cannot be restored once an earlier backup of its chain is deleted, although it still shows `Succeeded`. Restore the synthetic full, which holds the same point ([guide](docs/guides/machine-backup-incremental.md)).

- The shipped `KaironMigrationDataPlaneUnencrypted` alert selects `kairon_migration_dataplane_encrypted{phase=~"Starting|Running"}`, but the metric has only `namespace` and `name` labels, so the alert cannot match.

Notes for earlier releases are in this file's git history.

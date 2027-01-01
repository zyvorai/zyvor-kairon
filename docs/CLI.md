---
sidebar_position: 5
title: CLI
---

# CLI (`kaironctl` / `kubectl kairon`)

`kaironctl` is a [Cobra](https://github.com/spf13/cobra)-based CLI with Cilium-style colored tables, emoji progress for install/uninstall, and hierarchical help.

Commands that talk to `kairon-ui` (image upload, network capture, guest operations) call the routes in the [kairon-ui API reference](guides/kairon-ui-api.md).

**Dependency exception:** the CLI embeds the Helm chart (`go:embed`) and drives install/upgrade/uninstall through `helm.sh/helm/v3`. `kairon-controller` and `kairon-node` remain Go-stdlib-only — see [DEPENDENCIES.md](DEPENDENCIES.md).

```bash
kaironctl --help
kaironctl install --help
```

Global flags: `-n/--namespace`, `--kubeconfig PATH`, `--context NAME` (see [Meta](#meta) for cluster selection) and `--color=auto|always|never` (also respects `NO_COLOR`). Helm-backed commands (`install`, `upgrade`, `uninstall`, `status`, `config`, `history`, `rollback`, `doctor`, `sysdump`) default `--namespace` to `kairon-system`.

## Install via Krew

`kubectl krew install kairon` (the default, public index) does **not** work today. Getting that command to work requires a pull request to [kubernetes-sigs/krew-index](https://github.com/kubernetes-sigs/krew-index); this repository does not open that PR. The steps, the licence caveat, and an optional krew-release-bot hook are in [Releasing](RELEASING.md#public-krew-index). Until a manifest is merged there, install from this repo's custom index, from a release's manifest and archive, or from a local package.

### Custom index (this repository)

The repository is a Krew custom index (`plugins/` at the repo root). `plugins/kairon.yaml` points at the `v0.11.1` release archives:

```bash
kubectl krew index add kairon https://github.com/zyvorai/zyvor-kairon.git
kubectl krew update
kubectl krew install kairon/kairon
kubectl kairon version
```

`kubectl krew install kairon` (no `kairon/` prefix) still talks to the public default index and will keep failing until the krew-index PR is merged. A maintainer syncs `plugins/kairon.yaml` after each release (`./scripts/krew-index-sync.sh vX.Y.Z` or a copy of the release asset).

### Install from a release asset

Each release attaches the plugin archives (`kairon_{darwin,linux}_{amd64,arm64}.tar.gz`) and a manifest with their checksums (`kairon.yaml`); install from those:

```bash
V=v0.11.1
curl -fsSLO https://github.com/zyvorai/zyvor-kairon/releases/download/$V/kairon.yaml
curl -fsSLO https://github.com/zyvorai/zyvor-kairon/releases/download/$V/kairon_linux_amd64.tar.gz   # or darwin / arm64
kubectl krew install --manifest=kairon.yaml --archive=kairon_linux_amd64.tar.gz
kubectl kairon version
```

(These commands have not been run against the published v0.11.1 assets.) You can also skip Krew: the `kaironctl-linux-{amd64,arm64}` binaries on the same release page are the same command tree.

### Local packaging test

```bash
make krew-package
kubectl krew install --manifest=dist/krew/kairon.yaml \
  --archive=dist/krew/kairon_$(uname -s | tr A-Z a-z)_$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/').tar.gz

kubectl kairon version
kubectl kairon install --dry-run
```

The archives contain `kubectl-kairon` and `LICENSE` (linux and darwin, amd64 and arm64; Windows is not packaged). Manifest template (placeholder checksums; `make krew-package` and the release workflow write version, `/releases/download/vX.Y.Z/` URLs and checksums into `dist/krew/kairon.yaml`, so the template's version is not what you install and the release's `kairon.yaml` is the manifest to use): [`deploy/krew/kairon.yaml`](https://github.com/zyvorai/zyvor-kairon/blob/main/deploy/krew/kairon.yaml). Packaging script: [`scripts/krew-package.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/krew-package.sh). Optional krew-release-bot template, used only after a public-index entry exists: [`deploy/krew/kairon.krew.yaml`](https://github.com/zyvorai/zyvor-kairon/blob/main/deploy/krew/kairon.krew.yaml).

## Lifecycle (embedded Helm SDK)

No separate `helm` binary or `./charts/kairon` checkout required by default — the chart is baked into the binary. Pass `--helm-cli` to shell out to Helm 3 on `$PATH`, or `--chart PATH` / `$KAIRON_CHART` for a filesystem chart.

```text
kaironctl install [--chart embedded|PATH|oci://REF] [--version V] [--profile evaluation|production]
                 [--namespace kairon-system] [--set k=v] [-f values.yaml]
                 [--wait] [--timeout 5m] [--dry-run] [--helm-cli]
                 [--helm-release-name kairon] [--create-namespace]
kaironctl upgrade  [same chart/profile/set/values/wait flags as install]
                 [--reset-values | --reuse-values] [--check]
kaironctl config view [--all] [-o yaml|json]
kaironctl config get KEY [-o yaml|json]   # dotted path, e.g. ui.enabled
kaironctl config set KEY=VALUE [KEY=VALUE...] [--chart PATH] [--wait] [--timeout 5m] [--dry-run] [--helm-cli]
kaironctl config unset KEY [KEY...] [same flags as config set]
kaironctl history [-o table|json|yaml]
kaironctl rollback [REVISION] [--wait] [--timeout 5m] [--dry-run]
kaironctl uninstall [--namespace kairon-system] [--force] [--wait] [--timeout 5m] [--dry-run] [--helm-cli]
kaironctl status [--namespace kairon-system] [--wait] [--timeout 5m] [--interactive] [-o json|yaml]
kaironctl version [--server] [-o text|json|yaml]
```

- **`upgrade` applies the chart's CRDs first.** Helm never upgrades `crds/`, so `kaironctl upgrade` (and a re-run of `install` against an existing release, and `config set`/`unset`) creates or three-way-patches every CRD in the chart before upgrading the release. `--dry-run` applies nothing, and neither does `--helm-cli` (which shells out to Helm), so apply the CRDs yourself in that mode. It does not remove CRDs and `rollback` does not downgrade them.
- **`upgrade` keeps your settings.** It reuses the values the release was last installed with (Helm's reset-then-reuse: the new chart's defaults, then your previous overrides, then this call's `--set`/`-f`). `--reset-values` restores the old reset-to-defaults behaviour; `--reuse-values` reuses the previous computed values verbatim. `install` re-runs keep Helm's reset semantics. `--dry-run` renders offline, so it cannot show previously stored values.
- **`config set`/`unset`** change single values through an in-place upgrade. They refuse when the chart this binary would apply is not the chart version the release runs; run `kaironctl upgrade` first.
- **`--profile production`** layers the chart's `values-production.yaml` under your `-f` and `--set`. Rollback restores the chart and values of a revision; it does not downgrade CRDs already applied.
- **`--chart oci://ghcr.io/zyvorai/charts/kairon --version 0.11.1`** installs the published chart; image tags default to `v` plus the chart's `appVersion`, so the chart version selects the images. Upgrading with `kaironctl` applies that chart's CRDs; with plain Helm, apply them yourself first ([CRD versioning](guides/crd-versioning.md#upgrading-an-existing-cluster)).
- **`ui.auth.users` seeds only on first install.** A `helm upgrade` or `kaironctl upgrade`/`config set` keeps the accounts already stored in the `kairon-ui-users` Secret (operators change their own passwords at runtime), so editing `ui.auth.users` afterwards has no effect; see [the dashboard guide](guides/kairon-ui-dashboard.md#adding-or-changing-operators-after-install).
- **Dry runs.** `upgrade --dry-run` (and `install --dry-run`) renders the chart and ends with `dry run: no changes applied`; it never prints `Kairon upgrade complete` or the selftest hint. `rollback --dry-run` prints `dry run: would roll back to revision N (nothing changed)`. `rollback REVISION` must be a whole positive number (`2abc` is rejected).
- **`upgrade --check`** compares the installed chart, the chart this kaironctl would apply and the latest published release (GitHub, or `KAIRON_RELEASE_API`), prints the CRD-first reminder when a minor version is crossed, and changes nothing.
- **`config view`** prints the values you supplied; `--all` adds the chart defaults (computed values). **`config get`** reads one dotted path from the computed values. **`history`** lists the release revisions and **`rollback`** returns to `REVISION` (the previous one when omitted).
- **`status`** shows the release and exits non-zero while the control plane is not ready (with `--wait`, until it is or the timeout expires). **`version`** prints only the client version; `--server` adds the Helm release and the controller, node and UI images.

`uninstall` refuses while any Machine objects still exist unless `--force` is set. It names the release and namespace and asks `[y/N]` on a terminal; without a terminal on stdin it refuses unless `--yes` (`-y`) is given. What stays: CRDs (and so every Machine and other Kairon object), PersistentVolumeClaims and the namespace. `uninstall --dry-run` changes nothing and, unlike before, still lists the Machines and prints a warning when the real run would refuse without `--force`. `--dry-run` on install renders manifests offline (no cluster needed).

## Diagnostics

```text
kaironctl doctor [--pre-install | --telecom [--node-ssh TARGET|local [--node NAME]]] [--strict] [-o json|yaml]
kaironctl selftest [--profile quick|standard|full] [--only IDS] [--skip IDS] [--list] [--no-vm] [--expose-network]
                 [--image PATH | --image-url URL --image-digest sha256:...] [--bridge NAME] [--pvc NAME]
                 [--ui-url URL] [--keep] [--cleanup [--yes] [--test-namespace NS]] [--strict] [--log-file PATH] [-o json]
                 # boots a CirrOS VM and checks it end to end: guides/selftest.md
                 # --cleanup lists the self-test Machines (cluster-wide), then needs --yes or an interactive yes; --test-namespace NS limits it to NS and skips the question
                 # give the dashboard token as KAIRON_UI_TOKEN; --ui-token works but warns (argv is visible to other users)
kaironctl connectivity test [-n kairon-system] [--timeout 30s] [-o json|yaml]
kaironctl connectivity test --machine --image PATH [--test-namespace default] [--cpu 1] [--memory 512Mi]
                 [--backend qemu] [--network user] [--machine-timeout 3m] [--keep]
kaironctl logs controller|node|ui|csi-node|csi-controller [--node N] [--pod P] [-c C] [--tail N] [--since 15m] [--previous] [-f]
kaironctl events [-n NS | -A] [--warnings] [-w] [--limit N] [-o json|yaml]   # default: the current namespace (default); -n kairon-system for controller events
kaironctl audit [-n NS] [--machine NAME] [--since 24h] [--limit 50] [-o table|json|yaml]
kaironctl sysdump [--file FILE] [--tail N] [--no-logs] [--no-crs]
kaironctl diagnose machine NAME [--deep [--pcap 10s] [--pcap-filter F] [--memory-dump] [--no-redact] [--log-lines N] [--file FILE] [--timeout 20m]] [-o json|yaml]
kaironctl diagnose memory-dump MACHINE TOKEN [--file FILE]
```

- **`doctor`** is read-only and prints a hint for every problem: API server, capable nodes (`kairon.zyvor.dev/capable=true`), the 27 core CRDs (present, `v1` storage), the Helm release, controller / node agent / dashboard workloads with `/readyz` probed on every pod through the API server proxy, the admission webhook (CA bundle, `failurePolicy`) and migrations parked in `NeedsRecovery`. When a node looks like it runs on AWS, Google Cloud or Azure (from `spec.providerID` and the `eks.amazonaws.com/*`, `cloud.google.com/gke-*` and `kubernetes.azure.com/*` labels) it also prints `Cloud provider`, a `Cloud node NAME` line per capable node (provider, `node.kubernetes.io/instance-type`, zone, whether the `kairon.zyvor.dev/kvm=true` pool label is set) and warns when no node is capable or none carries the pool label; it never probes `/dev/kvm` (the node agent does not publish it), see [`guides/cloud-deployment.md`](guides/cloud-deployment.md). It exits non-zero on any failure (`--strict`: on warnings too, and then `healthy` in `-o json` is false when there are warnings). `--pre-install` runs only the checks that apply before Kairon exists. `--telecom` (opt-in, not with `--pre-install`) adds per-node telecom-readiness checks read only from NodeTopology, Node labels and Machines: `numaBinding`, the `pinnable-cpus` label against the node's NUMA CPUs, 2Mi/1Gi hugepages per NUMA node, allocatable SR-IOV VFs, NICs and GPUs, and Machines using `spec.devices` or `spec.topology`. Besides `ok`/`warn`/`fail`/`skip` it prints `info` lines (counted separately, never failing). The API cannot see the kernel command line (`isolcpus`, `nohz_full`, IOMMU), a real-time kernel or PTP, and an `info` line says so. `--node-ssh TARGET` (or `local` on the node itself) also reads the node's host with the system `ssh -o BatchMode=yes` (read-only: `/proc/cmdline`, `/sys` hugepages, IOMMU groups, cpufreq governor, `/dev/ptp*`) and warns, never fails, on: no `isolcpus`/`nohz_full`, or `pinnable-cpus` CPUs missing from `isolcpus`, `nohz_full` or `rcu_nocbs`; no IOMMU groups; no 1Gi hugepages; a governor other than `performance`; no `/dev/ptp*`. The RT kernel is reported as `info`. `--node NAME` says which capable node that host is and is required when there is more than one. See [`telecom-qualification.md`](telecom-qualification.md).
- **`connectivity test`** requests `/healthz` and `/readyz` of every Kairon pod (and the dashboard Service) through the API server, so it needs no port-forward. It does not exercise live migration. It exits non-zero with "nothing was probed" when no pod with a health port was found (for example a systemd install, or a wrong `-n`); with `--machine`, zero probes is accepted and the Machine lifecycle is the verdict. With `--machine --image PATH` it also runs an opt-in, **disruptive** end-to-end check: create a small Machine labelled `kairon.zyvor.dev/connectivity-test=true`, wait for `Running`, delete it and wait for the deletion. It schedules a real VM and counts against quotas; the Machine is deleted even when the check fails (`--keep` leaves it). `spec.ttlSeconds` is set as a best-effort safety net that FluxVM enforces on the node, so look for leftovers with `kaironctl get machines --selector kairon.zyvor.dev/connectivity-test=true`.
- **`audit`** is a read-only summary of the MachineMigrations the API server still holds: a count per phase, then one line per migration, newest first (age, Machine, strategy, phase, source and target node, downtime, last message). It covers every namespace unless `-n` is given; `--since` filters by creation time, `--machine` narrows to one Machine and `--limit` caps the lines (the counts always cover every match). Deleted migrations are not shown, so it is a view of current objects, not a durable audit trail. A failed list (for example the MachineMigration CRD is not installed) is an error, not "no migrations". `-o json|yaml` emits the counts and entries.
- **`logs`** streams every pod of a component; with several pods (the node agent runs one per node) lines are prefixed with the pod name. A pod whose log cannot be opened, or whose stream ends with a read error (a line over 1 MiB), is reported by name and the command exits non-zero; the other pods' logs are still printed.
- **`events`** applies `--warnings` before `--limit` (`--warnings --limit 5` is the newest five warnings), and `-o json` with no events prints `[]`.
- **Binary/systemd installs** (`scripts/deploy-remote.sh`) have no controller Deployment or node DaemonSet in the namespace, so `doctor` reports those components as warnings ("cannot verify from the API", with a `systemctl status` hint) rather than failures, and `connectivity test` skips pod probes. Machine lifecycle Events (`PhaseRunning`, `PhaseStopped`, ...) are recorded in the Machine's own namespace: read them with `kaironctl events -n <namespace>` or `-A`.
- **`sysdump`** writes a tar.gz with Helm values and manifest, workload and pod specs, events, nodes, Kairon resources, doctor output and recent logs. Values under credential-like keys, Secret data, container env values whose name looks secret, and Machine `spec.cloudInit` are replaced or omitted, and Secret documents are dropped from the manifest. Events are redacted like the other objects; keys named authorization, bearer or ending in `key`, URL userinfo (`https://user:pw@host`) and `Bearer` tokens in text are masked too. Pod logs are included as written; review the bundle before sharing. When sections could not be collected it lists each one and ends with an "N section(s) missing" warning (also in the bundle's README.txt). It never overwrites an existing file.
- **`diagnose machine`** prints the Machine's ranked causes and, when it is stuck, `why` (also printed by `describe machine|migration|snapshot`; see [guides/dashboard-operations.md](guides/dashboard-operations.md#why-is-it-stuck)). With `--deep` it writes an incident bundle: the Machine, its events, migrations, Node and NodeTopology, plus FluxVM's bundle from the node (QMP state, cgroup and pressure, console log, dataplane, optional pcap) fetched through kairon-ui. `--memory-dump` also dumps guest memory on the node (QEMU; pauses the guest); `diagnose memory-dump` downloads it and checks its sha256. Needs `KAIRON_UI_URL` and an administrator token; secrets are redacted unless `--no-redact`. See [guides/machine-incident-bundle.md](guides/machine-incident-bundle.md).

## Dashboard

```text
kaironctl ui [--port N] [--no-open] [-n kairon-system] [--service kairon-ui] [--service-port 18082] [--backend-http]
```

```text
kaironctl ui reset-password [-n kairon-system]
```

Sets a new random password for the dashboard's built-in `admin` account in the `kairon-ui-session` Secret, restarts `kairon-ui` and prints the password once; it is never logged. A saved copy in `~/kairon-dashboard-credentials.txt` is updated if it exists. It refuses installs that have no built-in admin (named users, token or SSO). `kaironctl install` itself prints the generated password once, at the end of a first install, and saves that file with mode 0600.

Starts a proxy on `127.0.0.1` that forwards to the `kairon-ui` Service through the Kubernetes API server and opens it in a browser. No port-forward, Ingress or cluster-internal address is needed, and your kubeconfig credentials never reach the browser. The proxy is confined to that one Service path and refuses requests whose `Host` is not the loopback address; the dashboard still requires its own sign-in ([dashboard guide](guides/kairon-ui-dashboard.md)).

## Resources & power

```text
kaironctl get [machines|migrations|snapshots|restores|quotas|budgets|machinesets|machinepools|machineclaims|instancetypes|clusterinstancetypes|preferences|clusterpreferences|migrationpolicies|snapshotschedules|networkpolicies|securitygroups|backups|backuprestores|protectionplans|macnetworks|nodes|nodetopologies|acceleratorprofiles|machineimages|workloadcontainments|autoscalers|balancepolicies|haprofiles|actionapprovals|backupgroups|importplans|recoveryplans|nodefencerequests|networkclaims|machinevirtualnetworks|templateclaims|templateversions|usageledgers] [NAME... | -l k=v] [-A] [-o json|yaml|name|wide]
kaironctl describe [RESOURCE] NAME   # machine: adds an elastic-memory line from status.memory
kaironctl create [machine] NAME --image PATH [--cpu N] [--memory SIZE] [--backend qemu|…]
kaironctl create NAME --image PATH --cpu-pinning [--hugepages --hugepage-size 2Mi|1Gi] [--topology-policy none|best-effort|restricted|single-numa-node] [--device class=nic,count=2,vf,same-numa]...   # spec.topology, spec.devices; see guides/machine-topology.md
                 [--forward hostPort:guestPort[/proto]] [--hostname NAME] [--user NAME]
                 [--ssh-key KEY] [--package PKG] [--runcmd CMD] [--priority N]
                 [--instance-type NAME [--cluster-instance-type]] [--preference NAME [--cluster-preference]]
                 [--idle-timeout 10m] [--idle-action Pause|Hibernate|Halt|Stop|Delete] [--max-lifetime 24h]
                 [--wake-on-connect]   # spec.lifecycle, see guides/agent-sandboxes.md
                 [--dry-run] [-o yaml|json]   # every create kind; --dry-run prints and needs no cluster
kaironctl create machineset|machinepool|instancetype|migrationpolicy|snapshotschedule|quota|budget|networkpolicy|securitygroup NAME …
kaironctl create machinepool NAME --image PATH [--replicas N] [--warm-power-state Running|Paused] [--warmup 30s]
kaironctl create clone SOURCE [--name NEW] [--label-filter GLOB]... [--annotation-filter GLOB]... [--wait 5m | --no-wait]
kaironctl expand (MACHINE | -f FILE|-) [-o yaml|json]   # spec with instance type and preference applied
kaironctl create snapshotschedule NAME --selector k=v (--interval-seconds N | --daily-at HH:MM)
                 [--jitter-seconds N] [--max-age-seconds N]   # exactly one of interval / daily-at
kaironctl delete [RESOURCE] NAME [--dry-run] [--yes]   # a Machine asks first; --yes without a terminal
                    # Machine and snapshot --dry-run (and the question, and stop/halt/restart/evacuate --dry-run) list what
                    # would be affected; see guides/dashboard-operations.md#blast-radius-preview
kaironctl delete RESOURCE --selector k=v [--dry-run] [--yes]   # tries every match, prints a summary, exits 1 if any failed
kaironctl edit [machine|machineset|migrationpolicy|snapshotschedule|quota|budget|networkpolicy|securitygroup] NAME …
kaironctl scale machineset NAME --replicas N [--dry-run]
kaironctl scale machineset --selector k=v --replicas N [--dry-run] [--yes]   # bulk to 0 asks first
kaironctl scale machinepool NAME --replicas N [--dry-run]
kaironctl machineset history NAME [-n NS] [-o json|yaml]   # current/previous template hash and whether a copy is stored
kaironctl machineset rollback NAME [-n NS] [--dry-run]   # restore the previous spec.template; see guides/machineset-history.md
kaironctl machineset status NAME [-n NS] [-o json|yaml]    # replica counts and Progressing/Available/ReplicaFailure/Paused/ScaleDownBlocked; see guides/machineset-conditions.md
kaironctl import ova SOURCE [--url URL] [--name NAME] [--sha256 DIGEST] [--no-repair] [--dry-run] [create flags]
                    # multi-VM OVF: prints one Machine per VM as multi-doc YAML (no create), warnings on stderr; see guides/migrate-from-vmware.md
kaironctl import preflight SOURCE [-o table|json|yaml] [--strict] [--firmware bios|efi] [--from-json PATH] [--audit] [--audit-scope SCOPE] [--audit-rules FILE] [--audit-waivers FILE]
                    # offline GuestKit doctor + OVF/format checks; exit 1 on FAIL (--strict: on WARN too)
kaironctl import kubevirt FILE... [--namespace NS] [-o yaml|json] [--strict]   # offline; FILE - reads stdin
kaironctl export kubevirt FILE... [--namespace NS] [-o yaml|json] [--strict]   # offline; Machine to KubeVirt VirtualMachine; FILE - reads stdin
kaironctl claim POOL [NAME] [--label k=v] [--retain] [--ttl 1h] [--allow-fqdn H] [--allow-sni N] [--allow-cidr C] [--allow-port P] [--allow-dns N] [--allow-icmp] [--wait 60s | --no-wait]
kaironctl fork MACHINE [--count N] [--prefix P] [--identity unique|best-effort|preserve] [--wait 60s | --no-wait]   # --count 1-32; --wait is how long to wait for the children to run; see guides/machine-fork.md
kaironctl start|stop|pause|resume|halt|hibernate MACHINE [--dry-run]   # hibernate: guides/machine-hibernate.md; refused on a Stopped or Halted Machine (start it first)
kaironctl start MACHINE --paused                          # boot, then pause at once
kaironctl edit machine NAME --hibernate=true|false        # powerState Hibernated, or resume a hibernated Machine
kaironctl edit machine NAME --extend-lifetime 2h | --keep-forever   # move or remove the expiry; see guides/agent-sandboxes.md#max-lifetime
kaironctl freeze MACHINE [--unfreeze-timeout 5m] [--no-wait]   # guest filesystems; kairon-node auto-thaws
kaironctl unfreeze MACHINE [--no-wait]
kaironctl stop|halt MACHINE [--grace-period N | --force]   # N seconds for the guest to power off first (guest agent)
kaironctl restart|reset MACHINE [--dry-run]               # power-cycle a Running Machine on the same node
kaironctl soft-reboot MACHINE [--dry-run]                   # guest OS reboots itself (Running + guest agent, admin); reports "requested"
kaironctl discard-hibernation MACHINE [--yes] [--dry-run]    # drop saved memory, boot from disk at the next start; asks first; guides/machine-hibernate.md
kaironctl rearm-health-restarts MACHINE [--dry-run]          # let health probes restart it again after maxRestarts; guides/machine-health-probes.md
kaironctl wait MACHINE [--for phase=Running|ip|agent|ssh[=PORT]|port=PORT|delete] [--timeout 5m] [--interval D]
kaironctl expose MACHINE --port P [--target-port T] [--type ClusterIP|NodePort|LoadBalancer] [--name N] [--protocol TCP|UDP|SCTP] [--node-port N] [--dry-run] [--force] [-o json|yaml]
kaironctl expose --selector K=V[,K=V] --name N --port P [the same flags]
kaironctl console MACHINE [--log FILE] [--no-frame]       # Ctrl+] detaches
kaironctl vnc MACHINE [--proxy-only] [--address 127.0.0.1] [--port N]
kaironctl vnc screenshot MACHINE [--file FILE.png] [--timeout 30s]
kaironctl guestfs MACHINE [--rw]                          # guestfish on the disk; admin; --rw needs Halted
kaironctl cdrom list MACHINE
kaironctl cdrom insert MACHINE NAME (--image ISO-IMAGE | --url URL --sha256 HEX)   # Stopped Machines only
kaironctl cdrom eject MACHINE NAME                        # "eject requested"; kairon-node ejects it
kaironctl objectgraph MACHINE [-o tree|json|yaml|dot]
kaironctl permitted-devices [NODE] [-o table|json|yaml]
kaironctl adm log-verbosity [--component controller|ui|node|all] [--node N] [--level debug|info|warn|error | --reset] [-o json|yaml]
kaironctl export manifest MACHINE [-o yaml|json] [--keep-node]
kaironctl open MACHINE [--print]                          # dashboard inspector (KAIRON_UI_URL)
kaironctl disk attach|detach MACHINE NAME [--claim PVC] [--dry-run] [--wait [--timeout 2m]]   # "requested"; --wait polls status.attachedDisks; see guides/machine-hotplug.md
kaironctl disk list MACHINE [-o json|yaml]
kaironctl nic add|remove MACHINE NAME [--bridge BR] [--mac MAC] [--dry-run] [--wait [--timeout 2m]]   # --wait polls status.attachedInterfaces
kaironctl nic list MACHINE [-o json|yaml]
kaironctl port-forward MACHINE [LOCAL:]REMOTE [--address 127.0.0.1] [--stdio]   # guides/machine-port-forward.md
kaironctl ssh [USER@]MACHINE [-p PORT] [-- SSH-ARGS...]
kaironctl scp [-r] [-P PORT] SRC... DST   # remote operands: [USER@]MACHINE:PATH
kaironctl top [machines|nodes] [--selector k=v] [-o json|yaml]
kaironctl trigger snapshotschedule NAME                    # "requested"; see status with get snapshotschedule NAME
kaironctl network status MACHINE [--flows] [--drop-reasons] [--limit N]   # exits non-zero when the dataplane is not attached
kaironctl network policies [-o json|yaml]   # same as get networkpolicies
kaironctl network flows|drop-reasons|drops|stats|effective MACHINE [--limit N]
kaironctl network identity MACHINE
kaironctl network capture MACHINE [--seconds 1-30] [--filter EXPR] [--file FILE]
kaironctl network captures MACHINE
kaironctl network observe [-A] [--by reason|policy|machine] [--top N] [--limit N] [--follow] [--interval 5s] [-o json|yaml]
```

### Resource kinds

`get`, `describe` and `delete` take the kind name, its plural, the CRD kind (`machineautoscaler`) or a short name. `describe` prints the stored object as JSON for these kinds; `edit` and `create` do not cover them. Kinds cluster-scoped in the API ignore `-n`. The kinds below were added for `get`/`describe`; the typed kinds listed at the top of this section are unchanged.

| Kind | API group | Scope | get | describe | delete | Why not delete |
|---|---|---|---|---|---|---|
| `autoscaler` | fleet.kairon.zyvor.dev | namespaced | yes | yes | yes | removes only the object; Machines it created stay |
| `balancepolicy` | fleet.kairon.zyvor.dev | namespaced | yes | yes | yes | removes only the object; nothing is moved back |
| `haprofile` | fleet.kairon.zyvor.dev | namespaced | yes | yes | yes | removes only the object; covered Machines lose automatic recovery |
| `actionapproval` | fleet.kairon.zyvor.dev | namespaced | yes | yes | no | audit evidence that gates a fleet action |
| `backupgroup` | fleet.kairon.zyvor.dev | namespaced | yes | yes | no | removes the policy that creates and prunes backups |
| `importplan` | fleet.kairon.zyvor.dev | namespaced | yes | yes | no | an import may be in flight and creates Machines |
| `recoveryplan` | fleet.kairon.zyvor.dev | namespaced | yes | yes | no | a recovery may be in flight and restores Machines from backups |
| `nodefencerequest` | fleet.kairon.zyvor.dev | namespaced | yes | yes | no | a fence may be in flight; it records an attested decision |
| `networkclaim` | fleet.kairon.zyvor.dev | namespaced | yes | yes | no | releases an allocated IP address |
| `machinevirtualnetwork` | fleet.kairon.zyvor.dev | namespaced | yes | yes | no | removes the IP pool Machines and claims allocate from |
| `templateclaim` | fleet.kairon.zyvor.dev | namespaced | yes | yes | no | a claim provisions Machines from a template version |
| `templateversion` | fleet.kairon.zyvor.dev | namespaced | yes | yes | no | claims reference a version by name |
| `usageledger` | fleet.kairon.zyvor.dev | namespaced | yes | yes | no | accumulated usage record that cannot be rebuilt |
| `machineimage` (`mimg`) | kairon.zyvor.dev | cluster | yes | yes | no | Machines reference it by name; use `kaironctl image delete` |
| `workloadcontainment` (`wc`) | packetwolf.zyvor.dev | namespaced | yes | yes | no | deleting it lifts the containment on the target workload |

`delete` of an `autoscaler`, `balancepolicy` or `haprofile` is a plain object delete (it also takes `--selector` and `--dry-run`); `kaironctl delete --help` says what each removes. Fleet kinds can also be listed and deleted with `kaironctl fleet get|delete`.

`get RESOURCE`, `describe RESOURCE NAME` and `top` accept `-o json|yaml` (`get` also `-o name` and `-o wide`, which adds AGE, INSTANCETYPE and IMAGE for Machines); without `-o` the output is unchanged. With `-o`, `describe` prints the stored object for every kind, including those whose default `describe` is a derived view.

`volumes`, `disk list`, `nic list` and `backup list` also accept `-o json|yaml` (`volumes` keeps `-o table`); without `-o` the table is unchanged. `volumes`, `disk list` and `nic list` print an array of rows; `backup list` prints a `v1 List` of the MachineBackup objects. Machine-readable output goes to stdout only.

`--dry-run` on `snapshot`, `backup create`, `disk attach|detach`, `nic add|remove` and `edit` (every kind) sends the request with `dryRun=All`, as `start --dry-run` does: admission webhooks and schema validation run and nothing is stored. It needs cluster access, and reports `would be created|attached|updated ... (server dry run: ...)`. `snapshot` and `backup create` still read the Machine first, and the client-side refusals (a Machine in Error, no `spec.volumes`) apply. `edit machine --hibernate` still reads the Machine to pick the target state.

`network observe` ranks the attributed drops of every Running Machine (reason, policy or Machine) from kairon-ui; it needs `KAIRON_UI_URL` (and `KAIRON_UI_TOKEN` when kairon-ui authenticates). It defaults to `--by reason --top 10 --limit 200` (`--limit` is the drop records requested per Machine); `--follow` repeats every `--interval` until interrupted. The drop payload is FluxVM's: `reason`, `policy` and `count`/`packets` fields are recognised, anything else counts as one drop with an unknown reason. Use `network drops MACHINE` for the raw records.

### Network status

`kaironctl network status MACHINE` prints emoji lines for FluxVM dataplane
attach/mode, Cilium ExternalWorkload identity/IP (when `ciliumAttach` is set),
and any matching `MachineNetworkPolicy` with `spec.cilium.sync`. `--flows` /
`--drop-reasons` call the existing uiapi pass-through when `KAIRON_UI_URL`
(and optionally `KAIRON_UI_TOKEN`) is set.

### VM edge

- `kaironctl network drops MACHINE` — drops recorded by FluxVM's VM edge,
  with Kairon's reason names (`spoof_ip`, `spoof_mac`, `dns_deny`,
  `sni_deny`, `rate_limit`, `policy_deny`, `default_deny`, `malformed`,
  `migration`), the policy name, flow and packet count. When FluxVM or
  PacketWolf also supplies process (PID, comm, cgroup) or RTT fields,
  those columns are printed. `--limit` defaults to 10. Needs
  `KAIRON_UI_URL`.
- `kaironctl network flows MACHINE` — recent flows as a table (5-tuple,
  packets, bytes). PROCESS, HOST and RTT columns appear when the
  dataplane includes them. Unrecognised payloads stay JSON.
- `kaironctl network stats MACHINE` — dataplane counters, plus an RTT
  summary (sample count, min, avg, p50, p95, max) when the stats object
  carries latency fields or a sample array. The summary is omitted when
  no RTT data is present.
- `kaironctl network identity MACHINE` — the Machine's stable edge
  identity (FNV-1a of namespace and name). Computed locally; no cluster
  access needed.
- `kaironctl network capture MACHINE --seconds 15 [--filter EXPR] [--file FILE]`
  — starts a tcpdump capture (1-30 seconds) on the Machine's VM edge in
  FluxVM. With `--output`, waits for it to finish and writes the pcap.
  Needs `KAIRON_UI_URL`; without it the session is only printed.
- `kaironctl network captures MACHINE` — capture sessions with their
  state (`running`, `done`, `failed`, `interrupted`) and packet counts.

See [ebpf-edge.md](ebpf-edge.md) and [ebpf-fluxvm-integration.md](ebpf-fluxvm-integration.md).

## Starter manifests (offline)

`kaironctl new machine NAME [flags]` prints a commented starter Machine manifest from a built-in preset, so you do not start from a blank file. It is complementary to `create`: `create` builds a Machine from flags and sends it to the cluster, while `new` only writes YAML (or JSON) to stdout for you to edit, keep in git and `kubectl apply`. It never builds a cluster client and needs no kubeconfig.

```bash
kaironctl new machine --list-presets
kaironctl new machine web-1 --preset small > web-1.yaml
kaironctl new machine db-1 --preset database --disk-size 500Gi --ssh-key-file ~/.ssh/id_ed25519.pub -n prod
kaironctl new machine win11 --preset windows --secure-boot --tpm -o json
```

- **Presets** (`--preset`, default `medium`): `small` (1 vCPU, 2Gi, 20Gi disk), `medium` (2, 4Gi, 40Gi), `large` (8, 16Gi, 100Gi), `gpu` (8, 32Gi, 100Gi, one `spec.accelerators` entry), `windows` (4, 8Gi, 80Gi, guest agent on), `sandbox` (1, 512Mi, `spec.sandbox` with a 15-minute `ttlSeconds`) and `database` (4, 16Gi, 200Gi, guest agent on). `--list-presets` prints the table.
- **Overrides:** `--cpu`, `--memory`, `--disk-size` (`spec.image.diskSize`), `--namespace`/`-n`, `--secure-boot`, `--tpm` (qemu backend; refused for `sandbox`), `-o yaml|json` (default YAML with a short `#` comment on every field). `--instance-type NAME` and `--preference NAME` (with `--cluster-instance-type` / `--cluster-preference`) reference a MachineInstanceType or MachinePreference instead of fixed sizes; see [instance types](guides/machine-instance-types.md).
- **`--image REF`** is an absolute node path (`spec.image.path`), `catalog:NAME` (`spec.image.catalogName`) or `image:NAME` (a MachineImage, `spec.image.imageRef`). Without it the manifest has a placeholder path you must edit.
- **`--ssh-key-file PATH`** reads a PUBLIC key file (`ssh-ed25519 ...`, one key per line) into `spec.cloudInit.sshAuthorizedKeys`. A file that looks like a private key is refused. **`--cloud-init-file PATH`** reads a `#cloud-config` file with the same conversion as `import kubevirt` (`hostname`, `ssh_authorized_keys`, `packages`, `runcmd`, `write_files`); other keys are reported on stderr and not copied.
- The manifest is built from the same `Machine` type the controller uses, so it holds only real fields, and it is checked with the webhook's pure Machine-create validators (quantities, image, disks, sandbox, accelerators, lifecycle, ...) before it is printed. Checks that need a cluster (instance-type lookups, quotas) are not run.

Presets are starting points, not tuned for any workload: the sizes are plausible defaults, the image path is a placeholder, and the `gpu` preset names a placeholder `MachineAcceleratorProfile` (`gpu-profile`) your cluster admin must have defined. The command is covered by unit tests only (every preset is validated against the embedded Machine CRD schema and the admission validators); no generated manifest has been applied to a real cluster.

## VM operation notes

- **Through kairon-ui.** `console`, `vnc`, `vnc screenshot`, `guestfs`, `soft-reboot`, `memory-dump`, `export download`, `guest …`, `credentials`, `wait --for agent|ssh|port` and `open` go through kairon-ui. They need `KAIRON_UI_URL` and, when kairon-ui authenticates, `KAIRON_UI_TOKEN`. Guest exec, guest files, `credentials` and `memory-dump` need an administrator account.
- **`console`** draws a window-style header (machine, namespace, node, phase, backend, IP and size), then hands the terminal to the guest's serial console. `Ctrl+]` detaches. `--log FILE` appends everything the console prints, and `--no-frame` skips the header. It needs a Running Machine with `spec.guestAgent.console`.
- **`vnc`** first reads the Machine and fails with a hint (`kaironctl status`) when it is missing or not running; `--address` other than loopback prints a warning because the proxy has no password. It listens on `127.0.0.1` by default and starts a viewer: Screen Sharing on macOS, `remote-viewer` or `vncviewer` elsewhere. `--proxy-only` just prints the address. Each viewer connection gets its own single-use ticket. It needs the qemu backend.
- **Restart and reset are the same.** FluxVM has no reset, and its stop is already an immediate power-off. `restart` sets `kairon.zyvor.dev/restart-requested`, kairon-node stops and starts the runtime on the same node and records the request in `status.lastRestartRequest`, and it waits while a migration is in flight. It does not rebuild the VM from the current spec: settings fixed when the runtime is created, such as `spec.network.forwards`, apply only after `stop` and `start`, which also resets a Machine without `spec.volumes` to its image. `soft-reboot` reboots only the guest OS; it needs a Running Machine with `spec.guestAgent.enabled`, supports `--dry-run` (checks only, nothing is sent) and reports only that the request was sent.
- **Graceful stop.** `stop --grace-period N` (at most 600) stores `kairon.zyvor.dev/stop-grace-period-seconds`. Later stops then ask the guest agent to power off and stop the runtime once the guest is down or the period ends; `status.shutdownDeadline` shows the deadline. Without `spec.guestAgent.enabled` the stop is immediate. `--force` stops at once and clears the stored period.
- **`expose`** creates a Service without a selector, because Machines are VMs rather than pods, plus an EndpointSlice with the guest IP. kairon-controller keeps that slice current when the IP changes (restart, migration) and marks it ready only while the Machine is Running. The Machine owns the Service, so deleting the Machine deletes it. The guest IP must be routable from the cluster's nodes; a NAT-only guest network is reachable from its own node alone. `--force` creates the Service anyway when the Machine uses user-mode networking and cannot be reached from the cluster (without it `expose` refuses; with `--dry-run` it only warns). A guest that has only an unroutable address (link-local such as `169.254.x.x`, loopback or unspecified) gets a Service with no endpoints and `expose` warns about it; the controller fills the slice in once the Machine reports a routable IP.
- **`expose --selector`** backs one Service with every Running Machine carrying those labels in the namespace (tap or macvtap, routable IPv4 guest IP), and lists the ones left out and why. kairon-controller writes the endpoints. Experimental. Kubernetes NetworkPolicy does not apply to Machines: see [design-machine-service-networking.md](design-machine-service-networking.md).
- **`credentials`** changes a running Linux guest in place. SSH keys are edited through the guest agent (`spec.guestAgent.enabled`): adding skips keys already present and matches on the key data, not the comment. `set-password` writes `USER:PASSWORD` to a root-only file through the FluxVM guest agent (`spec.guestAgent.console`) and pipes it into `chpasswd`, which removes the file, so the password never appears on a command line. It prompts twice without echo, or reads one line with `--password-stdin`.
- **`guest osinfo|fslist|userlist`** run `/etc/os-release`/`uname`, `df -PT` and `who` in the guest, falling back to PowerShell on Windows guests. `fslist` hides pseudo filesystems unless `--all` is given.
- **`start --paused`** boots the guest and pauses it at once, so it runs briefly first (QEMU `-S` is not used). **`--dry-run`** (or `--dry-run=server`) sends the change with `dryRun=All`: admission and schema validation run, nothing is stored.
- **`freeze`** freezes the guest's filesystems through qemu-guest-agent (`spec.guestAgent.enabled`, Running). It writes `kairon.zyvor.dev/fs-frozen-until`; kairon-node freezes, confirms with `kairon.zyvor.dev/fs-frozen`, re-freezes if the guest thaws early and thaws by itself at the deadline, so a forgotten freeze cannot wedge the guest. A snapshot quiesce takes precedence. Unlike `guest freeze` (a cgroup freeze of the VMM), the guest keeps running.
- **`freeze --no-wait` / `unfreeze --no-wait`** print `freeze requested; kairon-node will confirm` (not the frozen or thawed state); without `--no-wait` they wait for kairon-node's confirmation.
- **`vnc screenshot`** reads one frame through the VNC relay with a minimal RFB client (security type None, raw encoding) and writes a PNG. qemu backend; a display with a VNC password is refused.
- **`objectgraph`** lists what a Machine refers to and what refers to it: node, MachineSet, pool and claim, instance type and preference, PVCs, device claims, snapshots, backups, exports, migrations, matching network policies and disruption budgets, and exposed Services. Lists it may not read are skipped with a warning. `-o dot | dot -Tsvg` draws it.
- **`permitted-devices`** lists the PCI devices in each node's `--vfio-allowlist` (GPUs, NICs, NVMe, SR-IOV VFs) and the vGPU profiles on its `--mdev-parents`, with health and how many are free, from `NodeTopology`.
- **`adm log-verbosity`** writes the `kairon-log-levels` ConfigMap in the Kairon namespace (`--system-namespace`, default `kairon-system`). kairon-controller, kairon-ui and every kairon-node poll it every 15 s and change level without a restart; `node.NODE` keys override `node` for one node. A missing key means info. The components need `get` on that one ConfigMap (Role `kairon-log-levels` in the chart).
- **`create clone`** copies a Machine onto the same node. A Running source is forked (memory and disk, copy-on-write, see [machine-fork.md](guides/machine-fork.md)); only the `flux-vm` backend can fork, so a Running source on another backend is refused. A Halted source gets `kairon.zyvor.dev/clone-from`: kairon-node flattens its disk with `qemu-img convert` into `--image-cache-dir/clones` and boots the clone from that copy, which it deletes when the clone is deleted. On a Helm install `kairon-node` needs `node.diskDirs` (the VM disk directories, mounted read-only) and `node.imageCacheDir`; without them a Halted clone stays in `Error`. A host install needs `qemu-img` and read access to those disks. Machines with volumes, disks or device claims, and Stopped Machines, are refused. Labels are copied (filter with `--label-filter`, `!` excludes), annotations only when `--annotation-filter` matches; Kairon's own labels and annotations never are. The clone's `spec.network.mac` is cleared and, with cloud-init, its hostname set to the clone's name; a forked clone keeps the guest's in-memory identity until it reboots.
- **`guestfs`** runs libguestfs' `guestfish -i` under a PTY on the node against the Machine's disk. Read-only by default and safe on a running Machine; `--rw` needs the Machine Halted. Admin-only; the node needs `libguestfs-tools`. A Stopped Machine keeps no disk unless it is on `spec.volumes`.
- **`cdrom`**: FluxVM ejects media from a created VM but cannot insert it. `eject` removes the entry from `spec.cdroms` and reports `eject requested` (kairon-node ejects it live; check `cdrom list`); `insert --url` requires `--sha256`; `insert` adds one only while the Machine is Stopped (admission allows new entries then), and the drive appears at the next start.
- **`export manifest`** prints the Machine without status, namespace, server-set metadata, node pinning or Kairon bookkeeping, followed by its exposed Services without cluster IPs and node ports, ready for `kubectl apply -n NS -f` elsewhere. The disk is not included.
- **`import preflight SOURCE`** is an offline read of a GuestKit doctor report (and optional inspect JSON) plus OVF/format checks, so common repair issues are visible before `import ova` or FluxVM conversion. It never contacts a cluster and never converts or repairs a disk. It prints a `STATUS CHECK MESSAGE` table (`-o json|yaml` includes a summary): `PASS`, `WARN` or `FAIL`. Exit status is 1 if any check is `FAIL` (`--strict`: on `WARN` too). A local disk (`qcow2`, `raw`, `vmdk`, `vhd`, `vhdx`) runs `guestkit doctor SOURCE --target kvm -o json` when `guestkit` is on `PATH`; `--from-json PATH` (`-` for stdin) reads a saved doctor, inspect, or `{doctor, inspect}` document instead. An OVA/OVF is not passed to guestkit (it is an archive): the command parses the OVF for firmware and OS, and tells you to preflight a disk from the package for virtio, fstab and cloud-init. `--firmware bios|efi` compares with the OVF firmware and fails on a mismatch; an EFI guest without `--firmware` is a warning to schedule on a node whose FluxVM sets `qemu_ovmf_code`. Checks are only emitted from data the inspection actually exposes: GuestKit `BOOT-001` (fstab UUID consistency), `BOOT-005`/`BOOT-012` (firmware), `BOOT-006` (virtio; `windows-virtio` on a Windows guest), `BOOT-008` (cloud-init, including "not configured"), plus a format check against `qcow2`/`raw`/`ova`/`vmdk`/`vhd`/`vhdx` (`.vdi` and other GuestKit-only formats fail), inspect mount devices such as `/dev/sdX` when that JSON is supplied, and qemu-guest-agent only when inspect lists that package or service (a truncated `packages.sample` is not treated as absence). GuestKit blockers and `critical`/`high` findings are `FAIL`; warnings are `WARN`. The boot score is recorded but does not fail the command on its own. `--audit` (or `--audit-scope|--audit-rules|--audit-waivers`, which imply it) also runs `guestkit image-audit -o json` and merges its findings: `critical`/`high` are `FAIL`, `medium`/`low` `WARN`, `info` `PASS`; an older guestkit without `image-audit` or the scope degrades to one `WARN`. Covered by unit tests against fixture JSON and OVF only; it has not been run against a real disk or a live `guestkit` binary. See [guides/machine-image-import.md](guides/machine-image-import.md#pre-import-inspection) and [guides/migrate-from-vmware.md](guides/migrate-from-vmware.md).
- **`import kubevirt FILE...`** converts KubeVirt `VirtualMachine` manifests (`kubevirt.io/v1`, YAML or JSON, several documents per file, `-` for stdin) into Kairon Machine manifests on stdout (`-o json` prints a `v1 List` for more than one). It is offline: it reads only the files you name, never builds a cluster client and never reads Secrets. `--namespace` overrides `metadata.namespace` (default `default`). It converts name, namespace and labels (plus `kairon.zyvor.dev/imported-from: kubevirt`); CPU (`cores x sockets x threads`, else `resources.requests/limits.cpu`) and memory (`memory.guest`, else `resources.requests/limits.memory`); `runStrategy` (`Always` becomes Running, `Halted` becomes Stopped; `running: true|false` likewise); EFI `secureBoot` and TPM; the boot disk (lowest `bootOrder`, else the first) as `spec.volumes[0]` for a PVC or DataVolume (the PVC must already exist) or as an OCI `spec.image.source` for a `containerDisk`; other PVC or DataVolume disks as `spec.disks`; and `cloudInitNoCloud` user data written as `#cloud-config` (`hostname`, `ssh_authorized_keys`, `packages`, `runcmd`, `write_files`). Everything else (Multus and pod networks, interfaces, SR-IOV, `hostDevices`, GPUs, instancetype and preference references, `dataVolumeTemplates`, extra containerDisks, emptyDisk, ConfigMap or Secret volumes, cdrom disks, `networkData`, other cloud-config keys, other fields) is not dropped silently: each prints `warning: VM: PATH not converted: REASON` on stderr, and `--strict` then exits non-zero after printing the manifests. A containerDisk reference without `@sha256:` leaves `spec.image.digest` for you to fill in. The converter has been exercised by unit tests on hand-written fixtures only; it has not been run against a real cluster or a real migrated VM, so review the output, and the warnings, before applying it.
- **`export kubevirt FILE...`** is the exit path: it converts Kairon Machine manifests (YAML or JSON, several documents per file, `-` for stdin) into `kubevirt.io/v1` `VirtualMachine` manifests on stdout (`-o json` prints a `v1 List` for more than one), so there is no lock-in. It is offline: it reads only the files you name and never builds a cluster client or reads Secrets. `--namespace` overrides `metadata.namespace`. It converts name, namespace and labels; CPU (a whole number becomes `domain.cpu.cores`, a fraction like `500m` a CPU request) and memory (`domain.memory.guest`); `powerState` (Running or unset becomes `runStrategy: Always`, Stopped becomes `Halted`); `secureBoot` (EFI secure boot, with the SMM feature KubeVirt requires) and TPM; `spec.volumes` as PVC volumes (the first is the boot disk, `bootOrder: 1`); an OCI `spec.image.source.oci` as a `containerDisk` boot disk (when `spec.volumes` is empty); `spec.disks` as PVC disks; and `spec.cloudInit` (`hostname`, `user`, `sshAuthorizedKeys`, `packages`, `runCmd`, `writeFiles`) as `cloudInitNoCloud` `#cloud-config` user data. Everything else (hotplug bounds, elastic memory, accelerators and PCI devices, Mac fabric, network fabric, placement, tenant fence, migration and runtime settings, instance types and preferences, non-OCI image sources, image digest, cdroms, disk I/O options, `guestPath`, annotations, lifecycle, and so on) prints `warning: MACHINE: PATH not converted: REASON` on stderr, and `--strict` then exits non-zero after printing the manifests. The VirtualMachine has no `networks` or `interfaces` section, so add one if the guest needs networking. The converter has been exercised by unit tests on hand-written fixtures only; the output has not been applied to a real KubeVirt cluster, so review it, and the warnings, before applying it.
- **`wait`** exits 0 once the condition holds and non-zero on timeout. When waiting for a phase it fails at once if the Machine goes `Failed`, which makes it suitable for CI.

## Migrate / recover / fence / snapshot

```text
kaironctl container run [--name N] [--wait | --rm | --detach] [--timeout 10m] [--restart no|on-failure|always] [--max-restarts N]
                 [--node-selector K=V]... [--ttl-seconds N] [-p H:C] [-e K=V] [--cpu N] [--memory SIZE]
                 [--runtime container|vm|auto] [--trust dev|trusted|untrusted|agent] [--host-network] [-p [HOSTIP:]HOST:CONTAINER[/udp]] [--mount SRC:DST[:ro]] IMAGE [CMD...]   # experimental; see guides/container-sandboxes.md
                 # --runtime container --trust dev|trusted runs a native container on a Linux node (shares the node's kernel; -p and --mount work, --health-cmd, --max-restarts and --allow-host do not; --mount needs the node's --container-mount-allow); --wait waits for the process and exits with its code; --rm implies --wait and deletes the Machine afterwards; --detach (-d) returns at once; --timeout bounds the wait
kaironctl container ps [-a] [-o json|yaml]   # -a includes containers that have exited
kaironctl container inspect NAME [-o json|yaml]
kaironctl container rm NAME...
kaironctl migrate MACHINE --strategy auto|cold|live|adaptive --target-node NODE [--fallback-to-cold] [--dry-run]
                 [--mode pre-copy|post-copy] [--bandwidth-mbps N] [--max-downtime-ms N] [--multifd-channels N] [--migration-network NAME]
                 # --dry-run creates the MachineMigration with dryRun=All: admission runs, nothing is stored
                 # --strategy adaptive is a live migration steered by kairon-node (experimental) and is the only strategy that accepts:
                 #   [--progress-timeout D] [--completion-timeout-per-gib D] [--auto-converge] [--dirty-rate-threshold-mbps N]
                 #   [--post-copy] [--post-copy-after D] [--compression none|zlib|zstd] [--compression-level N]
                 #   [--max-bandwidth-mbps N] [--adaptive-bandwidth]
kaironctl evacuate NODE [--strategy cold|auto] [--dry-run] [--wait] [--timeout 15m] [--poll-interval 10s] [--yes]
kaironctl node maintenance enter NODE [--fallback wait|stop|hibernate] [--strategy live|auto|cold] [--wait]   # also: status, exit NODE; see guides/node-maintenance-drs.md
kaironctl drs plan [--threshold-percent N] [--max-moves N] [--signal reserved|pressure] [-o json]   # read-only DRS preview
kaironctl recover MIGRATION --action ConfirmDestinationCommitted|ConfirmDestinationNotCommitted|ForceAbort --diagnosis DestinationCommitted|DestinationNotCommitted|Unknown --reason TEXT [--dry-run] [--yes] [-n NS]
                 # `recover` attests a NeedsRecovery migration; `recovery` is the separate command that verifies application recovery from snapshots (recovery verify); reports ACCEPTED, not completed: the source agent applies it on its next reconcile
                 # --action/--diagnosis are validated first and must match (ForceAbort accepts any); --dry-run is a server-side dry run
                 # ForceAbort asks for confirmation; without a terminal it needs --yes
kaironctl cancel-migration MIGRATION   # live migrations only; uses spec.strategy while status.effectiveStrategy is still unset
kaironctl fence MACHINE --reason REASON [--dry-run] [--yes] [--liveness-lease-namespace NS] [--force-ignore-liveness]
kaironctl node fence NODE --reason REASON | --clear   # attestation for --stale-evacuation
kaironctl node topology NODE [-o json|yaml]           # NUMA nodes (free CPUs, hugepages, VFs), devices and the Machines holding them
kaironctl snapshot MACHINE [--name NAME] [--class CLASS] [--volume NAME]... [--dry-run]
kaironctl restore SNAPSHOT --target-claim NAME [--machine NAME [--start]] [--dry-run]   # --machine also creates a Machine booting from the claim
kaironctl volumes MACHINE [-n NS] [-o table|json|yaml]
kaironctl export machine MACHINE --file FILE|- [--format qcow2|raw] [--ttl 2h] [--name NAME] [--keep]   # Machine must be Stopped or Halted; via kairon-ui
kaironctl export create MACHINE [--format qcow2|raw] [--ttl 2h] [--name NAME] [--wait] [--timeout D]   # prints the export name
kaironctl export list [-o json|yaml]
kaironctl export download NAME --file FILE|- [--timeout D]
kaironctl export delete NAME...
kaironctl memory-dump get MACHINE [--file FILE] [--timeout D] [--yes] [--dry-run]   # QEMU; pauses the guest while it dumps
kaironctl memory-dump download MACHINE TOKEN [--file FILE]
kaironctl memory-dump remove MACHINE TOKEN
kaironctl guest exec MACHINE [--agent] [--timeout 30] -- COMMAND [ARGS...]   # via kairon-ui; exits with the guest's code
kaironctl guest osinfo|fslist [--all]|userlist MACHINE [-o json|yaml]   # guest agent; Linux and Windows
kaironctl credentials add-ssh-key MACHINE --user U (--key KEY | --file FILE|-)
kaironctl credentials remove-ssh-key MACHINE --user U (--key KEY | --file FILE|-) [--dry-run] [--allow-empty]   # refuses to remove the last key
kaironctl credentials set-password MACHINE --user U [--password-stdin] [--dry-run]
kaironctl guest firewall open MACHINE RULE PORT [--protocol tcp|udp] | close MACHINE RULE
kaironctl guest fsfreeze-status|pressure|cpuset MACHINE
kaironctl guest freeze [--yes] [--dry-run] | thaw | frozen MACHINE   # freeze asks first; suspends the WHOLE VM process (hung-VM diagnostic); for filesystems use kaironctl freeze
kaironctl guest vm-snapshot MACHINE TAG | vm-restore MACHINE TAG [--yes] [--dry-run]   # full VM state; restore asks first, restarts the VM in place
kaironctl guest vm-snapshots MACHINE                 # list saved VM-state tags
kaironctl guest vm-snapshot-delete MACHINE TAG [--yes] [--dry-run]   # delete one tag; asks first
kaironctl runtime capabilities|sandboxes|templates|catalog|pools NODE
kaironctl runtime templates build NODE NAME IMAGE-REF
kaironctl runtime catalog add NODE NAME SOURCE [--format] | delete NODE NAME [--yes] [--dry-run] | rename|clone|export|read-only NODE NAME ... | clean NODE
kaironctl runtime pools create NODE NAME --size N --template FILE.json | claim NODE POOL [--name] [--ttl S] | get NODE NAME | delete NODE NAME [--yes] [--dry-run]
kaironctl runtime egress-check NODE HOST
kaironctl backup create MACHINE [--name NAME] [--quiesce auto|required|never] [--atlas] [--atlas-bucket ID] [--keep N]
kaironctl backup list [-o json|yaml]
kaironctl backup restore BACKUP [--machine NAME] [--storage-class NAME]   # Machine must be halted
kaironctl backup delete NAME [--yes] [--dry-run]
kaironctl backup create MACHINE --s3-endpoint URL --s3-bucket NAME --s3-credentials SECRET [--encryption-key SECRET] [--immutable-for 30d]
kaironctl backup create MACHINE --parent BACKUP [--mode incremental|synthetic-full]   # S3 settings from the parent
kaironctl backup create MACHINE --policy POLICY [--mode full|incremental]
kaironctl backup create MACHINE ... --dry-run                # any form: dryRun=All, nothing is stored
kaironctl backup chain MACHINE
kaironctl backuppolicy create NAME --selector k=v --incremental-every 1h --s3-endpoint URL --s3-bucket NAME --s3-credentials SECRET [--hourly N] [--daily N] [--monthly N] [--dry-run]
kaironctl backuppolicy get [NAME] | describe NAME | suspend NAME [--dry-run] | resume NAME [--dry-run] | delete NAME [--yes] [--dry-run]
```

`evacuate --dry-run` prints which Machines on the node would be migrated and which would be skipped (a `MachineDisruptionBudget` blocks them, or a migration is already in flight), then exits 0 having created nothing; it cannot be combined with `--wait`.

`evacuate` errors (exit 1) when NODE does not exist. `--strategy cold` stops each Machine, moves it and starts it on another node, so its guest is down for that time; `auto` lets the controller choose and may fall back to cold; use `migrate --strategy live` for a live move. On a terminal it asks for confirmation; without a terminal it refuses unless `--yes` (`-y`) is given (`--dry-run` never asks). When some Machines are skipped (a `MachineDisruptionBudget` blocks them, or a migration is already in flight) it reports `evacuation partially queued: N machine(s) queued from NODE, M skipped` on stderr and exits 1; re-run with `--wait` to retry until the node is empty. `--wait` runs for as long as `--timeout` (default 15m); the usual 30 s limit on a command does not apply to it. `-n` is accepted and ignored.

`fence` clears `spec.nodeName` irreversibly and is only allowed while the Machine has `NodeUnreachable=True`. It asks for confirmation on a terminal and refuses without one unless `--yes` is given, and prints its success lines only after the fence has been applied. `fence MACHINE --dry-run` prints the Machine, node, `NodeUnreachable` condition and the liveness-lease verdict (use `--liveness-lease-namespace`), changes nothing, needs no `--reason`, and exits 1 when the real command would be refused.

`get`, `describe` and `delete` also take `backup`, `backuprestore` and
`backuppolicy`. See [guides/machine-backup.md](guides/machine-backup.md) and,
for incremental S3 backups,
[guides/machine-backup-incremental.md](guides/machine-backup-incremental.md).

### Cross-cluster DR (experimental)

```text
kaironctl dr get [PLAN] [-n NS] [-o json|yaml]
kaironctl dr status PLAN [-n NS] [-o json|yaml]                # restore points, runs, last/next test, DNS, conditions
kaironctl dr failover [--planned] [--dry-run] [--yes] [--force] PLAN [-n NS]   # on the standby; --planned also fails back
                                                  # refuses a plan that is active or not Secondary unless --force; asks to confirm (--yes without a terminal)
kaironctl dr test [--dry-run] PLAN [-n NS]        # copies on the isolated test bridge
kaironctl dr test-end [--dry-run] PLAN [-n NS]
```

See [guides/cross-cluster-dr.md](guides/cross-cluster-dr.md).

### Macs (experimental)

```text
kaironctl mac nodes [-o json|yaml]         # chip, cores, memory, macOS, Rosetta, nested, Thunderbolt, fabric
kaironctl mac networks [-n NS] [-o json|yaml]   # MacNetworks: subnet, port, MTU, key epoch, members
kaironctl mac network NAME [-n NS] [-o json|yaml]   # each member's host slice, address and underlay
```

See [guides/mac-fabric.md](guides/mac-fabric.md).

## Images

```bash
kaironctl image upload FILE [--name NAME] [--format qcow2|raw|ova|vmdk|vhd|vhdx] [--replace]
kaironctl image list [-o json|yaml]
kaironctl image delete NAME [--yes] [--dry-run]   # lists Machines using its digest first
```

`upload` streams a disk image to kairon-ui's image store
(`ui.imageStore.enabled`) and prints the `spec.image` block to boot it.
Needs `KAIRON_UI_URL` and an admin `KAIRON_UI_TOKEN` session token. See
[guides/machine-image-import.md](guides/machine-image-import.md#uploading-images).

`create snapshotschedule` takes exactly one of `--interval-seconds` (minimum 60)
or `--daily-at HH:MM` (UTC). `--jitter-seconds N` adds a stable per-schedule
offset in `[0, N)` so many schedules do not fire together, and
`--max-age-seconds N` prunes the schedule's own snapshots older than N seconds
(the newest is always kept). See
[guides/machine-snapshot-schedules.md](guides/machine-snapshot-schedules.md).

## Fleet automation (experimental)

```text
kaironctl fleet resources                     # list the fleet resource kinds
kaironctl fleet get RESOURCE                  # list one kind
kaironctl fleet create FILE.json [--dry-run] # create/apply one fleet object
kaironctl fleet delete RESOURCE NAME [--yes] [--dry-run]
kaironctl fleet approve-action REQUEST.json   # approve an exact MCP action with your Kubernetes identity
kaironctl fleet release-address NETWORK CLAIM-UID [--yes] [--dry-run]   # release a bridge-backed IPAM address
```

Opt-in; see [guides/enterprise-fleet.md](guides/enterprise-fleet.md) and the
per-kind [reference](guides/enterprise-fleet-reference.md).

## AI agents (MCP)

```bash
kaironctl mcp serve                 # read tools only
kaironctl mcp serve --allow-write   # also power, snapshot, capture, and gated destructive tools
kaironctl mcp serve --allow-write --require-approval=false   # skip human approval (default: required)
        [--audit-log PATH] [--audit-configmap NAMESPACE/NAME]
kaironctl approve KIND/[NAMESPACE/]NAME ID [--ttl 10m]       # KIND: machine | machinebackup
```

`kaironctl mcp serve` is a Model Context Protocol server on stdin/stdout for
[Hermes Agent](https://github.com/NousResearch/hermes-agent) and other MCP
clients. Read tools: `list_machines`, `get_machine`, `list_network_policies`,
`machine_network`, `machine_edge_identity`, `machine_volumes`,
`get_machine_snapshot`, `list_machine_pools`, `list_backups`, `list_claims`,
`describe_claim`, `diagnose`, `list_gpus`, `gpu_health`, `explain_gpu_pending`, `ask`, `replay_audit`, and the agent-plane
compilers (`compile_network_policy`, `validate_agent_claim`, `explain_drops`
and others; they never apply). Write tools, only with `--allow-write`:
`set_power_state`, `create_snapshot`, `snapshot_volume`, `network_capture`,
`claim_machine`, `release_claim`, `fork_machine`, `delete_machine`, `machine_disk`, `machine_nic`,
`machine_backup`, `create_sealed_claim`, `apply_network_policy`,
`apply_claim_step`, `audit_record`, and the agent-session writers
(`session_create`, `session_delete`, `session_exec`, `session_checkpoint`,
`session_restore`, `session_fork`, `session_job_start`,
`session_write_file`, `session_git_commit`, `session_preview`, `session_input`; the readers
are `session_list`, `session_get`, `session_job_read`, `session_read_file`,
`session_git`, `session_trajectory`, `session_approvals`, `session_probe` and
`session_screenshot`, which returns the image;
a command that needs a human's approval comes back as `approval_required`
with an id to pass as `approvalId` once an admin approved it). Write calls go to a hash-chained audit
log (`--audit-log`, default `~/.kairon/audit.jsonl`; `--audit-configmap
ns/name` mirrors it) and are refused if it cannot be written.
`delete_machine`, `fork_machine` and `machine_backup` restore/delete also need
a human's `kaironctl approve KIND/NAMESPACE/NAME ID` per call (off with
`--require-approval=false`). `approve` writes a single-use
`kairon.zyvor.dev/mcp-approval` annotation that the agent's identical retry
consumes; it expires after `--ttl` (default 10m). The approver is
`$KAIRON_APPROVER`, else the local user name. Other environment variables:
`KAIRON_MCP_TENANT` scopes claim tools to a tenant, `KAIRON_MCP_PRINCIPAL`
names the caller in the audit log, and `KAIRON_MCP_APPROVAL_MODE=resource`
switches to resource-bound approvals. It
uses `KAIRON_KUBE_*` for Machines and `KAIRON_UI_URL`/`KAIRON_UI_TOKEN` for
network data. See [ai-agents.md](ai-agents.md) for setup with Hermes and
other clients, and [guides/hermes-mcp.md](guides/hermes-mcp.md) for the reference.

## Agent plane

```bash
kaironctl agent compile-policy --file intent.json   # strict egress allowlist -> MachineNetworkPolicy
kaironctl agent explain-drops --file drops.json     # explain attributed eBPF drops
kaironctl agent step-claim --file claim.json        # bind / hold / wait / expire decision
kaironctl agent ask "let job-7 reach pypi for 2h" --tenant acme --ns ml
kaironctl agent diagnose machine/job-7 --ns ml [--no-ai]
kaironctl agent audit-verify [--file F] [--claim NAME] [--show]
```

Every `agent` command prints a proposal or a decision; none of them writes
to the cluster. `ask` and the summary in `diagnose` use any
OpenAI-compatible endpoint set by `KAIRON_LLM_URL`, `KAIRON_LLM_MODEL` and
optionally `KAIRON_LLM_API_KEY`; the model's answer is validated by the
same compilers before it is printed. `kaironctl agent --help` lists the
rest (`migration-claim`, `cpu-label`, `gateway`). The MCP server also offers the read-only `detect_edge_anomalies` (beacon, DNS-tunnel, SNI-spread and deny-burst findings) and `project_confidential` (sealed or not, from a node attestation report); neither applies anything. See
[guides/agent-plane.md](guides/agent-plane.md).

## Agent sessions (experimental)

```bash
kaironctl session run NAME [--agent codex] [--git URL] [--preset offline|developer-safe|open]
        [--network-default deny|allow] [--allow-host H]... [--process-deny GLOB]... [--process-ask GLOB]...
        [--fs-read P]... [--fs-write P]... [--image I] [--engine agent] [--cpu N] [--memory 4Gi] [--ttl 2h] [--max-execs N] [--no-wait]
kaironctl session list [-o json|yaml] | get NAME [-o json|yaml] | rm NAME... [--dry-run]
kaironctl session exec NAME [--approval-id ID] [--approval-wait 2m] -- COMMAND   # exits with the command's code
kaironctl session shell NAME [--plain] [-- COMMAND]  # interactive terminal
kaironctl session screenshot NAME [--file F.png] [--max-width W]   # Mac guest display
kaironctl session input NAME type TEXT | key KEY [--mod M] | click X Y [--screen-width W] | drag X Y TO_X TO_Y | scroll DY [DX] [--screenshot F.png]
kaironctl session approvals NAME [--all] ; approve NAME ID [--note T] ; deny NAME ID   # approve/deny: admin only
kaironctl session checkpoint NAME [--tag T] [--disk-only] ; session restore NAME TAG
kaironctl session fork NAME [--count N] ; session promote CHILD [--dry-run]
kaironctl session rollout NAME --count N [--keep] -- COMMAND
kaironctl session bg NAME [--approval-id ID] -- COMMAND ; jobs NAME ; logs NAME JOB [-f] ; kill NAME JOB
kaironctl session ls NAME [PATH] ; cat NAME PATH [--file F] ; put NAME LOCAL GUEST-PATH ; rm-file NAME PATH [-r]
kaironctl session probe NAME
kaironctl session grant NAME REF --host H... [--value-env VAR | --value-from-secret S/KEY] [--ttl 1h] ; grants NAME ; revoke-grant NAME [ID|--all]
kaironctl session git NAME status|diff|log|commit MESSAGE|branch NAME
kaironctl session expose NAME PORT ; previews NAME ; unexpose NAME TOKEN
kaironctl session timeline NAME [--trajectory] ; artifacts NAME
kaironctl session export NAME [--file F.jsonl] [--otlp URL [--otlp-header K=V]...]
```

An `AgentSession` is a FluxVM agent session with its own sandbox VM
(today Mac nodes on FluxVM 0.4.8 or later). `run`, `list`, `get` and `rm`
talk to the cluster; every other verb goes through kairon-ui
(`KAIRON_UI_URL`, `KAIRON_UI_TOKEN`) and needs an admin, or any named
operator with `ui.auth.sandboxOperatorExec`. `approve`, `deny` and the
grant commands always need an admin. `get`, `describe` and
`delete` also accept `agentsession` (`asess`). See
[guides/agent-sessions.md](guides/agent-sessions.md).

## Meta

```text
kaironctl version [--server]
kaironctl completion bash|zsh|fish|powershell
kaironctl explain [RESOURCE[.FIELD...]] [-o text|json|yaml]
```

`explain` prints the documented fields of a resource (kind, plural or short name, for example `machine`, `vm`, `machinemigrations`), optionally descending with a dotted path (`kaironctl explain machine.spec.resources`). It reads the CRD schemas embedded in the binary, so it needs no cluster access and documents the schema this build ships, not what a cluster currently serves. Without an argument it lists the known kinds. Resource names complete in the shell.

### Preflight (offline manifest check)

```text
kaironctl preflight FILE... [-o table|json|yaml] [--strict] [--image-doctor]
```

`preflight` checks Machine manifests (YAML or JSON, several documents per file, a `v1 List`, `-` for stdin) before you apply them, and reports `SEVERITY`, `MACHINE`, `FIELD`, `MESSAGE` per finding (`-o json|yaml` adds the rule and the `FILE#N` source and a summary). It checks, in order: (1) the CRD schema embedded in the binary, the same one `explain` prints: unknown fields, wrong types, bad enum values, missing required fields; (2) the stateless Machine rules of the admission webhook, by calling the same Go functions (quantity parsing including NaN and overflow, image source and digest, disks, root image, cdroms, topology, placement, network MAC, dataplane, egress, extra interfaces, virtual network, lifecycle, tenant, elastic memory, accelerators, instance type references), plus two rules kairon-controller applies only at VM create (`secureBoot` needs the qemu backend, `tpm` needs qemu or cloud-hypervisor) and warnings when `maxCpu`/`maxMemory` give no hotplug headroom; (3) with `--image-doctor`, if `guestkit` is on `PATH` and a Machine's `spec.image.path` is a file on the machine running `kaironctl`, a read-only `guestkit doctor --json` whose boot score is shown as a note. If guestkit is not installed, one note is printed and nothing fails. Other Kairon kinds get the schema check only.

Exit status is 0 when there are only warnings and notes, 1 on any error finding, and `--strict` makes warnings fail as well.

What it is not: it is offline and has only been exercised by unit tests. It never contacts a cluster, so it does not know nodes, quotas, instance types, MachineImages or which images are present, and it cannot run the checks that need them (quota, instance type lookup, agent image verification, attestation annotations). With `backend` unset or `auto` the node default decides, so the backend rules only fire on an explicit backend. The schema check covers types, enums, required and unknown fields, not patterns or min/max. It is not a substitute for the admission webhook: a manifest that passes can still be refused by the cluster.

```bash
kaironctl preflight machine.yaml
kaironctl import kubevirt vm.yaml | kaironctl preflight - --strict
```

Shell completion is dynamic: after `get`, `describe`, `delete`, `edit` it completes resource kinds and then object names from the cluster (honouring `-n` and `--context`), and Machine names after `start`, `stop`, `network flows` and similar. Failures complete nothing rather than printing errors. Example: `source <(kaironctl completion zsh)`.

`create`/`scale`/`edit` cover the common flag-friendly fields only — richer fields still need `kubectl apply`/YAML.

Point at a cluster with, in order of precedence:

1. `--kubeconfig PATH` and/or `--context NAME` (global flags; accepted before or after the verb), which use any kubeconfig auth (client certificates, tokens, exec plugins);
2. `KAIRON_KUBE_URL` (+ `KAIRON_KUBE_TOKEN`, `KAIRON_KUBE_CA`, `KAIRON_KUBE_INSECURE`), e.g. after `kubectl proxy`;
3. the in-cluster service account;
4. the default kubeconfig (`$KUBECONFIG`, `~/.kube/config`).

Every command, including `get`, `status` and the Helm-backed `install`/`upgrade`, uses the same selection, so they always target one cluster.

**`kubectl kairon ...`** works identically once `kubectl-kairon` is on `$PATH` (Krew or `make build`).

---

## Application rehearsals (experimental)

`kaironctl rehearsal run --file PLAN.json --report NEW-REPORT.json` creates
isolated CSI-backed VM copies, checks their baseline, runs upgrade and
verification steps, then cleans up. A nonzero guest exit or cleanup failure
makes the command fail. Needs the updated kairon-node, an isolated Linux bridge,
Kubernetes privileges and authenticated guest exec through kairon-ui.

`kaironctl rehearsal cleanup --report REPORT.json` retries cleanup after an
interrupted run. Use the original cluster context. See the
[rehearsal guide](guides/rehearsal.md) for prerequisites, reproducible scenarios,
consistency limits and remaining hardware verification.

## Advanced operations (experimental)

```text
kaironctl changeplan preview --file PLAN.json [--output PREPARED.json]
kaironctl changeplan apply --file PREPARED.json --output NEW-JOURNAL.json
kaironctl changeplan recover --file JOURNAL.json
kaironctl recovery verify --file RECOVERY.json --report NEW-REPORT.json
kaironctl incident rehearse --bundle REDACTED.tar.gz --file INCIDENT.json --report NEW-REPORT.json [--ai]
kaironctl placement collect --rtts MEASURED-RTTS.json --window 10s --output NEW-TELEMETRY.json
kaironctl placement recommend --telemetry TELEMETRY.json [--max-moves 1] [--min-improvement 10]
                 [--max-pressure 25] [--max-age 120] [--cooldown 3600] [--migration-penalty 0]
```

Change plans apply live allowlisted configuration changes with health gates and
compensation. Recovery and incident commands use independent CSI copies with the
Rehearsal isolation/cleanup contract. Placement commands collect observed traffic
and produce recommendations without applying migrations. Input namespaces come
from the plan; placement reads the cluster graph. These commands use your selected
Kubernetes context and normal UI authentication. Recovery/incident interruptions
use `rehearsal cleanup --report REPORT.json` on the original cluster.
See [advanced operations](guides/advanced-operations.md) for supported scope,
examples, recovery semantics and measurement limitations.

## Wrong-result fixes (claim, wait, export, agent, changeplan, memory-dump)

- **`claim POOL [NAME] --ttl D`** rejects a TTL under 1s (it used to become "no TTL"); `--wait` stops at once with an error when the claim goes `Lost`. `-o json|yaml` prints the claim, and `--dry-run` prints it without creating anything.
- **`wait MACHINE --for phase=X|ip`** exits with "machine/NAME not found" after three consecutive not-found answers, instead of polling to the timeout. `--for delete` still succeeds on a missing Machine.
- **`export create`** fails when a MachineExport of that `--name` already exists with another machine, `--format` or `--ttl` (it used to say "reusing"); an unset `--format`/`--ttl` matches anything. **`export machine`** deletes its MachineExport on every exit, including a failed or interrupted download, unless `--keep`.
- **`agent compile-policy|explain-drops|migration-claim|step-claim`** need `--file FILE` or `--file -` (stdin) and no longer wait on stdin when it is omitted; `--help` shows a sample document. **`agent diagnose`** uses the global `-n` unless `--ns` is given.
- **`changeplan recover`** updates the journal given by `--file` in place and rejects `--output`.
- **`memory-dump get`**: the diagnostics bundle is redacted, but the memory dump (raw ELF core) is not and holds guest secrets. Because it pauses the guest it asks for confirmation (`--yes` without a terminal) and supports `--dry-run`. `memory-dump remove` checks `KAIRON_UI_URL` first.

## Output flags

- **`-o` is a format on list and inspect commands** (`json`, `yaml`; `get` and `describe` also take `name`, `get` also `wide`). The default is a table, and a table's columns do not change. Commands whose output is a file take **`--file FILE`** instead: `sysdump`, `diagnose machine --deep`, `diagnose memory-dump`, `memory-dump get|download`, `export machine|download` (`-` writes to stdout for the exports), `vnc screenshot`, `session screenshot|cat|export`. On those commands `-o`/`--output` still works as a deprecated alias of `--file` and prints a warning on stderr (`session cat` and `session export` took `--out`; that spelling is the deprecated alias there). `diagnose machine` without `--deep` takes `-o json|yaml`; `--file` without `--deep` is an error.
- A bundle or dump never overwrites a file: an existing path fails with "file exists; choose another path or remove it" (`export` resumes a partial file instead).
- **Hand-parsed verbs.** `get`, `describe`, `delete`, `edit`, `scale`, `top`, `trigger`, `volumes`, `start`, `pause`, `resume`, `recover`, `evacuate`, `fence`, `migrate` and a few more parse their own flags. An unknown flag is reported as `unknown flag "--x" for VERB`. `kaironctl VERB --help` lists their flags.
- **Time limits.** Most hand-parsed verbs give up after 30 s (the exceptions: `evacuate --wait` runs for `--timeout`, default 15m). `import ova` has no deadline, because it downloads and scans the OVA; press Ctrl-C to stop it. With `--sha256` **and** `--cpu` **and** `--memory` all given, `import ova` skips reading the OVA (nothing is downloaded or checked; the digest is taken as given). If any of the three is missing the OVA is read, `--sha256` is checked against it, and a mismatch is an error.

## Confirmation and --dry-run on destructive verbs

These verbs ask `<action>? [y/N]` on a terminal. **Without a terminal on stdin (scripts, CI, pipes) they refuse and exit 1 unless `--yes` (`-y`) is given**, and the error names `--yes`. `--dry-run` never asks.

| Verb | Asks | `--dry-run` |
|---|---|---|
| `delete machine NAME`, `delete machine --selector ...` | yes (other kinds delete without a question, as before) | server-side `dryRun=All` for one object; a listing for `--selector` |
| `scale machineset --selector ... --replicas 0` | yes (single and non-zero scales do not ask) | server-side for one object; a listing for `--selector` |
| `backup delete`, `backuppolicy delete`, `fleet delete`, `fleet release-address`, `image delete` | yes | server-side (`image delete`: prints what it would delete and the Machines that use the digest) |
| `guest freeze`, `guest vm-restore`, `guest vm-snapshot-delete`, `runtime catalog delete`, `runtime pools delete` | yes | prints what would be sent; kairon-ui has no server-side dry run, so nothing is checked |
| `credentials remove-ssh-key` | no, but refuses to remove the account's last key unless `--allow-empty` | counts the keys that would go |
| `credentials set-password` | no | validates the arguments, reads no password |
| `backuppolicy create`, `suspend`, `resume`, `fleet create`, `restore` (snapshot), `scale machineset NAME`, `scale machinepool NAME`, `session rm` | no (create, reversible or non-destructive; `session rm` deletes but only the sessions you name) | server-side `dryRun=All` |

A bulk `delete --selector` and `session rm NAME...` try every name even when one fails, print one result line per name and exit 1 if any failed. `container run --rm --detach` is rejected: `--rm` has to wait for the process to exit, so a detached run would leave the Machine behind.

- **`disk attach|detach` and `nic add|remove` `--wait`** polls the Machine every 2s until kairon-node's status shows the change (`status.attachedDisks` lists the disk, or no longer lists it; `status.attachedInterfaces` has the NIC's MAC, or no longer has it), then prints `disk NAME attached|detached` (`interface NAME added|removed`). It gives up after `--timeout` (default 2m), prints an error and exits 1; the spec change stays stored. Without `--wait` the output still says "requested". `--wait` cannot be combined with `--dry-run` or `list`; `--timeout` needs `--wait`. A Machine that is not Running usually times out, because kairon-node only hot-plugs into a running VM.
- **Tables**: `dr status|list` and `machineset history|status` now align their columns with spaces instead of raw tabs (same fields, same order). Scripts that split these tables on a tab character must use `-o json|yaml` or split on whitespace.

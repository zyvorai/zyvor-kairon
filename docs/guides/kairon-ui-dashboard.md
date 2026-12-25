---
title: kairon-ui dashboard
---

# kairon-ui dashboard

`kairon-ui` serves a single-page web console over **HTTPS** (default port
`:18082`; change with `--ui-port=N`, `KAIRON_UI_LISTEN`, or the chart's
`ui.service.port`; see [HTTPS](#https)). It is a client of the [kairon-ui API](kairon-ui-api.md) and
adds no privileged side channel: every button maps onto an existing route, and
the server enforces the real gates (role, namespace, administrator access,
guest agent, Machine phase).

## Signing in

The sign-in page shows live fleet stats (CRD and API-route counts, fed by
`GET /api/v1/auth/config`) and one username-and-password form under the Kairon mark (the username is
pre-filled with `admin`, or the account remembered on this device; "Remember
me" applies to password sign-ins only). The submit handler reads the field
values from the form itself, so browser autofill and password managers work
without any typing events. Servers that still use the legacy shared bearer
token accept it in the password field (it is tried as a token when
username/password sign-in is off or refuses the pair), so there is no separate
token screen. A failed sign-in always reads "Wrong username or password.". SSO appears as an extra button when
configured; see [OIDC](kairon-ui-oidc.md).

- A free-text hint appears under the form when the server provides one
  (`loginHint` in the auth config; it is only sent when at least one named user
  exists). While the seeded admin still has the lab default password it reads
  "Lab default login: admin / Admin@321 - change it before exposing this
  dashboard". An explicit `KAIRON_UI_LOGIN_HINT` replaces that text.
- A fresh Helm install seeds `admin` with a random password. `ui.auth.wellKnownDefault: true`
  (off by default; charts `0.9.0` to `0.10.6` have it on) seeds the lab password
  `Admin@321` instead. An existing `kairon-ui-session` password is never replaced and an
  explicit `ui.auth.defaultAdminPassword` wins. Read, rotate and GitOps notes:
  [Dashboard password](../getting-started.md#dashboard-password).
- `scripts/deploy-remote.sh --with-ui` seeds `admin` with a random password in
  `/etc/kairon/kairon-ui.env` on the host; read it with
  `sudo grep '^KAIRON_UI_DEFAULT_ADMIN_PASSWORD=' /etc/kairon/kairon-ui.env`.
- The sign-in page has a **Where is my password?** section with plain steps,
  these read commands and a copy button, and a **Forgot it?** pointer to
  `kaironctl ui reset-password` / `sudo kairon-ui-reset-password`
  ([first sign-in](../getting-started.md#your-first-sign-in)). It uses the default namespace and Secret names and
  never shows a secret value.
- Named operators (`ui.auth.users`) change their own password from **Account**
  (`POST /api/v1/auth/password`). The seeded `admin` account cannot.
- A session that signed in with the well-known lab password `Admin@321` shows a
  red banner on every page except Account until the password is changed or the
  session ends (the login response carries `defaultPassword: true`; the server
  only reports it while `KAIRON_UI_DEFAULT_ADMIN_PASSWORD` is that exact value
  and the submitted password matches; the flag is stored with the session). It is
  a nudge, not a gate: nothing is blocked.

## Namespaces

The dashboard works in one namespace at a time, **`default`** unless you change it. Pick another from the **ns** selector at the right of the top navigation bar; the list is the namespaces you may use (`GET /api/v1/namespaces`, which honours namespace scoping). The choice is remembered in the browser and applies to every namespaced page, action, console, log and usage-CSV download. Before this selector existed the dashboard only ever showed `default`, because it never sent the `namespace` parameter the API scopes lists by. Changing the selection remounts the current page and re-fetches. Empty lists say which namespace they are scoped to and suggest a first command (for example `kaironctl create NAME --image PATH`).

## Tables

Every list page uses the same table. Once a list has more than five rows (or a
filter is active) a **Filter** box appears: it keeps rows whose columns contain
every whitespace-separated word, case-insensitively, shows "N of M", and says
`No rows match "..."` when nothing is left. Column headers sort, and **CSV**
exports the rows currently shown.

### Bulk power actions (Machines)

Tick rows in the Machines table (the header box selects every row currently
shown, after filtering) to get a bar with **Start**, **Stop** and **Clear**.
Start skips Machines that are already Running or Paused; Stop applies only to
Running ones and asks once for the whole batch. Each Machine is sent as its
own `POST /api/v1/machines/{ns}/{name}/{start|stop}`, one at a time, so a
failure never blocks the rest: the toast names the ones that failed and they
stay selected. Works in the all-namespaces view too. Single-row **Stop** and **Halt** also
ask for confirmation first (a Machine delete already did), and every power
action reports its outcome in a toast.

### All namespaces (Machines, Migrations, Snapshots)

Choose **All namespaces** in the nav selector to list Machines, Migrations and
Snapshots from every namespace you may use in one table, with a Namespace
column; row actions (power, delete, priority, console, logs, details, cancel,
recover) act on the row's own namespace. Every other page, and creating
anything, keeps working in the concrete namespace last selected (Migrate and
Snapshot are hidden for Machine rows, and Restore for Snapshot rows, outside
that namespace). The API form is `GET /api/v1/{machines,migrations,snapshots}?namespace=_all`
(see the [API reference](kairon-ui-api.md)).

### Telecom fields on the Machine form

The Machine create form has a collapsed **CPU pinning, hugepages and devices** section:
topology policy, CPU pinning, hugepages and hugepage size, and a list of
devices (`spec.devices`). It is checked in the form and again by the API
(`POST /api/v1/machines` accepts `topology`, `hugepages`, `cpuPinning` and
`devices`), and devices need the QEMU backend. Nothing in it has been
qualified on telecom hardware; see
[topology-aware placement](machine-topology.md#from-the-dashboard).

### Names and messages in forms

The **Exports**, **Restores** and migration forms offer a searchable list of
Machines or snapshots that says why an entry cannot be used, or will wait; you
can still type a name. The Snapshots form lists Machines and marks those that
cannot be disk-snapshotted. An empty list shows the next step instead of table
headers, with a copyable command for read-only objects. Errors from the API show as
one sentence (for example `Kubernetes: machines "x" not found (HTTP 404)`)
rather than raw JSON. A page whose feature is off shows an explanation, not
an error: Storage and Images when those features are not enabled, and Fleet when the
chart was installed without `fleet.enabled` (see
[Enterprise fleet automation](enterprise-fleet.md)).

### Adding or changing operators after install

`ui.auth.users` only **seeds** the accounts. The chart renders the `kairon-ui-users`
Secret from it when that Secret does not exist yet (the first install that sets
`ui.auth.users`); on every later `helm upgrade`, `kaironctl upgrade` or
`kaironctl config set` the chart keeps whatever the Secret already holds, because
operators change passwords at runtime and an upgrade must not undo that. So
editing `ui.auth.users` (adding an operator, changing `admin` or `namespaces`) on an existing
install has **no effect**. To change the accounts afterwards, edit the Secret's `users.json` key
(a JSON array of `{username, passwordHash, admin, namespaces}`) and restart the dashboard:

```bash
kubectl -n kairon-system get secret kairon-ui-users -o jsonpath='{.data.users\.json}' | base64 -d > users.json
# edit users.json (hashes: kairon-ui -hash-password), then
kubectl -n kairon-system create secret generic kairon-ui-users --from-file=users.json --dry-run=client -o yaml | kubectl apply -f -
kubectl -n kairon-system rollout restart deploy/kairon-ui
```

Local usernames may not start with `oidc:`: that prefix namespaces OIDC session
subjects (see [OIDC](kairon-ui-oidc.md)), which are always treated as valid
sessions, so `kairon-ui` refuses to start when `$KAIRON_UI_USERS_JSON` holds such
a username and refuses to log one in. Rename the account in the `kairon-ui-users`
Secret before upgrading to v0.10.4 or later; the seeded `admin` user is unaffected.

For accounts managed outside Helm (GitOps), point `ui.auth.existingSecret` at your own Secret
instead; the dashboard then refuses in-app password changes (501). The same applies to an install that
began with the seeded default `admin` (no `ui.auth.users`): that account is kept in the
`kairon-ui-session` Secret, and setting `ui.auth.users` later creates `kairon-ui-users` for the first time.
This behaviour is from the chart template (`charts/kairon/templates/all.yaml`, `lookup` of `kairon-ui-users`); the Secret-edit procedure above
has not been run against a live cluster.

## Rate limiting and login lockout

Every route is limited per client address (`-rate-limit-rps`, default 20 requests per second sustained, and
`-rate-limit-burst`, default 40; `0` for rps disables it). On Helm, set `ui.rateLimit.rps` and `ui.rateLimit.burst`
(for example `--set ui.rateLimit.rps=50 --set ui.rateLimit.burst=100`); both default to `null`, which renders no flag so
the defaults above apply, and `rps=0` disables the per-address limit (the login lockout below stays). On top of that, 5 failed logins for one username lock that username
out for 5 minutes (`429` with `Retry-After`), counted per requested username, including unknown ones.

By default the client address is the TCP peer. Behind a `Service`, Ingress or load balancer that is the proxy's own
address, so every client would share one bucket. To key by the real client instead, set both
`ui.rateLimit.trustedProxyHeader` (for example `X-Forwarded-For`) and `ui.rateLimit.trustedProxyCidrs` (the addresses
of your proxies; setting only one of them stops the dashboard at startup):

- The header is read only when the direct TCP peer is inside `trustedProxyCidrs`; otherwise it is ignored, so a client
  that reaches the dashboard directly cannot choose its own bucket.
- Since v0.10.4 the address used is the **rightmost** header entry that is not itself inside `trustedProxyCidrs`
  (each proxy appends the address it saw, so entries further left are client-supplied; v0.10.3 and earlier used the
  leftmost one, which a client could forge). If an entry does not parse as an IP the TCP peer is used instead.
- List **every** proxy hop in front of `kairon-ui` in `trustedProxyCidrs`. If one hop is missing, that hop's address is
  taken for the client and all clients behind it share one bucket.

This logic is covered by unit tests only; it has not been run behind a real proxy or load balancer.

## Navigation

Navigation is grouped into a frosted top bar with a mega-menu (a sheet on small
screens). Routes are hash-based, so every page and Machine is linkable:
`#/machines`, `#/machines/default/web01` (add a tab, such as `/capture` or
`/backup`, to open it there).

| Group | Pages |
|---|---|
| Overview | Overview |
| Compute | Machines, Machine sets, Instance types, Nodes, Storage, Warm pools and claims, Images |
| Lifecycle | Migrations, Migration policies, Snapshots, Snapshot schedules, Restores, Backups |
| Policy | Quotas, Disruption budgets, Network policies, Security groups |
| Operations | Fleet operations |
| AI | Assistant |

Menus: hover a group to preview it, **click to keep it open** (a second click,
<kbd>Esc</kbd> or a click outside closes it). From the keyboard, <kbd>Enter</kbd>,
<kbd>Space</kbd> or <kbd>↓</kbd> on a group opens it and moves focus to the first
page, the arrow keys move between pages, and <kbd>Esc</kbd> returns focus to the
group.

Press <kbd>Ctrl</kbd>/<kbd>⌘</kbd>+<kbd>K</kbd> for the command palette, a
fuzzy finder over every page. The dashboard is dark by default (near-black,
large light-weight type, hairline borders, a frosted nav bar). The sun/moon
button in the nav bar cycles dark, light and follow-the-system (also in the
account menu); the choice is stored in the browser only and the light theme is
fully supported. Colours meet WCAG AA contrast (checked by a unit test over
`web/src/styles/tokens.css`) and animation is switched off under
`prefers-reduced-motion`. The Kairon mark (an open ring with a point in the
gap) is in the nav bar, the sign-in page and the favicon.

## Pages added with the v1 API

| Page | Reads | Notes |
|---|---|---|
| Storage | `GET /api/v1/atlas/{path...}` | Read-only Atlas volumes, pools, backups and health. Needs `ui.atlas.*`, and administrator access when namespace scoping is on; see [Atlas storage](machine-storage-atlas.md#dashboard-storage-page). |
| Warm pools and claims | `GET /api/v1/machinepools`, `/machineclaims` | Warm [MachinePools](machine-pools.md) and the claims bound to them. |
| Backups | `GET /api/v1/machinebackups`, `/machinebackuprestores`, `/machines/{ns}/{name}/backup-chains` | [Machine backups](machine-backup.md), on-node or S3, and their restores (confirmed first; Halt is offered while a restore waits), plus each Machine's [incremental S3 chains](machine-backup-incremental.md) with a Restore button per point. |
| Backup policies | `GET`/`POST /api/v1/machinebackuppolicies`, `POST .../suspend`, `DELETE` | Create, suspend and delete `MachineBackupPolicy` objects and see each selected Machine's chain state. |
| Images | `GET`/`PUT`/`DELETE /api/v1/images` | Upload and serve images to nodes; upload and delete need an administrator. See [image import](machine-image-import.md). |

The list routes honour namespace scoping exactly like the other `namespace`
routes.

## Machine page and drawer

Selecting a Machine in the list opens a drawer with its summary, the main
actions (power, console, migrate, snapshot) and **Open full page**. The
Machine's own page is split into tabs: **Overview** (phase,
usage, timeline, priority, health, fork), **Console** (graphical VNC, text
console, exec, files, logs, each with a one-line description and, when it is
unavailable, the reason), **Disks**, **Network** (how to reach the Machine,
port forwards, hot-add NIC, guest firewall), **Packet capture**, **Backups** (snapshot, VM-state
checkpoints with save, list, restore and delete, back up now, guest filesystem freeze) and
**Danger zone** (halt, hibernate, power-cycle, suspend the VM process, delete). **Open console** is also in the header
while the Machine is Running.

**Expiry.** The New machine form has an **Expires** choice (never by default,
or after 2, 8 or 24 hours). A Machine with a lifetime shows the time left in the
list and on its page, with **Extend** and **Keep forever**, and a note when a
MachineSet will replace it or a claim will be lost. Viewer accounts see the time
but not the buttons. See [max lifetime](agent-sandboxes.md#max-lifetime).

**Unknown is not zero.** When a check or refresh fails, the Overview says the
value is unknown or how old the data shown is. The node count reads `unknown`
for accounts that may not see nodes.

After a power action (start, stop, pause, resume, halt, hibernate) the
Machine shows `Starting…`, `Stopping…` and so on, its power buttons (row,
header, Danger zone and bulk) are disabled, and the list is polled every 1.5 s
until the new phase is reported. After two minutes the dashboard says it is
taking longer than expected and enables the buttons again. This is tracked in
the browser tab, so a reload or another user sees only the reported phase.

A Machine nothing has reported on yet shows `Pending` and has no power button,
except one with no node that is wanted `Stopped`, `Halted` or `Hibernated`: it
shows `Stopped` and offers Start. `kairon-controller` writes that
`status.phase: Stopped` (condition `Ready=False`, reason `PoweredOff`), so
`kaironctl wait NAME --for phase=Stopped` and a stopped fleet import finish. One
still waiting on a MachineImage, instance type, accelerator profile or Atlas
volume keeps `Pending` and says what for.
A Machine or MachineSet that was deleted but is still being cleaned up shows
**Deleting…** with its actions disabled, and the dashboard says when it is gone.
During a checkpoint restore a Machine shows `Restoring`. A Machine that could not
be created offers **Delete and recreate…** and **Delete…**
([details](dashboard-operations.md)). Snapshots are blocked, with the reason, for a Machine without
PVC-backed `spec.volumes`; the Snapshots page can delete a `MachineSnapshot`,
which [releases its data](machine-snapshot-restore.md#deleting-a-snapshot).
Migrate and Snapshot are disabled until a Machine is placed on a node, and
`POST /api/v1/migrations` refuses such a Machine with `409`. Creating a
migration, snapshot or export for a Machine that does not exist answers `404`,
and a snapshot restore naming a new Machine that already exists answers `409`;
nothing is created.

The **Migrations** page lists migrations first. **Migrate a machine** opens the
form, and **Evacuate a node** opens the node picker. On a one-node cluster, or
when no node can receive a VM, the page says migration is unavailable instead of
offering the form; Evacuate stays.

**Packet capture** (its own tab) takes 1 to 30 seconds and an optional filter,
counts down while FluxVM captures, then lists each session with its packet count
or error. Whether a Machine can be captured is FluxVM's decision. A FluxVM that
reports `support` with the capture list has **Start capture** disabled with its
reason when it would refuse, and the filter field disabled when it cannot filter;
with an older one the refusal is shown after trying. Sessions also show how they
were captured and any note, and an `expired` one has no file left to download. The memory figures labelled "host" are the VM's host
footprint, page cache included, not usage inside the guest.

**New machine** offers the images the cluster lists: `MachineImage`s of kind
`disk` (deprecated ones hidden), the uploaded images, and node catalog entries.
A catalog entry can be picked only when every Ready, schedulable node has it,
because the scheduler does not look at catalogs. **Advanced: path on the node**
takes a path as before. Administrators can also give an **OCI image from a
registry** and its `sha256:` digest (`ociImage` and `digest` on
`POST /api/v1/machines`; anonymous pulls only, see
[image import](machine-image-import.md)). Size is a preset or an exact CPU and
memory, with the scheduler's CPU and memory what-if beside it as a warning only.
Without an SSH key the form asks for a confirmation, because it sets no password.

**Disks** and **Network** list every requested `spec.disks` entry and extra
interface as `attaching`, `attached`, `failed` (with the node's reason),
`detaching`, `detach failed` or `not running`, each with its own Detach or
Remove, which asks first. Attach and Add only record the request. Attaching a
claim that does not exist, is being deleted or is `Lost` is refused; a
`Pending` claim is accepted and attached once Bound, and if kairon-ui cannot
read the claim the request is accepted and kairon-node reports any problem.
While a running Machine has `RuntimeConfigReady=False`, its row says
`Change not applied` and it is listed under **Needs attention**.

**Port forwards** (user-mode Machines) can be added and removed on the
**Network** tab. A forward opens a port on the node on all its interfaces, so
both ask first; node ports 1-1023 need an administrator, as on the create form.
A running QEMU VM takes the change without a restart, and each entry shows
whether the node reports it open.

A **power-cycle** shows as requested until the node records it in
`status.lastRestartRequest`; the button stays off meanwhile (up to 5 minutes).
A **failed hibernate** offers Cancel hibernation, cancel and power-cycle, and
Halt; Hibernate is disabled up front for a VM with hot-added CPUs, memory or
NICs. When the QEMU control socket is lost, pause, resume, hibernate, fork,
checkpoints, hot-plug, port forwards and migration are disabled with the reason.

The **Network overview** shows user-mode Machines as `Not applicable` for the
dataplane, with their declared egress policy.

The **Reach** column replaces a bare IP. A QEMU user-mode (NAT) Machine always
reports the private address `10.0.2.15`, which is not reachable from outside, so
the table shows its forwarded ports instead (`NAT · 2222→22`) or `NAT only` when
there are none; a real guest address is shown as is.

Besides phase, placement and
conditions, its **Operations** panel exposes diagnostics and consistency
actions that wrap the per-Machine routes:

- network capture sessions (start, list, download) and effective policy,
- the **Network** panel (Stats, Flows, Drops, Attributed, Effective): the
  Flows and Attributed tabs add PROCESS, HOST and RTT columns when
  FluxVM or PacketWolf includes those fields on the dump; the columns
  are hidden when they are absent. A header badge shows comm/pid and
  guest vs host when any row carries process identity, and is hidden
  when none do. Raw JSON stays below the table. See
  [ebpf-fluxvm-integration.md](../ebpf-fluxvm-integration.md).
- guest-agent command execution (`agent-exec`, see
  [guest exec](machine-guest-exec.md)) and file get/put
  ([guest agent files](machine-guest-agent-files.md)),
- guest filesystem freeze/thaw (guest agent) and VM-state snapshot/restore,
- guest firewall open/close through the guest agent (Windows guests). A rule
  name is 1-64 letters, digits, spaces or `. _ - ( )`, starting with a letter
  or digit, and the port 1-65535; the API enforces the same.

The guest firewall, filesystem freeze and run-a-command controls are disabled, with
the reason, when the Machine lacks the guest agent they need. Other actions that
need an administrator or a specific phase return the server's error text in the
panel rather than being hidden.

The Machine page also shows:

- **Usage**: CPU, memory and disk sparklines for the last 15 minutes. kairon-ui
  samples every 15 s into memory (one hour per Machine), so history is per
  replica and starts empty after a restart. CPU is the lifetime average the
  Machine status reports, not an instantaneous rate.
- **Timeline**: the Machine's Kubernetes Events and condition transitions,
  newest first.
- **Placement** (Pending Machines): which nodes the requested CPU and memory
  would fit, with the reason when they would not.
- **Fork**, **Backup**, **Hot-attach disk** and **Hot-add NIC** forms. They
  write what `kaironctl fork`, `backup`, `disk` and `nic` write; the server
  refuses a Machine that is not Running, or a NIC on a non-`tap` network.

Pause, resume and stop show an **Undo** toast for six seconds.

## Live updates

kairon-ui serves `GET /api/v1/stream`, a Server-Sent Events feed of Machine and
migration changes. The Machines, Migrations, Topology and Network overview
pages refetch within about a second of a change and fall back to polling when
the stream is not connected. The stream pauses while the tab is hidden.

## Overview attention strip

The Overview lists what needs an operator, from fixed rules: failed Machines,
Machines unschedulable for five minutes or more, migrations in `NeedsRecovery`
or in flight for over 30 minutes, nodes not Ready with Machines on them or at
least 90% requested, and quotas at 90% or more. Each finding links to the page
and inspector it concerns. Node findings are hidden from non-administrators
when namespace scoping is on.

## Topology, System and Network overview

- **Topology** shows nodes as lanes, VMs as dots coloured by phase and pods as
  squares. Dragging a Running VM onto another Ready node stages a migration
  that you confirm before anything moves.
- **System** shows Kairon's component health and pods, with a switch to show
  every pod you may see. It needs the `pods` and `events` read rules in the
  `kairon-ui` ClusterRole.
- **Network overview** shows dataplane attach, policy sync, edge identity,
  anti-spoof, conntrack restore and max migration black-hole time per Machine.
  Per-VM flows and attributed drops stay in the Machine page's Network
  panel (PROCESS, HOST and RTT columns appear only when the dataplane
  supplies them).
- **Nodes** gains requested-versus-allocatable bars and a "Will it fit?"
  what-if for a given vCPU and memory size.

## HTTPS

The dashboard carries logins and bearer tokens, so it serves HTTPS by default
everywhere, with no flag to remember:

| How it runs | Certificate |
|---|---|
| Binary or systemd with no certificate set | a self-signed ECDSA certificate generated at startup (names: localhost, loopback, the hostname, every interface address, and `KAIRON_UI_TLS_SANS`); it changes on every restart |
| `-tls-cert`/`-tls-key` (or `KAIRON_UI_TLS_CERT`/`KAIRON_UI_TLS_KEY`) | yours, reloaded when the files change; TLS 1.2 and later |
| Helm | per-pod self-signed by default; `ui.tls.secretName` mounts a `kubernetes.io/tls` Secret (cert-manager, for example); `ui.tls.sans` extends the generated certificate |
| `scripts/deploy-remote.sh --with-ui` | a certificate generated with openssl for the host's names and addresses, installed to `/etc/kairon/ui-tls/`; `--ui-tls-cert`/`--ui-tls-key` bring your own |

```bash
kairon-ui -tls-cert /etc/kairon/ui-tls/cert.pem -tls-key /etc/kairon/ui-tls/key.pem

scripts/deploy-remote.sh HOST USER --with-ui                              # self-signed
scripts/deploy-remote.sh HOST USER --with-ui --ui-tls-cert=c.pem --ui-tls-key=k.pem

helm upgrade --install kairon ./charts/kairon -n kairon-system \
  --set ui.enabled=true --set ui.tls.secretName=dashboard-tls
```

- A certificate without its key (or the reverse) is a startup error, never a
  quiet fall back to HTTP.
- Behind an Ingress, set your controller's backend-protocol annotation in
  `ui.ingress.annotations` (the chart adds none) and terminate TLS for
  browsers with `ui.ingress.tls`.
- Through [Setura](setura-gateway.md), Zyvor's Gateway API implementation, use
  `ui.gateway` instead (off by default): the chart creates a `Gateway` (or
  attaches to yours), an `HTTPRoute` to the dashboard and a `BackendTLSPolicy`
  so Setura speaks HTTPS to the pod and verifies its certificate. The VNC and
  text consoles use the same route.

  ```bash
  KAIRON_GATEWAY_HOST=kairon.example.com KAIRON_GATEWAY_TLS_SECRET=kairon-edge-tls \
    ./scripts/install.sh
  ```
- `kaironctl` reaches the dashboard with `KAIRON_UI_URL=https://...`. For a
  self-signed certificate set `KAIRON_UI_CA=/path/to/cert.pem` to trust it
  without disabling verification. `KAIRON_UI_INSECURE=true` skips verification
  and is for throwaway labs only.
- `kaironctl ui` and the connectivity probe reach the dashboard over HTTPS
  through the API server. Its loopback listener (`127.0.0.1`) is the one plain
  HTTP hop that remains: it never leaves your machine, like `kubectl proxy`.

### Opting out

Plain HTTP is something you ask for by name: `-insecure-http` (or
`KAIRON_UI_INSECURE_HTTP=true`), `ui.insecureHttp: true` in Helm,
`--ui-insecure-http` for `deploy-remote.sh`. It is for a mesh or sidecar that
terminates TLS in front of the pod, or a trusted loopback. Logins and tokens are
clear text on that network, startup logs a warning, and `kaironctl connectivity
test` reports an HTTP-only dashboard as a warning. It cannot be combined with a
certificate: that contradiction is refused at startup. Use `kaironctl ui
--backend-http` to reach such an install.

## Self-test

**Operations › Self-test** boots a CirrOS VM from the server and shows a
coloured log in a terminal-style panel, with a live checklist beside it, a
Cancel button and a JSON report download. It needs an administrator account and
runs one test at a time. See [Self-test](selftest.md).

## Not in the dashboard

Fencing a Machine off a dead node stays in `kaironctl fence`: it records
operator attestation and cross-checks the node's liveness lease, which kairon-ui
does not have the configuration for.

## Node tools

The **Nodes** page opens a per-node panel with these tabs: Capabilities, Image
catalog (clone, rename, read-only, export, clean, delete), Warm pools
(create, claim, delete), Templates, Sandboxes and Egress check. All of them
need a session; mutating calls are logged like any other non-`GET` API call.

## Overview and usage export

The Overview page shows KPI tiles (count-up on load) and a **usage CSV**
download backed by `GET /api/v1/usage.csv?namespace=<ns>`.

## Assistant and agent tools

The Assistant page asks questions and diagnoses resources through
`POST /api/v1/agent/ask` and `GET /api/v1/agent/diagnose/...`. An **Agent
tools** panel posts JSON to the read-only agent-plane routes (compile network
policy, explain drops, flow anomalies, CPU label, confidential projection,
gateway binding, claim step). They only return proposals; nothing is applied.
See [agent plane](agent-plane.md).

## Related

- [kairon-ui API reference](kairon-ui-api.md)
- [High availability](kairon-ui-ha.md), [OIDC](kairon-ui-oidc.md),
  [console RBAC](kairon-ui-console-rbac.md)

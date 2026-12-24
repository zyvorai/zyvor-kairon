# Kubernetes RBAC for Kairon: roles and per-action checks

Two separate features, both off or inert until you opt in:

1. `ClusterRole`s for the `kairon.zyvor.dev` resources, optionally merged into
   the built-in `view`, `edit` and `admin` roles.
2. `ui.auth.rbacActions`: `kairon-ui` asks the API server, per action, whether
   the signed-in operator may do it.

The per-action mode is tested against a fake API server only. It has not been
run against a real cluster's authorizer or a real identity provider.

## Roles

| ClusterRole | Grants |
|---|---|
| `kairon-view` | get, list, watch on every `kairon.zyvor.dev` resource. No guest access. |
| `kairon-edit` | view, plus writes on workload objects (Machines, sets, pools, claims, snapshots, backups, agent sessions, network policies) and guest access: console, logs, exec, files, port-forward, sandbox proxy, packet capture, VM snapshots, fork, power actions. |
| `kairon-admin` | edit, plus disk exports and their download, migrations, protection plans, virtual and Mac networks, migration policies, `guestfs`, memory and diagnostics bundles, and deciding agent approvals and credential grants. |
| `kairon-node-admin` | node runtimes (sandboxes, templates, image catalog, warm pools) and the upload store. Never aggregated; bind cluster-wide. |

Writing `machinequotas` and the cluster-scoped catalogs is left to
cluster-admin, as `ResourceQuota` is. `fleet.kairon.zyvor.dev` resources are
not covered.

`kairon-view` can read whole Machine objects, including inline
`spec.cloudInit`, the same way the built-in `view` role can read a Pod's
environment. Do not put passwords inline if viewers must not see them.

Bind a role directly:

```bash
kubectl create rolebinding dev-kairon --clusterrole=kairon-edit --group=dev -n team-a
```

Or merge them into the built-in roles. This widens what everyone already bound
to `view`, `edit` or `admin` can do, so it is off by default:

```bash
helm upgrade kairon ./charts/kairon -n kairon-system --reuse-values \
  --set rbac.userRoles.aggregate=true
```

With the plain manifests (`deploy/rbac.yaml`), label the roles instead:

```bash
for l in view edit admin; do
  kubectl label clusterrole kairon-$l rbac.authorization.k8s.io/aggregate-to-$l=true
done
```

The `machines/<action>` entries are virtual subresources. No API serves them;
only `kairon-ui` and `kaironctl` ask about them. Someone who may `patch`
Machines can still change `spec.powerState` with `kubectl`.

## Per-action checks in kairon-ui

```bash
helm upgrade kairon ./charts/kairon -n kairon-system --reuse-values \
  --set ui.auth.rbacActions.enabled=true
```

With plain manifests set `KAIRON_UI_RBAC_ACTIONS=true` and apply
`deploy/ui-rbac-actions.yaml`.

Each guest-reaching or changing request must pass a `SubjectAccessReview`
**and** every check it already had (admin account, viewer role, namespace
scoping, `console-allowed-users`). Turning the mode on can only remove access:
a RoleBinding never makes a non-admin able to exec. A failed or unanswered
review refuses the request. Nothing is cached.

### Who is asked about

| Sign-in | Kubernetes user | Groups |
|---|---|---|
| `ui.auth.users[]` account `alice` | `kairon-ui:alice` | none |
| OIDC user `bob@example.com` | `oidc:bob@example.com` | each group claim, prefixed `oidc:` |
| shared `ui.token`, unauthenticated mode | refused | |

`ui.auth.rbacActions.oidcUserPrefix` and `oidcGroupPrefix` change the OIDC
prefixes (`"-"` for none). Set them to kube-apiserver's
`--oidc-username-prefix` and `--oidc-groups-prefix` if one binding should cover
both `kubectl` and the dashboard. Names that would start with `system:` or
`kairon-ui:` are never produced from an identity provider. Groups are read at
sign-in, so a group change applies at the next sign-in; users signed in before
the mode was enabled must sign in again to get groups.

```bash
kubectl create rolebinding alice --clusterrole=kairon-edit --user=kairon-ui:alice -n team-a
kubectl auth can-i create machines.kairon.zyvor.dev --subresource=exec --as=kairon-ui:alice -n team-a
```

### Routes and permissions

All under `/api/v1`. `M` is `machines/{namespace}/{name}`. Resources are in
`kairon.zyvor.dev`.

| Route | Permission |
|---|---|
| `M/console/ticket` (text, VNC) | get `machines/console` |
| `M/console/ticket?kind=guestfs[-rw]` | create `machines/guestfs` |
| `M/exec`, `M/agent-exec` | create `machines/exec` |
| `M/agent-file/get`, `/put` | get, create `machines/files` |
| `M/portforward` | create `machines/portforward` |
| `M/sandbox-http/...` | create `machines/proxy` |
| `M/logs` | get `machines/logs` |
| `M/qga/firewall/*` | update `machines/firewall` |
| `M/forwards` | update `machines/forwards` |
| `M/network-capture`, `M/network-flows`, `M/network-drops` | create (start) or get `machines/networkcapture` |
| `M/diagnostics...` | create, get, delete `machines/diagnostics` |
| `M/vm-snapshot`, `M/vm-snapshots...` | create, get, delete `machines/vmsnapshots` |
| `M/vm-restore-snapshot` | update `machines/vmrestore` |
| `M/start`, `stop`, `pause`, `resume`, `halt`, `soft-reboot` | update `machines/<same>` |
| `M/hibernate`, `M/discard-hibernation` | update `machines/hibernate` |
| `M/restart`, `M/rearm-health-restarts` | update `machines/restart` |
| `M/freeze`, `thaw`, `fsfreeze`, `fsthaw` | update `machines/freeze` |
| `M/fork` | create `machines/fork` and create `machines` |
| `agentsessions/{ns}/{name}/...` | get or create `agentsessions/exec`; `grants` under `agentsessions/grants`; deciding approvals under `agentsessions/approve`; `fork` also creates `agentsessions` |
| `exports/{ns}/{name}/download`, `/link` | get `machineexports/download` |
| `nodes/{node}/sandboxes`, `templates`, `catalog`, `pools`, `egress-check` | cluster-scoped `noderuntimes` (get, create, update, delete) |
| `images/{name}` upload, delete | cluster-scoped `imageuploads` |
| create, delete, patch of Machines, sets, migrations, snapshots, restores, exports, backups, schedules, agent sessions, fleet objects, selftest | the same verb on that resource that `kubectl` needs |
| `migrations/evacuate` | cluster-wide create `machinemigrations` |

Not checked by this mode: list and get routes for objects and status, metrics,
timeline, pressure, cpuset, network stats and drop reasons, inventory of nodes
and images, the Atlas views, the agent-plane helpers (they write nothing) and
password changes. `kairon-ui` reads those with its own ServiceAccount and
filters them as before, so this mode is not a read boundary; use namespace
scoping for that. The route table is `internal/uiapi/rbacgate.go`, and a test
fails when a route is in neither list.

### Limits

- The mode lives in `kairon-ui`. The `kairon-node` relay (including FluxVM
  Studio on it) and FluxVM's own API are protected by their shared tokens, not
  by Kubernetes RBAC; keep those tokens and ports restricted.
- Agent session preview URLs carry no identity, so they return 404 while the
  mode is on.
- A console, port-forward or sandbox connection is checked when it opens.
  Removing a binding does not close an open one, and an issued console ticket
  or export link stays valid for its short lifetime.
- On a Machine with `spec.lifecycle.wakeOnConnect`, connecting still wakes it
  without `machines/start`: the spec asked for that.
- With `ui.auth.rbacConsoleCheck` also on, its `get machines/console` check
  stays required (now for the mapped identity). It is made without groups when
  an export link is followed, so turn it off if you bind groups.

## kaironctl

Verbs that go through `kairon-ui` (`guest`, `console`, `port-forward`, ...) are
checked by the server. `start`, `stop`, `pause`, `resume`, `halt`,
`hibernate`, `restart`, `freeze`, `unfreeze` and the MCP power tool write to
the Kubernetes API with your own credential; set `KAIRON_RBAC_ACTIONS=true` to
have them ask for the same `machines/<action>` permission first. It is a guard
rail, not a boundary.

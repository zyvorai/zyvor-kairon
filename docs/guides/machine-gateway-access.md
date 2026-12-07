# Machine access through Setura

Status: experimental, opt-in, default off. The gateway is
[Setura](setura-gateway.md); the routes are plain Gateway API objects. Checked
against Setura 0.9.1 with a real API server and stand-in Machines, not yet on a
full cluster with a real VM ([verification](setura-gateway.md#verification)).

Today a Machine is reached three ways: a user-mode `spec.network.forwards`
hostPort (SSH, RDP), the node relay (VNC, serial console) and, for the
dashboard only, `ui.gateway` (HTTPRoute + BackendTLSPolicy). This guide adds
the missing piece: publishing a Machine's forwarded SSH/RDP port through a
Gateway API route served by Setura.

## Design

A VM is not a pod, so a route has no Service to point at. For every Machine
that asks for access, kairon-controller maintains, per protocol (`ssh`,
`rdp`), in the Machine's namespace:

| Object | Name | Notes |
| --- | --- | --- |
| Service | `<machine>-gw-<proto>` | selector-less ClusterIP, port 22 / 3389, `targetPort` = the forward's hostPort |
| EndpointSlice | `<machine>-gw-<proto>-kairon` | the Machine's node InternalIP and the hostPort; ready only while the Machine is Running; owned by the Service |
| TCPRoute or TLSRoute | `<machine>-gw-<proto>` | `gateway.networking.k8s.io/v1alpha2`, attached to the configured parent Gateway listener, backend = the Service |

The Service and the route carry an `ownerReference` to the Machine, so
deleting the Machine deletes them. They are labeled
`kairon.zyvor.dev/gateway-access=<machine>`. They deliberately do not use the
`kaironctl expose` label: that controller repoints its Services at the guest
IP, which is not reachable for a user-mode (NAT) guest, whereas the hostPort
forward is bound on the node.

Traffic path (user mode): client -> Gateway listener -> Service/EndpointSlice ->
node IP hostPort -> FluxVM user-mode forward -> guest port. For tap/macvtap the
endpoint is the guest IP and port directly. The node must accept the
connection from wherever the Gateway data plane runs (node firewall).

### Request

```yaml
spec:
  network:
    forwards:                  # required, see "Forwards" below
      - {hostPort: 20022, guestPort: 22}
  access:
    gateway:
      ssh: true                # guest port 22
      rdp: false               # guest port 3389
      hostname: vm1.example.com   # TLSRoute SNI / reported name
      sshListener: ssh-vm1     # optional; parent listener sectionName
      rdpListener: ""          # optional
      autoForward: false       # let the controller add the forward
```

`kaironctl access vm1 --ssh [--rdp] [--hostname H] [--auto-forward]` writes
this; `kaironctl access vm1` shows it; `--off` removes it (the controller then
deletes the Service/route).

### Route kinds

* **TCPRoute** (default, the only kind for SSH): a TCP route has no routing
  key, so the listener port selects the backend and each Machine and protocol
  needs its own listener (see
  [below](#one-listener-one-machine-and-protocol)). Either create
  listeners on your Gateway by hand or with the chart
  (`machineGateway.gateway.listeners`) and name them per Machine with
  `spec.access.gateway.sshListener` / `rdpListener` (or one chart default for a
  single machine), or let the controller do it, see "Managed listeners". The
  controller edits the Gateway only when managed listeners are enabled.
* **TLSRoute**: SNI passthrough, so many Machines can share one listener, but
  only for guest services that speak TLS from the first byte. **Plain SSH cannot
  use it** (an SSH client sends no TLS ClientHello or SNI), so with
  `machineGateway.routeKind=TLSRoute` an `ssh` request gets
  `GatewayReady=False`, reason `RouteKindUnsupported`, and nothing is created.
  Use TLSRoute for `rdp` or TLS-wrapped services only, with `hostname` set.
  `routeKind` is cluster-wide: run TCPRoute if you need SSH.

### One listener, one Machine and protocol

Setura gives a shared TCP listener to the oldest route only, while every route
still reports `Accepted`. Kairon therefore reads all routes of the configured
kind in the cluster and the parent Gateway, and publishes a Machine's protocol
only if nothing else is on its listener:

* the holder is the route already on the listener; among several, the one
  Setura serves (oldest `creationTimestamp`, then `namespace/name`). This
  includes routes Kairon did not create. A route the listener's `allowedRoutes`
  excludes does not count;
* for a free listener wanted by several Machines, the oldest Machine wins
  (then `namespace/name`); of one Machine's `ssh` and `rdp` on one listener,
  `ssh` is taken first;
* everyone else gets `GatewayReady=False`, reason `ListenerInUse`, no route
  (an existing one is deleted with its Service) and no entry in
  `status.access.gateway` for that protocol. It is published automatically
  when the holder releases the listener;
* an older route is never moved onto a listener that is in use, even though
  Setura would prefer it there;
* a route without `sectionName` (no listener named on the Machine or in the
  chart) sits on **every** listener it is allowed on, so it is refused if any of
  them is in use. Name a listener for every protocol;
* with managed listeners, a `kairon-*` listener is kept for the Machine it was
  made for;
* with TLSRoute the unit is listener **and** hostname: different
  `spec.access.gateway.hostname` values share a listener, equal ones do not. An
  exact name and a wildcard that covers it count as different (the exact one is
  served, as Gateway API specifies);
* the message names the holder only if it is in the Machine's own namespace;
  the controller log names it when the Machine is first refused;
* if the routes cannot be listed (RBAC), nothing is created or changed and the
  reason is `ReconcileFailed`.

With `webhook.enabled`, a Machine create, or a change of
`spec.access.gateway`, that names a listener in use is rejected. The webhook is
an early warning; the controller decides. A route that another party creates or
repoints onto a held listener with an older `creationTimestamp` is only noticed
on the next reconcile tick, so restrict who may attach routes with the
listener's `allowedRoutes`.

### Managed listeners

`machineGateway.manageListeners=true` (default false) removes the manual
listener step for TCPRoute. For every Machine/protocol that does not name its
own listener, the controller adds a TCP listener named
`kairon-<ns>-<machine>-<proto>` (names over 63 characters get a hash suffix)
to the parent Gateway, with a port from `machineGateway.listenerPortRange`
(default 30000-30999), and attaches the route to it by `sectionName`. The port
is in `status.access.gateway[].port` with `managed: true`. The listener allows
only TCPRoutes from the Machine's own namespace.

Safety rules:

* only listeners whose name starts with `kairon-` are ever changed or removed;
  everything else on the Gateway is round-tripped untouched, and writes are
  guarded by `resourceVersion` (a concurrent edit gives `ListenerConflict` and
  a retry next tick);
* the Gateway must carry the annotation `kairon.zyvor.dev/manage-listeners: "true"`,
  otherwise `GatewayNotManaged` and no edit. A missing Gateway is
  `ParentGatewayNotFound`; a full range is `ListenerPortsExhausted`;
* a listener is removed when the Machine withdraws access, is deleted, or no
  longer wants that protocol. The controller reads the Gateway once per tick
  while the mode is on, so that cleanup also catches deleted Machines;
* RBAC (only when on): `gateways` get and patch, limited with `resourceNames`
  to the parent Gateway's name. One kairon install per managed Gateway;
* the chart-wide `sshListener`/`rdpListener` defaults are ignored in this mode;
  a per-Machine `sshListener`/`rdpListener` still opts that Machine out;
* your Gateway controller must be able to expose the ports in the range (for
  example, a LoadBalancer Service for the Gateway that lists them).

### Networking modes

* **user** (default): the endpoint is the node's InternalIP and the forward's
  hostPort (below).
* **tap / macvtap**: the endpoint is the guest itself, first cluster-routable
  address of `status.guestIPs` (then `guestIP`; link-local and loopback are
  skipped, as in `kaironctl expose`), on guest port 22 or 3389. No forward is
  needed, and the EndpointSlice follows the guest IP across restarts and
  migrations. Until a routable address exists the reason is `GuestAddressUnknown`.
  Status reports `guestIP`. A tap guest inside its own network namespace
  (`netns: true`) has an address only its node can reach, so it stays
  `GuestAddressUnknown`.
* other modes: `UnsupportedNetworkMode`.

### Forwards (user mode)

The route needs a hostPort. What FluxVM does with `spec.network.forwards`
(read from its code):

* a VM's forwards are part of the network record FluxVM stores; `start`
  (including stop/start) rebuilds QEMU from that record, so a spec edit alone
  is never picked up by a restart;
* FluxVM now has `PUT /v1/vms/{id}/network/forwards` (zyvorai/fluxvm), which
  diffs the list and applies it to a running QEMU guest with `hostfwd_add` /
  `hostfwd_remove`, and records it. kairon-node calls it whenever
  `spec.network.forwards` differs from `status.appliedForwards`, so a forward
  change is live within a reconcile tick. Forwards FluxVM holds that Kairon
  never applied (its own control-path SSH) are kept, with their listen
  address; only forwards Kairon applied earlier and has since dropped are
  removed;
* with an older FluxVM (the endpoint answers 404/405) or a non-QEMU backend the
  change applies only when the Machine is recreated.

Condition behaviour:

* no forward for the guest port: `GatewayReady=False`, `ForwardMissing`, with
  the exact entry to add;
* `autoForward: true`: the controller adds the forward itself (lowest free port
  in `machineGateway.autoForwardPortRange`, default 20000-29999, unused by any
  Machine's forwards on that node), which kairon-node then applies live;
* `ForwardsPending=True` (general, always on): `spec.network.forwards` differs
  from `status.appliedForwards`. It clears when the hot-add succeeds; if it
  stays True, FluxVM cannot change forwards here (see above).

### Status

`status.access.gateway[]` lists, per protocol: `address` (parent Gateway
`status.addresses[0]`), `hostname`, `port` (the listener's port), `listener`,
`managed`, `routeKind`, `route`, `service`, and the target: `hostPort` +
`nodeIP` (user mode) or `guestIP` (tap/macvtap). `GatewayReady` condition:

| Reason | Meaning |
| --- | --- |
| `Ready` (True) | the parent Gateway reports `Accepted=True` for the route |
| `MachineGatewayDisabled` | access requested but the chart feature is off |
| `GatewayAPINotInstalled` | the route kind is not served by the API server |
| `ParentNotConfigured` | no `machineGateway.parentRef.name` |
| `ForwardMissing` | no hostPort forward for the port |
| `UnsupportedNetworkMode` | network mode is not user, tap or macvtap |
| `GuestAddressUnknown` | tap/macvtap guest has no cluster-routable IP yet |
| `ListenerInUse` | another Machine, protocol or route holds the listener ([rules](#one-listener-one-machine-and-protocol)) |
| `RouteKindUnsupported` | ssh requested while routeKind is TLSRoute |
| `GatewayNotManaged` / `ParentGatewayNotFound` / `ListenerConflict` / `ListenerPortsExhausted` | managed listeners, see above |
| `NodeAddressUnknown` | Machine unscheduled or node has no InternalIP |
| `RoutePending` | no Gateway controller has reported on the route yet |
| `RouteNotAccepted` | parent says `Accepted=False` or `ResolvedRefs=False` (reason copied) |
| `ReconcileFailed` | API error (check RBAC) |

With the Gateway API CRDs absent the controller does one discovery request per
tick (only while some Machine requests access), writes the condition, and
carries on; it never crash-loops.

## Install

Setura with the experimental CRDs (TCPRoute `v1alpha2` is not served by the
standard channel; on standard 1.6 or later set `machineGateway.apiVersion=v1`):

```sh
GATEWAY_API_CHANNEL=experimental SETURA_SERVICE_TYPE=LoadBalancer ./scripts/install-setura-gateway.sh
```

That script leaves an existing Setura and existing CRDs as they are. Then let
the chart create the parent Gateway `kairon-machines` in the release namespace:

```yaml
# machines.yaml
machineGateway:
  enabled: true
  gateway:
    create: true
    listeners:                      # one per Machine and protocol (TCPRoute)
      - {name: ssh-vm1, port: 2201, namespace: default}
      - {name: rdp-vm1, port: 3401, namespace: default}
```

```sh
helm upgrade --install kairon charts/kairon -n kairon-system -f machines.yaml
kaironctl access vm1 --ssh --ssh-listener ssh-vm1 --auto-forward
kaironctl access vm1                     # address, port, GatewayReady
```

Or attach to a Gateway you manage:

```sh
helm upgrade --install kairon charts/kairon -n kairon-system \
  --set machineGateway.enabled=true \
  --set machineGateway.parentRef.name=edge \
  --set machineGateway.parentRef.namespace=gateway-system
```

With `routeKind: TLSRoute` the chart's listeners are `TLS` passthrough and may
be shared, selected by `spec.access.gateway.hostname`.

The Gateway's listener must allow routes from the Machine's namespace
(`allowedRoutes`), and cross-namespace parentRefs need no ReferenceGrant (only
backendRefs do, and those are same-namespace). RBAC is added only when enabled:
services (get/create/patch/delete), endpointslices (get/create/update), the one
route kind (get/list/create/patch/delete) and gateways (get, limited to the parent
Gateway's name; plus patch with `manageListeners`).

Disabling the feature later stops reconciling; objects already created stay
until their Machine goes away (the controller no longer has the RBAC to delete
them) -- remove access with `kaironctl access --off` first.

## Console (Veyron) integration

`PUT /vms/:ns/:name/expose` can switch to this by patching the Machine
(merge patch, `application/merge-patch+json`, same ServiceAccount permissions
it already has on `machines`):

```json
{"spec": {"access": {"gateway": {"ssh": true, "autoForward": true}}}}
```

then read `status.access.gateway[]` (address/hostname/port) and the
`GatewayReady` and `ForwardsPending` conditions from the Machine to render the
connection string and any "needs restart/recreate" hint. Removal is
`{"spec": {"access": null}}`. The console can fall back to its existing
behaviour while `GatewayReady` is not `True`.

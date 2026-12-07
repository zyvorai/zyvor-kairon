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

Traffic path: client -> Gateway listener -> Service/EndpointSlice -> node IP
hostPort -> FluxVM user-mode forward -> guest port. The node must accept the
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

### Route kinds, honestly

* **TCPRoute** (default): a TCP route has no routing key, so the listener
  port selects the backend. One listener per Machine and protocol (Setura gives
  a shared listener to the oldest route only, while every route still reports
  `Accepted`, see [limits](setura-gateway.md#what-kairon-relies-on-in-setura)):
  create the listeners on your Gateway or let the chart do it
  (`machineGateway.gateway.listeners`), and name them per Machine with
  `spec.access.gateway.sshListener` / `rdpListener` (or one chart default for
  a single machine). The controller never edits the Gateway.
* **TLSRoute**: SNI passthrough, so many Machines can share one listener, but
  only for guest services that speak TLS (an SSH daemon does not; this suits
  a TLS-wrapping proxy in the guest, or RDP only where the client sends SNI).
  Set `machineGateway.routeKind=TLSRoute` and `hostname`.

### Forwards

The route needs a hostPort to target. `spec.network.forwards` is read only
when the FluxVM runtime is created (the admission webhook already warns that
an edit to a running Machine has no effect); a plain stop/start reuses
FluxVM's kept config. So:

* no forward for the guest port: `GatewayReady=False`, reason `ForwardMissing`,
  message with the exact entry to add;
* `autoForward: true`: the controller adds `{hostPort, guestPort}` itself,
  choosing the lowest port in `machineGateway.autoForwardPortRange` (default
  20000-29999) not used by any Machine's forwards on that node. It takes
  effect when the runtime is next created;
* `ForwardsPending` (new, general, always on): kairon-node now records the
  forwards the runtime was created with in `status.appliedForwards`; when
  `spec.network.forwards` differs, the Machine gets `ForwardsPending=True`
  saying the change is not live yet. Runtimes created before this release
  have no record and get no verdict.
* only `network.mode` user (the default) is supported; other modes get
  `UnsupportedNetworkMode`.

No hot-add of forwards: FluxVM's create call is the only place forwards appear
in this codebase.

### Status

`status.access.gateway[]` lists, per protocol: `address` (parent Gateway
`status.addresses[0]`), `hostname`, `port` (the listener's port), `routeKind`,
`route`, `service`, `hostPort`, `nodeIP`. `GatewayReady` condition:

| Reason | Meaning |
| --- | --- |
| `Ready` (True) | the parent Gateway reports `Accepted=True` for the route |
| `MachineGatewayDisabled` | access requested but the chart feature is off |
| `GatewayAPINotInstalled` | the route kind is not served by the API server |
| `ParentNotConfigured` | no `machineGateway.parentRef.name` |
| `ForwardMissing` | no hostPort forward for the port |
| `UnsupportedNetworkMode` | not user-mode networking |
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
route kind (get/create/patch/delete) and gateways (get).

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

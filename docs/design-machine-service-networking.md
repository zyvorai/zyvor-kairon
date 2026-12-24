# Design: Services and NetworkPolicy for Machines

**Status: milestone 1 built (experimental), the rest not built.** A Machine has
no Pod, so nothing in Kubernetes that selects Pods selects it. Kairon facts
below were read from the code on 2026-12-24. Behaviour of Kubernetes and CNI
plugins that was not tested here says so.

## The problem

- A Service selects Pods by label. It cannot select a Machine.
- A NetworkPolicy selects Pods by label. It cannot select a Machine, neither as
  the protected side nor as a `podSelector` peer.
- The default Machine network is QEMU user-mode NAT: the guest address
  (`10.0.2.x`) exists only inside the VM.
- A `netns: true` guest has a link-local `169.254.x.x` address, reachable only
  on its node. A [`VirtualNetwork`](guides/virtual-networks.md) guest is not
  reachable from its own host.
- `kaironctl expose MACHINE` covers one Machine with a routable guest IP.

Only a guest on a bridged tap (or macvtap) network that the cluster's nodes
route to has an address a Pod can use.

## Designs compared

| Design | Services | NetworkPolicy on Machines | Cost and risk |
|---|---|---|---|
| **A. Controller writes EndpointSlices from a Machine label selector** | Yes, for routable guests | No | Small. No new RBAC, no new image, no data path of its own |
| **B. One proxy Pod per Machine** | Yes, with ordinary Pod selectors, and could front user-mode forwards | Partly: ingress *through the proxy* only | A Pod, an image and a hop per Machine; the controller needs `pods create` in user namespaces |
| **C. Machine NIC on the pod network** (a per-Machine Pod whose netns holds the tap, as KubeVirt does) | Yes | Yes, both directions, by the CNI | FluxVM would have to create the tap inside a Pod netns and the VM's life would be tied to that netns. Large change in both projects, plus migration addressing |
| **D. Multus secondary network** | No: secondary interfaces are not Service endpoints | No: NetworkPolicy covers the primary interface | Attaches networks to Pods; a Machine has none to attach to |
| **E. Cilium External Workloads** (`spec.network.ciliumAttach`) | Would, with an agent in the guest | Would, with an agent in the guest | Deprecated in Cilium 1.17 and [removed in 1.18](https://docs.cilium.io/en/v1.18/operations/upgrade/) |

Notes:

- **B** looks like it gives NetworkPolicy, but the guest keeps its own address
  and, for user-mode, the node port. Anyone who can reach those goes around the
  proxy, and the guest's own outbound traffic never passes it. A policy that
  holds only if clients choose the right address is not a boundary. It also
  lets a compromise of `kairon-controller` create Pods, which is close to
  running anything in any namespace.
- **C** is the only design here in which `NetworkPolicy` means what it says. It
  is the right long-term target and needs its own design with FluxVM.
- **E** needs more than the `CiliumExternalWorkload` object Kairon creates: the
  Cilium agent ran *inside* the external VM, and Kairon installs none. Treat
  `ciliumAttach` as not attaching a Machine to anything by itself, and as
  unavailable on Cilium 1.18 or later.

## Milestone 1: Machine Services (built)

A Service with no pod selector, one label and one annotation:

```yaml
apiVersion: v1
kind: Service
metadata:
  name: web
  labels:
    kairon.zyvor.dev/machine-service: "true"
  annotations:
    kairon.zyvor.dev/machine-selector: app=web
spec:
  ports:
    - port: 80
      targetPort: 8080
```

or `kaironctl expose --selector app=web --name web --port 80 --target-port 8080`.

`kairon-controller` keeps the EndpointSlice `web-kairon` with one endpoint per
selected Machine, so ClusterIP, DNS, NodePort and LoadBalancer work as for any
Service. A MachineSet or MachinePool whose template carries the label scales the
backends.

A Machine is a backend only when all of these hold:

- same namespace as the Service, with every label of the selector;
- `status.phase` is `Running` and it is not being deleted;
- `spec.network.mode` is `tap` or `macvtap`, with no `virtualNetwork`;
- `status.guestIP` is IPv4, not loopback, link-local or unspecified, and not a
  Node's address.

Its endpoint is `ready` unless the Machine's `Ready` condition is `False`
([health probes](guides/machine-health-probes.md)). Two Machines reporting one
address give one endpoint.

Rules that fail closed: an empty or malformed selector gives no endpoints (never
"every Machine"); a Service that also has `spec.selector` gets none from Kairon;
only `key=value` terms are supported; if Nodes cannot be listed the slice is
left as it was.

Requirements and limits:

- The guest IP must be routable from every node that runs a client. Kairon does
  not check reachability. A macvtap guest cannot be reached from its own host,
  so Pods on that node fail.
- `status.guestIP` comes from the guest agent, `learnIP` or a DHCP lease. With
  none of them there is no endpoint.
- IPv4 only. A named `targetPort` falls back to the Service port. At most 1000
  backends.
- Warm MachinePool members carry the template labels, so they receive traffic
  if the selector matches them.
- Changes follow the controller's tick, not the instant a Machine changes.
- Removing the `machine-service` label leaves the last EndpointSlice behind:
  delete `NAME-kairon` or the Service. Deleting the Service deletes the slice.

## What still does not work

- **Kubernetes NetworkPolicy is not enforced for Machines.** A policy whose
  `podSelector` matches the labels of Machines does nothing to them. A Machine
  Service restricts nothing: every Pod that can route to a guest IP can reach
  it, with or without the Service.
- A policy on the *client* Pod still governs that Pod's egress. Because a
  Machine is not a Pod, only `ipBlock` can name it, and the address changes
  when the guest's address does.
- `MachineNetworkPolicy` is separate and is enforced by FluxVM at the VM edge
  for tap and macvtap Machines. Its `allowCidrs`, `denyCidrs` and `allowPorts`
  match the guest's *outbound* traffic. It is not an ingress allow list. Use a
  firewall in the guest to restrict who connects.
- `spec.cilium.sync` writes a `CiliumNetworkPolicy`. Cilium applies it to Pods
  and other Cilium endpoints, never to Machines. A selector such as `app: web`
  **also selects Pods** with that label and restricts them.
- Services do not reach user-mode, `netns` or `VirtualNetwork` Machines.

## Security

- **Who can steer traffic.** Whoever can create a Service in a namespace can
  have the controller write endpoints for that namespace's Machines, without
  holding `endpointslices` rights. It cannot reach another namespace's Machines.
- **The guest reports its own address.** A compromised guest that is selected
  can claim an address that is not its own and pull the Service's clients to
  it, for example to another Pod. Node addresses and loopback and link-local
  ranges are refused; Pod and Service addresses are not, because Kairon does
  not know those ranges. It was already a backend that could read or proxy the
  requests; this lets it redirect them without carrying them.
  `kaironctl expose MACHINE` has had the same property, without the node check.
  `antiSpoof` on a bridged tap limits what a guest can send, not what its agent
  reports.
- **RBAC.** Unchanged: the controller already lists Services and gets, creates
  and updates EndpointSlices.

## Later milestones, in order

1. User-mode Machines as backends through their `forwards` (node IP and host
   port), only when the Machine's egress policy lets replies out.
2. Refuse reported addresses inside the cluster's Pod and Service ranges, or
   require an address Kairon assigned.
3. An ingress allow list in `MachineNetworkPolicy`, which needs FluxVM support.
4. Design C, so that `NetworkPolicy` applies to Machines.

## Decisions for the owner

- Is design C wanted? It is the only one that gives real NetworkPolicy, and it
  changes FluxVM as much as Kairon.
- Should `spec.network.ciliumAttach` be deprecated or removed, given upstream?
- Should `spec.cilium.sync` refuse a selector that can match Pods?

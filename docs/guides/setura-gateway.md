# Setura gateway

[Setura](https://github.com/zyvorai/zyvor-setura-gateway) is Zyvor's Gateway
API implementation, and the gateway Kairon is documented with. Kairon can use it
for two things, both opt-in and **off by default**:

* the dashboard (`ui.gateway.*`): HTTPS to browsers, HTTPS with certificate
  verification to the pod, WebSocket consoles on the same route;
* Machine SSH/RDP (`machineGateway.*`), described in
  [Machine access](machine-gateway-access.md).

## Install

```sh
kubectl create namespace kairon-system
kubectl -n kairon-system create secret tls kairon-edge-tls --cert=fullchain.pem --key=privkey.pem
KAIRON_GATEWAY_HOST=kairon.example.com KAIRON_GATEWAY_TLS_SECRET=kairon-edge-tls \
  SETURA_SERVICE_TYPE=LoadBalancer ./scripts/install.sh
```

`scripts/install.sh` runs `scripts/install-setura-gateway.sh` first, which
installs Setura and the `setura` GatewayClass **only if the cluster has no
Setura yet** (a GatewayClass with controller `zyvor.dev/setura-gateway`). An
existing Setura is never changed. Installing needs the `setura` CLI on PATH
([releases](https://github.com/zyvorai/zyvor-setura-gateway/releases)); it
applies the equivalent of

```sh
setura gateway install --namespace setura-system --expose-gateway-ports | kubectl apply -f -
```

plus the Gateway API CRDs when the cluster has none
(`GATEWAY_API_VERSION`, default v1.7.0; `GATEWAY_API_CHANNEL`, default
`standard`; use `experimental` if you also want Machine access). It then checks
that Setura accepted the `HTTPRoute` and the `BackendTLSPolicy`.

Without a certificate the installer stops; `KAIRON_GATEWAY_PLAIN_HTTP=1` serves
plain HTTP on port 80, with logins in clear text.

Helm alone does the same (Setura already installed):

```sh
helm upgrade --install kairon charts/kairon -n kairon-system \
  --set ui.enabled=true --set ui.gateway.enabled=true \
  --set 'ui.gateway.hostnames[0]=kairon.example.com' \
  --set ui.gateway.tlsSecretName=kairon-edge-tls
```

## What the chart creates

| Object (release namespace) | Notes |
| --- | --- |
| Gateway `kairon-ui`, class `setura` | only when `ui.gateway.parentRef.name` is empty; HTTP `80`, HTTPS `7443`; with one hostname the listeners carry it, so other dashboards can share the ports |
| HTTPRoute `kairon-ui` | to the dashboard Service, including the WebSocket consoles and the event stream |
| HTTPRoute `kairon-ui-redirect` | port 80 to HTTPS (with a certificate) |
| BackendTLSPolicy `kairon-ui` | Setura speaks TLS to the pod and verifies it; a certificate it cannot verify gives `502`, never plaintext |
| Secret `kairon-ui-backend-tls`, ConfigMap `kairon-ui-ca` | the pod's certificate and its CA, only when you bring neither `ui.tls.secretName` nor a trust anchor |

The generated certificate is kept across `helm upgrade` and reissued when its
names change. A render without cluster access (`helm template`, Argo CD) issues
a new one every time: use your own certificate there, with
`ui.tls.secretName`, `ui.gateway.backendTLS.hostname` and
`ui.gateway.backendTLS.caCertificateRefs` (a ConfigMap holding `ca.crt`) or
`wellKnownCACertificates: System`.

To attach to a Gateway you already run, set `ui.gateway.parentRef`. The chart
then renders only the route and the policy.

## Things to check

* **Ports.** Setura's Service carries 80 and 443. Port 7443 and every Machine
  listener need Setura to run with `--expose-gateway-ports` (or to be installed
  with `--listener-port N`). `install.sh` warns when the port is missing.
* **Address.** With the default ClusterIP Service the Gateway is reachable only
  inside the cluster. Use `SETURA_SERVICE_TYPE=LoadBalancer` at install time, or
  change the Service.
* **NetworkPolicy.** With `ui.networkPolicy.enabled`, add the Setura pods
  (namespace `setura-system`) to `ui.networkPolicy.allowIngressFrom`.
* **Rate limiting.** Behind a proxy every browser shares one source address.
  Set `ui.rateLimit.trustedProxyHeader=X-Forwarded-For` and
  `ui.rateLimit.trustedProxyCidrs` to the Setura pod network
  ([details](kairon-ui-dashboard.md#rate-limiting-and-login-lockout)).
* **OIDC.** `ui.oidc.redirectURL` must name the gateway host and port.
* **Setura installed with its 0.9.1 Helm chart** lacks RBAC for TCPRoute and
  BackendTLSPolicy, so neither is served (Setura `docs/install.md`).
  `setura gateway install` is not affected.

## What Kairon relies on, in Setura

Checked against Setura 0.9.1.

| Kairon uses | Setura | Where in Setura |
| --- | --- | --- |
| HTTPRoute, RequestRedirect, upgrade (WebSocket), preserved `Host` | supported | `docs/builtin-gateway.md`, `internal/gateway/filters.go` |
| BackendTLSPolicy v1, CA from a ConfigMap, fail closed | supported; not yet verified by an upstream conformance run | `internal/gateway/backendtls.go`, `docs/gateway-api-1-5.md` |
| TCPRoute v1/v1alpha2 on TCP listeners | supported, **one route per listener** (Kairon enforces it, see below) | `internal/gateway/l4route.go`, `kube_gw15.go` |
| TLSRoute, TLS passthrough | supported | `internal/gateway/tlsroute.go`, `docs/grpc-tls-routes.md` |
| Selector-less Service with an EndpointSlice on a node IP | supported (ports matched by name) | `internal/gateway/kube.go` |
| Gateway `status.addresses` | the Setura Service's LoadBalancer address, else its ClusterIP | `internal/gateway/kube_addr.go` |
| Service ports for listeners | only with `--expose-gateway-ports` or `--listener-port` | `internal/gateway/kube_addr.go`, `docs/install-options.md` |

No `setura.zyvor.dev/*` annotation is needed.

Limits that affect Kairon:

* **A TCP listener serves one Machine and protocol.** Setura sends every
  connection to the oldest route on the listener (ties: `namespace/name`) and
  reports the other routes `Accepted=True` as well, so route status cannot show
  who is served. Kairon works it out itself and publishes no route for anyone
  else: they get `GatewayReady=False`, reason `ListenerInUse`
  ([rules](machine-gateway-access.md#one-listener-one-machine-and-protocol)).
  Setura still accepts a second route that something other than Kairon creates.
* **One process serves all Gateways**, so a TCP port can be used by only one
  listener in the whole cluster.
* Ports below 1024 are bound at port+8000, so do not combine them with listener
  ports in 8000-9023; 19000 is Setura's admin port.
* TLSRoute needs a client that sends TLS with SNI; plain SSH is dropped.
* With a NodePort Service, `status.access.gateway[].port` is the listener port,
  not the node port.
* Setura has not passed the upstream Gateway API conformance suite.

## Verification

The dashboard route (HTTPS, redirect, certificate verification and its failure,
login, console WebSocket including 45 s idle, event stream) and Machine access
(TCPRoute SSH, TLSRoute passthrough, removal) were run with Setura 0.9.1,
Kubernetes 1.34 API server, Gateway API 1.7.0 experimental CRDs and real
`kairon-ui` and `kairon-controller` processes outside pods. The Machine, its
node relay and its SSH server were stand-ins. **Not tested:** a cluster with
kubelets and Services, Setura running as a pod, a LoadBalancer, a real VM.

The `ListenerInUse` handling was run the same way with TCPRoute (chart RBAC,
two stand-in SSH servers): two Machines on one listener, another namespace, a
restart, release by the holder, a foreign route, and two Machines created
together. TLSRoute hostnames, managed listeners and the webhook check are
covered by unit tests only.

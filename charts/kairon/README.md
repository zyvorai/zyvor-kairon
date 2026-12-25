# Kairon Helm chart

Installs the Kairon controller, the per-node `kairon-node` DaemonSet, the CRDs and, optionally, the dashboard
(`kairon-ui`), the admission webhook, the console relay and the migration and CSI pieces. Defaults are an **evaluation**
profile. The authoritative reference is [`values.yaml`](values.yaml) (every value is commented); this page lists the ones
you will need. The step-by-step guide is [`docs/getting-started.md`](../../docs/getting-started.md).

Needs a Kubernetes cluster and, on each VM node, a running FluxVM daemon (`node.fluxvmURL`, default
`http://127.0.0.1:7788`). `kairon-node` is the only component that calls FluxVM; see
[Kairon with FluxVM](../../docs/guides/kairon-with-fluxvm.md).

## Version requirement: FluxVM authentication

The value `fluxvm.tokenSecretName` needs **chart 0.10.14 or newer** (verified with 0.10.14). Chart 0.10.12 and earlier do not have it: setting it there is
silently ignored, the node gets no token, and a FluxVM with any `[[auth.tokens]]`, `[[auth.users]]` or OIDC entry answers
`401` to every call (Machines go to `Error`, `kaironctl doctor` stays green). With 0.10.12 or earlier, run FluxVM
without authentication. See [Running Kairon against an authenticated FluxVM](../../docs/guides/fluxvm-authentication.md).

## Install

> **Licence: an Order comes first.** Kairon is source-available under the [Zyvor Production Licence v2.0](https://github.com/zyvorai/zyvor-kairon/blob/main/LICENSE).
> Under the [Free Use Addendum](https://github.com/zyvorai/zyvor-kairon/blob/main/FREE-USE-ADDENDUM.md), you
> may evaluate for 60 days on any number of nodes (no production use) and use up to 3 nodes, production
> included, without an Order; beyond that, subject to its terms (section 2), a paid Order is required. FluxVM is covered by the same licence. See [NOTICE](https://github.com/zyvorai/zyvor-kairon/blob/main/NOTICE).

```bash
# before the first install, on every VM node
sudo install -d -o 65532 -g 65532 /var/lib/kairon-node/image-cache
kubectl label node NODE kairon.zyvor.dev/capable=true

kaironctl install --set node.imageCacheDir=/var/lib/kairon-node/image-cache --wait --timeout 8m
# or with Helm and the published chart (the verified path is kaironctl, see getting-started)
helm upgrade --install kairon oci://ghcr.io/zyvorai/charts/kairon --version 0.11.0 \
  -n kairon-system --create-namespace --set node.imageCacheDir=/var/lib/kairon-node/image-cache
```

The Helm form was not run in the clean-room test; the `kaironctl install` form was.

## Values that matter

| Value | Default | What it does |
|---|---|---|
| `node.imageCacheDir` | `""` (off) | Host directory where `kairon-node` caches downloaded images. Must be owned by UID 65532. Without it a Machine using `spec.image.source` is refused, and the self-test cannot run |
| `node.fluxvmURL` | `http://127.0.0.1:7788` | Where `kairon-node` finds the FluxVM daemon. The DaemonSet runs with `hostNetwork: true`, so this is the host's loopback |
| `node.nodeSelector` | `kairon.zyvor.dev/capable: "true"` | Only labelled nodes get a `kairon-node` |
| `node.imageRoot` | `/var/lib/fluxvm/images` | Directory image paths must be under |
| `node.containerMountAllow` | `[]` | `namespace=/path` (or `*=/path`) host paths native container Machines may bind mount. Empty refuses all |
| `node.diskDirs` | `[]` | Host directories with VM disks, read-only into the node. Needed for MachineExport and cloning a halted Machine |
| `node.interval` | `10s` | Reconcile resync tick |
| `node.healthPort`, `controller.healthPort` | `32302`, `32301` | Health ports; the node shares the host's port space |
| `fluxvm.tokenSecretName`, `fluxvm.tokenSecretKey` | `""`, `token` | Bearer token for an authenticated FluxVM. Needs chart 0.10.14 or newer, see above |
| `controller.replicaCount`, `controller.leaderElection.enabled` | `1`, `true` | Controller HA (replicas are about HA, not throughput) |
| `controller.image.tag`, `node.image.tag`, `ui.image.tag` | `""` | Empty means `v` plus the chart `appVersion`. See the upgrade pitfall below |
| `ui.enabled` | `false` | The dashboard is off by default. With it on, a random `admin` password is made and kept in Secret `kairon-ui-session` (`kaironctl install` prints it once). The certificate is self-signed and changes on each restart unless `ui.tls.secretName` is set |
| `console.enabled`, `console.vmSocketDir` | off | The VNC console relay; `vmSocketDir=/var/lib/fluxvm/instances` mounts FluxVM's per-VM directory |
| `webhook.enabled`, `webhook.tlsSecretName`, `webhook.caBundle` | off | Admission webhook (`failurePolicy: Fail`). The chart does not make the certificate |
| `migration.enabled` | off | mTLS live-migration peer; needs Secret `kairon-migration-tls` |
| `node.networkDefaultDeny`, `ui.auth.namespaceScoping.enabled` | off | Hardening, on in the production profile |

Check every `--set` key against [`values.yaml`](values.yaml); `make docs-check` does this for the docs.

## Install profiles

- **Evaluation** (the defaults): webhook, migration TLS and namespace isolation off. Nothing to prepare beyond the image
  cache directory and the node label.
- **Production** (`-f values-production.yaml`, or `kaironctl install --profile production`): turns on the webhook,
  migration mTLS, network default-deny, namespace-scoped dashboard authorization and a 30 s node interval. It needs the
  webhook TLS Secret and CA bundle and the `kairon-migration-tls` Secret first; the install stops with a message if the
  webhook ones are missing. The helper script's webhook certificate is valid **30 days**; with `failurePolicy: Fail` an
  expired one blocks every Machine write. Use cert-manager or your own CA. Details:
  [Evaluation vs production](../../docs/getting-started.md#evaluation-vs-production).

## Upgrade

```bash
kaironctl upgrade --check   # changes nothing
kaironctl upgrade           # keeps your values, applies the CRDs first
```

Not run in the clean-room test. Rules that apply either way:

- Helm never upgrades `crds/`. Apply the target release's CRDs first (`kaironctl upgrade` does), with
  `kubectl apply --server-side --force-conflicts -f deploy/crd.yaml`: without `--force-conflicts` the apply is refused
  because Helm owns those fields.
- With plain Helm use `--reset-then-reuse-values` (Helm 3.14 or later), which `kaironctl upgrade` also does: the new
  chart's defaults, then your earlier overrides. Do not use `--reuse-values` across releases: values the new chart adds
  are missing, and upgrading to 0.11.0 that way fails to render.
- **Image pin pitfall:** if an earlier install set `controller.image.tag`, `node.image.tag` or `ui.image.tag` (for
  example to `v0.10.2`), those pins are kept and the new chart keeps running the old images. Clear them in the same
  upgrade, for example `--set controller.image.tag= --set node.image.tag= --set ui.image.tag=` (empty means `v` plus
  `appVersion`), then check `kaironctl version --server`.
- Without `--reset-then-reuse-values` or the same `-f`/`--set` flags, Helm resets to chart defaults and silently drops
  hardening.
- Rollback (`kaironctl rollback`, `helm rollback`) does not revert CRDs; read [CRD versioning](../../docs/guides/crd-versioning.md).

## Uninstall

```bash
kaironctl delete machine --selector KEY=VALUE   # refuses to uninstall while Machines exist
kaironctl uninstall
```

Not run in the clean-room test. Delete pools, sets, backups and images first: their finalizers need a running Kairon.
Helm never deletes CRDs, the namespace, the node labels, the image cache directory or FluxVM's data. To remove the CRDs
(and every remaining Kairon object): `kubectl get crd -o name | grep kairon.zyvor.dev | xargs kubectl delete`.

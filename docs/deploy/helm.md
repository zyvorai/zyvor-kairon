---
sidebar_position: 1
title: Helm (Kubernetes)
---

# Deploy with Helm

The chart and images are published to GitHub Container Registry on every release.
`kaironctl` embeds the same chart, so you do not need a `helm` binary either.

> **Licence: an Order comes first.** Kairon is source-available under the [Zyvor Production Licence v2.0](https://github.com/zyvorai/zyvor-kairon/blob/main/LICENSE).
> Under the [Free Use Addendum](https://github.com/zyvorai/zyvor-kairon/blob/main/FREE-USE-ADDENDUM.md), you
> may evaluate for 60 days on any number of nodes (no production use) and use up to 3 nodes, production
> included, without an Order; beyond that, subject to its terms (section 2), a paid Order is required. FluxVM is covered by the same licence. See [NOTICE](https://github.com/zyvorai/zyvor-kairon/blob/main/NOTICE).

```bash
kubectl label node worker-1 kairon.zyvor.dev/capable=true

# evaluation profile (the chart defaults)
helm upgrade --install kairon oci://ghcr.io/zyvorai/charts/kairon \
  --version 0.11.1 -n kairon-system --create-namespace
```

For production add the overlay **and** the webhook values, after creating the Secrets the profile needs
(see [Evaluation vs production](../getting-started.md#evaluation-vs-production)); the overlay alone stops with a message:

```bash
helm upgrade --install kairon oci://ghcr.io/zyvorai/charts/kairon \
  --version 0.11.1 -n kairon-system --create-namespace \
  -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v0.11.1/charts/kairon/values-production.yaml \
  --set webhook.tlsSecretName=kairon-webhook-tls --set webhook.caBundle="$(cat ./webhook-certs/ca-bundle.b64)"
```

CI lints the overlay with `webhook.tlsSecretName`, `webhook.caBundle` and `migration.dataplaneTlsSecretName` all set (`.github/workflows/ci.yml`); the first two are required, `migration.dataplaneTlsSecretName` is optional (per-node data-plane identities, see [migration TLS](../guides/machine-migration-tls.md)).

Without Helm: `kaironctl install --profile production --set webhook.tlsSecretName=... --set webhook.caBundle=...`.

## Check it

```bash
kaironctl doctor
kaironctl selftest --profile quick   # boots a tiny CirrOS VM, see ../guides/selftest.md
```

## Notes

- Without the overlay you get the evaluation profile (webhook and namespace isolation off).
- The production profile also needs the `kairon-migration-tls` Secret (`kairon-node` pods stay in `ContainerCreating`
  without it) and, per release, `webhook.caBundle` and the webhook certificate must be kept valid (an expired one blocks
  every Machine write under `failurePolicy: Fail`).
- Helm applies `crds/` only on first install. Apply the CRDs from the same tag before upgrading
  (`kubectl apply --server-side --force-conflicts -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v0.11.1/deploy/crd.yaml`, or let
  `kaironctl upgrade` do it) and keep your values (`--reset-then-reuse-values`, Helm 3.14 or later); see
  [CRD versioning](../guides/crd-versioning.md#upgrading-an-existing-cluster) and
  [Upgrade, rollback and node drains](../getting-started.md#upgrade-rollback-and-node-drains).
- Dashboard login: the dashboard is off by default (`ui.enabled`); when enabled with no `ui.*` auth values, the chart seeds
  an `admin` account with a random password. Charts `0.9.0` to `0.10.6` still seed the well-known `Admin@321` unless you
  add `--set ui.auth.wellKnownDefault=false`. See [Dashboard password](../getting-started.md#dashboard-password) for how to
  read it, the lab opt-in and upgrades.
- The dashboard serves HTTPS by default. `ui.tls.secretName` brings your own certificate;
  `ui.insecureHttp: true` is the explicit opt-out for use behind a TLS-terminating proxy.
- The VNC console relay is TLS by default (`console.tls.enabled`).
- Pod scheduling and environment knobs, all off by default: each of `controller`, `node`, `csiNode`, `csiController` and
  `ui` accepts `podAnnotations`, `podLabels`, `topologySpreadConstraints` (an entry without a `labelSelector` gets the
  workload's own `app.kubernetes.io/name` selector), `priorityClassName`, `terminationGracePeriodSeconds`, `extraEnv` and
  `extraEnvFrom` (the last two go on the main container). `podDisruptionBudget` already existed for `controller` and `ui`.
  The chart's NetworkPolicy is ingress-only, so there is no `extraEgress`. Checked with `helm template` only; not installed
  on a cluster.

Everything else (prerequisites, production profile, upgrade and rollback) is in
[Getting started](../getting-started.md) and the [CLI reference](../CLI.md).

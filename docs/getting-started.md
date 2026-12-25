---
sidebar_position: 2
title: Install
description: Install Kairon on k3s on top of FluxVM, check it, boot a first Machine, upgrade and uninstall.
---

# Install

One linear path: prerequisites, install, health check, self-test, first Machine, upgrade, uninstall. Every command in
the sections marked **verified** was run on a fresh machine (Ubuntu 24.04, k3s, FluxVM, `kaironctl` v0.10.12; the log
is in the clean-room walk-through of 2026-12-18; the install, doctor, quick self-test and FluxVM token steps were repeated
with v0.10.14 on 2026-12-19). Anything not run is labelled **not verified**. The sections after
[Uninstall](#uninstall) are the reference for production profiles, the dashboard and the console.

> This page follows `main`. The latest release is v0.11.0; what changed since is under **Unreleased** in the
> [release notes](https://github.com/zyvorai/zyvor-kairon/blob/main/RELEASE_NOTES.md) and needs a build from `main`.

## Read this first: version requirements

Kairon talks to the FluxVM daemon on each node. FluxVM requires a bearer token on **every** request, loopback
included, as soon as it has any `[[auth.tokens]]`, `[[auth.users]]` (Studio sign-in) or OIDC entry.

| You want | Kairon you need | FluxVM state |
|---|---|---|
| Kairon with FluxVM **without** authentication (loopback only) | v0.10.12 or newer, tested | no `[[auth.*]]`, no OIDC, no Studio users |
| Kairon with an **authenticated** FluxVM, or Studio sign-in on the same host | **v0.10.14 or newer** (tested with v0.10.14): `--fluxvm-token-file`, chart value `fluxvm.tokenSecretName` | token, user or OIDC configured |

**With Kairon v0.10.12 or earlier (chart 0.10.12 or earlier) FluxVM must run without authentication.** That also means no
Studio sign-in on that host. This was found in a clean-room run, and it fails quietly:

- the published chart 0.10.12 has **no** `fluxvm.tokenSecretName` value, so `--set fluxvm.tokenSecretName=...` is accepted
  and does nothing: the node pod gets no token;
- the environment fallback `KAIRON_FLUXVM_TOKEN` was also ignored by the v0.10.12 `kairon-node`;
- every FluxVM call then returns `401`, Machines go to `Error`, but `kaironctl doctor` still reports all checks ok and
  `/readyz` stays `200`.

How to recognise it is under [Troubleshooting](#troubleshooting). The authenticated setup (Kairon v0.10.14 or newer)
is in [Running Kairon against an authenticated FluxVM](guides/fluxvm-authentication.md). How the two products fit
together: [Kairon with FluxVM](guides/kairon-with-fluxvm.md).

### Tested with (not minimums)

No minimum Kubernetes or FluxVM version is documented, and none is claimed here. What was actually run:

| Component | Version tested |
|---|---|
| Host OS | Ubuntu 24.04, x86_64, KVM available (nested KVM worked) |
| Kubernetes | k3s v1.37.4+k3s1, single node, Traefik disabled |
| FluxVM | 0.4.35 built from `main` (clean room); 0.4.36 from the installer (2026-12-19) |
| Kairon | `kaironctl` v0.10.12 and its chart 0.10.12 (clean room, 2026-12-18); `kaironctl` v0.10.14 and its chart 0.10.14 (install, doctor, quick self-test, FluxVM token, 2026-12-19) |

[`COMPATIBILITY.md`](COMPATIBILITY.md) and [`STATUS.md`](STATUS.md) hold the dated lab evidence (a single-node k3s on
Ubuntu 26.04, and a two-host lab); they are evidence, not a support matrix.

> **Licence: an Order comes first.** Kairon is source-available under the [Zyvor Production Licence v2.0](https://github.com/zyvorai/zyvor-kairon/blob/main/LICENSE).
> Under the [Free Use Addendum](https://github.com/zyvorai/zyvor-kairon/blob/main/FREE-USE-ADDENDUM.md), you
> may evaluate for 60 days on any number of nodes (no production use) and use up to 3 nodes, production
> included, without an Order; beyond that, subject to its terms (section 2), a paid Order is required. FluxVM is covered by the same licence. See [NOTICE](https://github.com/zyvorai/zyvor-kairon/blob/main/NOTICE).

## 1. Prerequisites (verified)

You need a Linux x86_64 host with `/dev/kvm`, FluxVM running on it (loopback `127.0.0.1:7788`; with v0.10.14 FluxVM may
require a token, see [Read this first](#read-this-first-version-requirements)) and `/readyz` returning 200. Install FluxVM from its own repository first:
[install the whole stack](guides/install-the-stack.md) lists the order.

Then a Kubernetes cluster. On the same host, k3s worked like this:

```bash
curl -sfL https://get.k3s.io | INSTALL_K3S_EXEC="--disable traefik" sh -
```

The kubeconfig k3s writes is readable by root only, so as a normal user every `kubectl` and `kaironctl` below needs
`sudo env KUBECONFIG=/etc/rancher/k3s/k3s.yaml` in front. To save typing, run `export KUBECONFIG=...` in a root shell, or
copy the file somewhere you own (not verified).

```bash
K='sudo env KUBECONFIG=/etc/rancher/k3s/k3s.yaml'
$K kubectl get nodes                      # Ready, about 23 s after the installer finished
$K kubectl create namespace kairon-system
```

Also needed for the self-test and any Machine created from an image source:

- an **image cache directory** on each VM node, owned by UID 65532 (`kairon-node` runs non-root and Kubernetes
  `fsGroup` does not apply to a hostPath):
  `sudo install -d -o 65532 -g 65532 /var/lib/kairon-node/image-cache`
- the node label that marks a node as able to run Machines:
  `$K kubectl label node NODE kairon.zyvor.dev/capable=true`

Good to know before you start (each was met in the clean room):

- The default `user` network blocks guest **outbound** traffic until the Machine has an
  [egress policy](guides/machine-egress.md). A cloud-init that installs packages fails until then.
- A snapshot needs a CSI VolumeSnapshot driver. k3s's `local-path` storage has none (not verified end to end).
- `kubectl krew install kairon` does **not** work yet; use the binaries below or `krew index add` ([CLI](CLI.md#install-via-krew)).
- `kaironctl wait --for ssh|agent|port` needs `KAIRON_UI_URL` (the dashboard must be on).
- Kairon does not put disk images on the host. FluxVM's installer, run as root with `--service`, fetches a Debian 13 image; the
  Ubuntu image used in step 6 you download yourself.
- If FluxVM runs under AppArmor, the image cache path must be one its profile allows.

## 2. Get `kaironctl` (verified)

```bash
V=v0.11.0
BASE=https://github.com/zyvorai/zyvor-kairon/releases/download/$V
curl -fsSLO $BASE/kaironctl-linux-amd64
curl -fsSLO $BASE/SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
sudo install -m 0755 kaironctl-linux-amd64 /usr/local/bin/kaironctl
kaironctl version
```

The release also attaches `kubectl-kairon-linux-amd64`, the chart `kairon-0.11.0.tgz` and
`kairon-manifests-v0.11.0.tgz` (version-pinned raw manifests). `kaironctl` embeds the chart, so no separate `helm` is
needed. `arm64` binaries are attached too (not verified).

## 3. Install (verified)

```bash
$K kaironctl install --set node.imageCacheDir=/var/lib/kairon-node/image-cache --wait --timeout 8m
```

The controller and the node DaemonSet were Running after about 95 seconds. This is the **evaluation** profile (webhook
and namespace isolation off). If you enable the dashboard (`--set ui.enabled=true`), the end of the install prints the
`admin` password once; see [Your first sign-in](#your-first-sign-in). For production see
[Evaluation vs production](#evaluation-vs-production).

## 4. Check it (verified)

```bash
$K kaironctl status
$K kaironctl doctor          # 8 ok, 0 warn, 0 fail in the clean room
```

`doctor` does **not** detect a FluxVM that answers `401` (see [Troubleshooting](#troubleshooting)), so a green doctor is
necessary, not sufficient. The self-test is the real check.

## 5. Self-test (verified)

```bash
$K kaironctl selftest --profile quick
```

With FluxVM unauthenticated this passed (also with v0.10.14 and an authenticated FluxVM once the token Secret was set, see [authenticated FluxVM](guides/fluxvm-authentication.md)): control plane, boot (8 s), power (16 s); the console-log step is skipped
without the dashboard. It boots a tiny CirrOS VM through Kairon and FluxVM, so it proves the whole path. Reading the
result: [Self-test](guides/selftest.md).

## 6. First Machine

[Your first VM](first-vm.md) boots one from an OCI image (not verified in the clean room; the self-test's CirrOS boot
is the verified equivalent). To boot from a disk image on the node, first download one there (not part of the clean-room run):

```bash
sudo mkdir -p /var/lib/fluxvm/images
sudo curl -fL -o /var/lib/fluxvm/images/ubuntu-24.04.qcow2 \
  https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img
```

Then create the Machine:

```bash
$K kaironctl create demo --image /var/lib/fluxvm/images/ubuntu-24.04.qcow2 \
  --ssh-key "$(cat ~/.ssh/id_ed25519.pub)" --forward=2222:22
ssh -p 2222 cloud@127.0.0.1   # on the node itself
```

The default `user` network blocks guest outbound traffic until the Machine has an [egress policy](guides/machine-egress.md),
which also limits a forwarded port to the node itself. `stop` and `halt` both keep the disk; deleting the Machine removes it.
See [everyday operations](operations.md). Stop and delete it when done:
`kaironctl delete machine demo`.

## 7. Optional: dashboard and Veyron

The dashboard is **off by default** (`ui.enabled=false`). Turn it on with `kaironctl config set ui.enabled=true` and open
it with `kaironctl ui`; the random `admin` password and the self-signed certificate (new on every restart) are explained
under [Deploy the web dashboard](#deploy-the-web-dashboard).

[Veyron](https://github.com/zyvorai/veyron) is an optional console on top of Kairon and FluxVM. Its release binary
works without any private image (`veyron api-serve`: console 200, `/api/v1/health` healthy and the VM backend reported
as `kairon` in the clean room); its Helm chart and image need no pull secret either: `ghcr.io/zyvorai/veyron` has been public since 2026-12-19 (the Kairon images and chart, `ghcr.io/zyvorai/kairon-*` and `oci://ghcr.io/zyvorai/charts/kairon`, are public too: anonymous pulls were checked on 2026-12-19). Follow
Veyron's own [install page](https://github.com/zyvorai/veyron/blob/main/docs/install.md); it is not repeated here.

## 8. Upgrade (not verified)

Not verified: not run in the clean room. The documented path:

```bash
$K kaironctl upgrade --check   # compares installed chart, this kaironctl and the latest release; changes nothing
$K kaironctl upgrade           # keeps your values, applies the CRDs first, reports what changed
$K kaironctl version --server
$K kaironctl doctor
```

Details, the CRD rule, rollback and the `--reuse-values` image-pin pitfall are under
[Upgrade, rollback and node drains](#upgrade-rollback-and-node-drains) and in the
[chart README](https://github.com/zyvorai/zyvor-kairon/blob/main/charts/kairon/README.md). The admission webhook
certificate made by `scripts/gen-webhook-tls-certs.sh` expires after **30 days**; with `failurePolicy: Fail` an expired
one blocks every Machine write. Renew it before then ([admission webhook](guides/admission-webhook.md)).

## Uninstall

Not verified: not run in the clean room.

```bash
$K kaironctl delete machine --selector KEY=VALUE   # or: kubectl delete machines --all -A
$K kaironctl uninstall                             # refuses while Machines exist, unless --force
```

Delete other Kairon objects first (pools, sets, backups, images): their finalizers need a running Kairon. Helm never
deletes CRDs, so they stay, as do the namespace, the node labels and, on each node, the image cache and FluxVM with its
data. To remove the CRDs, and with them every remaining Kairon object:

```bash
$K kubectl get crd -o name | grep kairon.zyvor.dev | xargs $K kubectl delete
$K kubectl label node NODE kairon.zyvor.dev/capable- kairon.zyvor.dev/cbt-
```

## Troubleshooting

More in [Troubleshooting](troubleshooting.md). These are the symptoms met in the clean room.

| Symptom | Cause | Fix |
|---|---|---|
| Machines go to `Error`; `kubectl -n kairon-system logs ds/kairon-node` shows `fluxvm GET /v1/vms?name=...: HTTP 401`; `kaironctl doctor` is all green; `/readyz` is 200 | FluxVM has an `[[auth.tokens]]`, `[[auth.users]]` or OIDC entry and the **released** Kairon (v0.10.12) cannot send a token | Upgrade to Kairon v0.10.14 or newer and set `fluxvm.tokenSecretName`, or remove FluxVM authentication (loopback only) and restart FluxVM ([guide](guides/fluxvm-authentication.md)). From v0.10.13 the Machine shows `FluxVMAuthRequired` instead of `Error` |
| `--set fluxvm.tokenSecretName=...` has no effect | The value is not in chart 0.10.12 | Same as above; check `helm get values` and the node pod's args |
| Node pod does not start or the self-test cannot cache an image | Image-cache directory missing or not owned by UID 65532 | `sudo install -d -o 65532 -g 65532 DIR` on that node |
| Machine is never scheduled | Node not labelled | `kubectl label node NODE kairon.zyvor.dev/capable=true` |
| Guest cannot reach the internet; cloud-init package installs fail | `user` network default: no outbound until an egress policy exists | [Machine egress](guides/machine-egress.md) |
| Every Machine create or update is rejected, production profile | Webhook certificate expired (30 days) with `failurePolicy: Fail` | Renew the certificate Secret and `webhook.caBundle` |
| `kubectl`/`kaironctl` say they cannot reach the cluster on k3s | Kubeconfig is root-only | `sudo env KUBECONFIG=/etc/rancher/k3s/k3s.yaml ...` |
| `kaironctl wait --for ssh` fails | Needs `KAIRON_UI_URL` | Enable the dashboard and set `KAIRON_UI_URL` |
| Snapshot fails | No CSI VolumeSnapshot driver (k3s `local-path` has none) | Install a CSI driver with snapshot support |
| `kubectl krew install kairon` fails | Not in the public index yet | [CLI: install via Krew](CLI.md#install-via-krew) |

## Fastest path

An alternative to steps 2 to 5 on one Linux host. With SSH access to a single Linux host that has k3s and FluxVM, `scripts/deploy-remote.sh` builds on the host and can run the self-test (not verified in the clean room):

```bash
./scripts/deploy-remote.sh user@host --remote-build --with-controller --with-ui --with-console --apply-crds --apply-rbac --kube-url=URL --kube-token=TOKEN --kube-ca=PATH_ON_HOST --self-test=quick
```

It does not create cluster credentials: without `--kube-*` the services keep restarting (`kubernetes endpoint not configured`). The first compile is the long part.

```mermaid
flowchart LR
  you["Your machine<br/>needs ssh and tar, no Go or Node"] -->|"source tarball, --remote-build"| host
  subgraph host["Target host: Linux + k3s + FluxVM"]
    build["Go + Node toolchain<br/>cached in ~/.cache/kairon-build"] --> bins["kairon-node, kairon-controller,<br/>kairon-ui, kaironctl"]
    bins --> units["systemd units<br/>+ HTTPS certs in /etc/kairon"]
    units --> st["kaironctl selftest<br/>boots CirrOS, checks power,<br/>network, hotplug, snapshot"]
  end
  st --> res["PASS / FAIL / SKIP<br/>script exit code"]
  units --> dash["https://HOST:PORT dashboard<br/>Self-test page"]
```

What the useful flags do:

| Flag | Effect |
|---|---|
| `--remote-build` | Compile on the host (Go, and Node for the dashboard, are cached and checksum-verified); this machine builds nothing |
| `--self-test[=quick\|standard\|full]` | Run `kaironctl selftest` on the host afterwards; its result is the script's exit code |
| `--image-cache-dir=PATH` | Where kairon-node caches downloaded images (the self-test needs one); with an AppArmor-confined FluxVM, it must be a path the profile allows (the lab's profile permits only `/var/lib/kairon-node/image-cache/**`), and a systemd unit needs it in `ReadWritePaths=` |
| `--with-controller --with-ui --with-console` | Also install the controller, the HTTPS dashboard and the TLS-protected VNC relay |
| `--console-insecure-http` | Opt out of TLS on the console relay hop (HTTPS is the default) |
| `--dry-run` | Print the resolved plan; no SSH, no build, no writes |

Everything the install exposes is HTTPS by default: the dashboard serves TLS
(self-signed until you give it `ui.tls.secretName`) and the console relay is
TLS-pinned. Plain HTTP is always an explicitly named opt-out.

## Reference: production profile and chart sources

### Evaluation vs production

Default chart values are an **evaluation** profile (webhook and namespace isolation off; image tags default to `v` plus `.Chart.AppVersion`). For a hardened install, use the production overlay (`kaironctl install --profile production`, or with Helm directly). It turns on:

| Setting | What it does | What you must provide |
|---|---|---|
| `webhook.enabled: true` | Validating admission webhook for Machines and MachineMigrations (`failurePolicy: Fail`). The chart creates the `kairon-controller-webhook` Service and the `ValidatingWebhookConfiguration`; it does **not** mint the certificate | `webhook.tlsSecretName` (a `kubernetes.io/tls` Secret in the release namespace) and `webhook.caBundle` (base64 CA). The install stops with a message without both |
| `migration.enabled: true` | The mTLS live-migration peer on every `kairon-node` | Secret `kairon-migration-tls` (`ca.crt`, `tls.crt`, `tls.key`); the certificate needs `serverAuth` and `clientAuth` and the DNS SAN `kairon-node` (`migration.tlsServerName`). `kairon-node` pods stay in `ContainerCreating` without it |
| `migration.dataplaneTls: true` | Stages data-plane certificate material for a host-level migration adapter | Only has an effect when `migration.adapterHostPath` is also set; the chart does not install the adapter. Optionally `migration.dataplaneTlsSecretName` for a real per-node identity (below) |
| `node.networkDefaultDeny: true`, `ui.auth.namespaceScoping.enabled: true` | Network default-deny and namespace-scoped dashboard authorization | nothing |
| `ui.auth.wellKnownDefault: false` | The dashboard's `admin` password is random (the default from `0.10.11`; charts `0.9.0` to `0.10.6` need this setting) | read it from the `kairon-ui-session` Secret after install |

Before installing the production profile, create what it needs:

```bash
kubectl create namespace kairon-system --dry-run=client -o yaml | kubectl apply -f -
# 1. Admission webhook certificate and CA. The script writes ca.pem, cert.pem, key.pem,
#    kairon-webhook-tls.secret.yaml (the ready-made Secret) and ca-bundle.b64 (the webhook.caBundle value).
#    Its CA is self-signed and valid 30 days (CERT_DAYS); use cert-manager or your own CA in production.
#    The certificate names the Service kairon-controller-webhook in kairon-system; for another
#    release namespace pass it as the third argument (see docs/guides/admission-webhook.md).
scripts/gen-webhook-tls-certs.sh ./webhook-certs     # see docs/guides/admission-webhook.md
kubectl apply -f ./webhook-certs/kairon-webhook-tls.secret.yaml
# 2. Live-migration mTLS Secret. kairon-node pods stay in ContainerCreating without it
#    (migration.enabled is on in the production profile; the Secret name is migration.tlsSecretName).
scripts/gen-migration-mtls-certs.sh ./migration-certs NODE_NAME=NODE_IP ...     # use the real Kubernetes node names
kubectl -n kairon-system create secret generic kairon-migration-tls \
  --from-file=ca.crt=./migration-certs/control-plane/ca.pem \
  --from-file=tls.crt=./migration-certs/control-plane/cert.pem \
  --from-file=tls.key=./migration-certs/control-plane/key.pem
# 3. Optional: a real per-node data-plane identity (only used with migration.adapterHostPath).
#    The script also wrote data-plane/kairon-migration-dataplane-tls.secret.yaml, one Secret holding
#    every node's <node>-ca.crt/-tls.crt/-tls.key. It is generated for namespace kairon-system.
kubectl apply -f ./migration-certs/data-plane/kairon-migration-dataplane-tls.secret.yaml
#    then add: --set migration.adapterHostPath=HOST_DIR_THE_ADAPTER_READS \
#              --set migration.dataplaneTlsSecretName=kairon-migration-dataplane-tls
```

Then pass the webhook values:

```bash
kaironctl install --profile production \
  --set webhook.tlsSecretName=kairon-webhook-tls --set webhook.caBundle="$(cat ./webhook-certs/ca-bundle.b64)"
# or
helm install kairon charts/kairon -n kairon-system --create-namespace \
  -f charts/kairon/values-production.yaml \
  --set webhook.tlsSecretName=kairon-webhook-tls --set webhook.caBundle="$(cat ./webhook-certs/ca-bundle.b64)"
```

If a per-node data-plane Secret is set but lacks a node's three files, that node's pod fails its init container on purpose rather than falling back to a shared identity. With `dataplaneTlsSecretName` empty, the shared `kairon-migration-tls` certificate is staged instead (weaker: every node can present the same identity). The migration data plane is only encrypted end to end once each node's host-level adapter is also configured for TLS; see [migration TLS](guides/machine-migration-tls.md) and the [runbook](runbook-migration-failures.md#unencrypted-migration-data-plane).

See [`charts/kairon/values-production.yaml`](https://github.com/zyvorai/zyvor-kairon/blob/main/charts/kairon/values-production.yaml) and [`docs/COMPATIBILITY.md`](COMPATIBILITY.md). The webhook and the production profile have been exercised by unit tests and chart rendering only, not on a real cluster ([`TEST_REPORT.md`](https://github.com/zyvorai/zyvor-kairon/blob/main/TEST_REPORT.md)).

### Install from the published chart (GHCR)

Tagged releases publish the Helm chart and the images to GitHub Container Registry, so no repository checkout is needed:

```bash
# Evaluation profile (chart defaults): nothing to prepare first.
helm upgrade --install kairon oci://ghcr.io/zyvorai/charts/kairon \
  --version 0.11.0 -n kairon-system --create-namespace

# Production profile: create the Secrets from "Evaluation vs production" first.
helm upgrade --install kairon oci://ghcr.io/zyvorai/charts/kairon \
  --version 0.11.0 -n kairon-system --create-namespace \
  -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v0.11.0/charts/kairon/values-production.yaml \
  --set webhook.tlsSecretName=kairon-webhook-tls --set webhook.caBundle="$(cat ./webhook-certs/ca-bundle.b64)"
```

- Without the `-f` overlay and the two `--set webhook.*` values you get the evaluation profile. The production overlay on its own (as in earlier versions of this page) stops with `webhook.enabled=true needs webhook.tlsSecretName ...`.
- CI lints and renders the production overlay with all three of `--set webhook.tlsSecretName=...`, `--set webhook.caBundle=...` and `--set migration.dataplaneTlsSecretName=...` (placeholders; `.github/workflows/ci.yml`, step "Helm render -- production profile"). The first two are required for the webhook to render. `migration.dataplaneTlsSecretName` is optional: leave it empty and the data plane stages the shared `kairon-migration-tls` certificate (only relevant when `migration.adapterHostPath` is set); set it to a Secret holding `<nodeName>-ca.crt`/`-tls.crt`/`-tls.key` per node for per-node identities (see [migration TLS](guides/machine-migration-tls.md)).
- `kaironctl` installs the same published chart without Helm: `kaironctl install --chart oci://ghcr.io/zyvorai/charts/kairon --version 0.11.0 --profile production`.
- Helm applies `crds/` only on first install. When upgrading, apply the CRDs from the same tag first (`kubectl apply --server-side --force-conflicts -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v0.11.0/deploy/crd.yaml`); see [CRD versioning](guides/crd-versioning.md#upgrading-an-existing-cluster).
- Fetch the matching `kaironctl` from the release: `https://github.com/zyvorai/zyvor-kairon/releases/download/v0.11.0/kaironctl-linux-amd64` (check it against the release's `SHA256SUMS`). The `kubectl kairon` plugin is on the same page; Kairon is not in the public Krew index (`kubectl krew install kairon` does not work), see [CLI](CLI.md#install-via-krew) for the custom index and release-asset install paths.

Later, `kaironctl upgrade` keeps the values you installed with (`--reset-values` returns to chart defaults), `kaironctl upgrade --check` compares your release with the latest one without changing anything, `kaironctl config set KEY=VALUE` changes a single value, and `kaironctl history` / `kaironctl rollback` list and restore revisions. Add `--context NAME` or `--kubeconfig PATH` to target a specific cluster. See [CLI](CLI.md).

Raw manifests still work. The files under `deploy/` reference `:latest`; for a real install use the version-pinned `kairon-manifests-vX.Y.Z.tgz` attached to each release (or replace `:latest` with the release tag yourself), so the controller, node and dashboard run the same version:

```bash
kubectl create namespace kairon-system
kubectl apply -f deploy/crd.yaml
kubectl apply -f deploy/rbac.yaml
kubectl apply -f deploy/controller.yaml
kubectl apply -f deploy/node.yaml
```

## Upgrade, rollback and node drains

```bash
# 1. CRDs first: Helm never upgrades crds/ (kaironctl upgrade does this for you).
kubectl apply --server-side --force-conflicts -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/vX.Y.Z/deploy/crd.yaml
# 2. Keep your install's settings. Without --reset-then-reuse-values (or the same -f/--set flags),
#    Helm resets to chart defaults and silently drops production hardening
#    (webhook, namespace isolation, migration TLS).
helm upgrade kairon oci://ghcr.io/zyvorai/charts/kairon --version X.Y.Z -n kairon-system --reset-then-reuse-values
# or: kaironctl upgrade   (keeps your values, applies the CRDs, reports what changed)
kaironctl upgrade --check   # first: compares the installed chart, this kaironctl's chart and the latest release; changes nothing
```

`--reset-then-reuse-values` (Helm 3.14 or later) takes the new chart's defaults and then your earlier overrides, which is what `kaironctl upgrade` does. Do not use `--reuse-values`: it reuses the previous release's computed values verbatim, so values the new chart adds are missing, and upgrading to 0.11.0 that way fails to render. Check the result afterwards with `kaironctl version --server` and `kaironctl doctor`.

- **Upgrading from v0.10.3 to v0.10.4:** there are no CRD schema changes in this release (the chart's `crds/` and `deploy/crd.yaml` are identical to v0.10.3), but apply them anyway as above. Behaviour changes to check first (details in the [release notes](https://github.com/zyvorai/zyvor-kairon/blob/main/RELEASE_NOTES.md)):
  - a qcow2 boot image whose header names a backing file is refused for images resolved through `spec.image.source` (`httpURL`, `oci`, an uploaded or catalog image); flatten it with `qemu-img convert -O qcow2 backed.qcow2 flat.qcow2`;
  - `NaN`, `Inf` and out-of-range CPU/memory quantities (more than 2^20 vCPUs or 2^40 MiB) are rejected by the scheduler's parser and by the Machine admission webhook, so a Machine that relied on such a value reading as "no request" must be given a real quantity;
  - a `ui.auth.users` entry whose username starts with `oidc:` stops `kairon-ui` at startup; rename it **before** upgrading (a seeded `kairon-ui-users` Secret keeps its old contents across upgrades, so edit the Secret, see [the dashboard guide](guides/kairon-ui-dashboard.md#adding-or-changing-operators-after-install));
  - with `ui.rateLimit.trustedProxyHeader` set, the client address is now the rightmost `X-Forwarded-For` entry **not** inside `ui.rateLimit.trustedProxyCidrs`; list every proxy hop in front of `kairon-ui` there, otherwise the last proxy's address becomes every client's key and all clients share one bucket;
  - `kairon-node` has a new flag `-image-max-download-bytes` (env `KAIRON_IMAGE_MAX_DOWNLOAD_BYTES`, default 256 GiB) that caps `httpURL` downloads and OCI containerDisk pulls. The chart has no value for it yet, so on a Helm install the default applies unless you add the environment variable to the `kairon-node` DaemonSet yourself (for example `kubectl -n kairon-system set env ds/kairon-node KAIRON_IMAGE_MAX_DOWNLOAD_BYTES=<bytes>`; re-check it after each `helm upgrade`, which was not tested here). On a systemd install put it in `/etc/kairon/kairon-node.env`.
- **Upgrading from v0.10.2:** a v0.10.2 install needed `--set controller.image.tag=v0.10.2` (and the same for `node`, `ui`, and `csiNode`/`csiController` if enabled). Those overrides are kept by `--reuse-values` and by `kaironctl upgrade`, so the new chart would keep running the old images. Clear them in the same upgrade, for example `kaironctl upgrade --version 0.11.0 --chart oci://ghcr.io/zyvorai/charts/kairon --set controller.image.tag= --set node.image.tag= --set ui.image.tag=` (empty means `v` plus the chart's `appVersion`), then check `kaironctl version --server`. Dashboard OIDC sessions issued by v0.10.2 stop working once; users sign in again. If the node image cache is enabled, check that its directory is owned by UID 65532.
- **Rollback:** `kaironctl rollback [REVISION]` or `helm rollback kairon -n kairon-system` reverts the workloads but **not** the CRDs, and
  not objects already stored at a newer API version; roll back across a CRD version change only after
  reading [CRD versioning](guides/crd-versioning.md). Use `helm upgrade --atomic` to have a failed
  upgrade roll itself back.
- **Draining a node:** the controller and dashboard PodDisruptionBudgets use `maxUnavailable: 0`
  on purpose (never evict the only replica unnoticed), so `kubectl drain` waits on them. For a
  planned drain either scale the Deployment up first, or set
  `controller.podDisruptionBudget.enabled=false` / `ui.podDisruptionBudget.enabled=false` for the
  maintenance window.
- **Draining a node with Machines:** by default the drain does not wait for them. See
  [drain protection](guides/node-drain.md).

## Migration and snapshots

```bash
kaironctl migrate demo --strategy cold --target-node worker-2
kaironctl snapshot database --name database-before-upgrade --class csi-snapclass
```

Snapshots need PVC-backed `spec.volumes` and a CSI snapshotter. Live migration needs `migration.enabled`,
the `kairon-migration-tls` Secret and a migration adapter on each node; without an adapter a live request is
blocked before any transfer. See [relocating a Machine](guides/relocating-a-machine.md) and
[CSI snapshots](guides/machine-snapshot-restore.md).

## Deploy the web dashboard

```bash
helm upgrade --install kairon ./charts/kairon -n kairon-system --set ui.enabled=true
kubectl -n kairon-system port-forward svc/kairon-ui 18082:18082
```

The `helm upgrade --install` examples in this section and the next assume the chart defaults. On an install that already has other settings (the production profile, for example) add `--reuse-values`, or use `kaironctl config set ui.enabled=true`, which keeps everything else.

The dashboard serves **HTTPS** by default. With nothing configured each pod
generates a self-signed certificate at startup, so your browser warns once and
the certificate changes on every restart: fine to evaluate. For a stable
certificate set `ui.tls.secretName` to a `kubernetes.io/tls` Secret (for
example from cert-manager), or `ui.tls.sans` to add the names it should cover.
Plain HTTP is an explicit opt-out (`ui.insecureHttp: true`, only behind a
proxy that terminates TLS); see the [dashboard guide](guides/kairon-ui-dashboard.md#https).

### Your first sign-in

You do not need to know Kubernetes to sign in. The user name is `admin`. The
password is a random one made during the install.

- **Installed with `kaironctl install`** (dashboard enabled): the end of the
  install prints the password once, under "Save this now", and saves a copy in
  `kairon-dashboard-credentials.txt` in your home folder (readable by you only).
  Open the dashboard with `kaironctl ui`.
- **Installed with `scripts/deploy-remote.sh --with-ui`**: the end of the run
  prints the URL, user name and password once and saves a copy on the host in
  `/root/kairon-dashboard-credentials.txt` (root only). Read it again with
  `ssh user@host "sudo cat /root/kairon-dashboard-credentials.txt"`.
- **Lost it?** The sign-in page has a **Where is my password?** section with the
  exact command and a Copy button. Running the install again never changes or
  prints the password a second time.
- **Forgot it for good?** Set a new random one, printed once and never logged:
  `kaironctl ui reset-password` (Kubernetes) or `sudo kairon-ui-reset-password`
  on the host (installed by `deploy-remote.sh`; from a checkout:
  `sudo scripts/kairon-ui-reset-password.sh`). Both restart the dashboard and
  update the saved copy if there is one. Details below.

### Dashboard password

No `ui.*` auth values are needed: with nothing else configured, a fresh install
seeds one `admin` account with a random 24-character password, generated once
and kept in the `kairon-ui-session` Secret. Read it with:

```bash
kubectl -n kairon-system get secret kairon-ui-session -o jsonpath='{.data.defaultAdminPassword}' | base64 -d; echo
```

- **Charts `0.9.0` to `0.10.6`** default to the well-known password `Admin@321`.
  Add `--set ui.auth.wellKnownDefault=false` when you enable the dashboard with
  one of them. The random default starts with `0.10.11`.
- **Host install** (`scripts/deploy-remote.sh --with-ui`): the password is
  random too, kept on the host. Read it with
  `sudo grep '^KAIRON_UI_DEFAULT_ADMIN_PASSWORD=' /etc/kairon/kairon-ui.env`.
- **Lab opt-in:** `--set ui.auth.wellKnownDefault=true` seeds `admin` /
  `Admin@321` on a fresh install and the sign-in page says so. Anyone who can
  reach the dashboard can guess it.
- **Upgrades never change a stored password.** An install that already has
  `Admin@321` keeps it; nobody is locked out, and nothing is reset.
- **There is no forced change.** The seeded account cannot change its own
  password on the Account page, and the well-known-password banner does not
  block anything. Use named accounts (`ui.auth.users`, hashes from
  `kairon-ui -hash-password`; see the [dashboard guide](guides/kairon-ui-dashboard.md#signing-in)),
  which replace the seeded account and can change their own passwords.
- **Argo CD and `helm template`** cannot read the stored Secret, so a random
  password changes on every render. Set `ui.auth.users`,
  `ui.auth.existingSecret` or `ui.auth.defaultAdminPassword` there.

To replace the stored password of an existing install with a new random one,
run `kaironctl ui reset-password` (add `-n NAMESPACE` if you did not use
`kairon-system`). A password you pinned with `ui.auth.defaultAdminPassword` is
written back by the next `helm upgrade`, so change that value instead. The
manual way, with the chart version or path you run:

```bash
kubectl -n kairon-system patch secret kairon-ui-session --type=json \
  -p '[{"op":"remove","path":"/data/defaultAdminPassword"}]'
helm upgrade kairon oci://ghcr.io/zyvorai/charts/kairon --version 0.11.0 -n kairon-system \
  --reset-then-reuse-values --set ui.auth.wellKnownDefault=false
kubectl -n kairon-system rollout restart deploy/kairon-ui
```

If you set `ui.auth.defaultAdminPassword` earlier, it still wins; change or
clear that value instead.

Open `https://127.0.0.1:18082` (accept the self-signed certificate warning) and sign in as `admin` with that password. Or skip the port-forward: `kaironctl ui` opens the dashboard through the API server.

| Page | What it shows |
|---|---|
| **Overview** | Fleet tiles by phase, a prominent warning whenever anything is parked in `NeedsRecovery` |
| **Machines** | Table with filter box and row selection (bulk Start/Stop) + create form (mirrors `kaironctl create`) + Start / Stop / Console / Migrate / Snapshot / Delete; the nav namespace selector switches namespace or lists every namespace |
| **Migrations** | List with phase badges, a "New Migration" form, an "Evacuate Node" action, `status.dataPlaneEncrypted` badge, a "Cancel migration" action while `Starting`/`Running`, and the recovery workflow |
| **Snapshots** | List + create form |
| **Nodes** | Real Kubernetes `Node` list — `Ready`, `spec.unschedulable`, taints, addresses, plus per-node Machines/CPU/Memory usage rollup; read-only |
| **Storage** | Read-only Atlas volumes, pools, backups and health; needs `ui.atlas.*` ([Atlas storage](guides/machine-storage-atlas.md#dashboard-storage-page)) |
| **Warm pools and claims**, **Backups**, **Images** | Warm [MachinePools](guides/machine-pools.md) and claims, [machine backups](guides/machine-backup.md) and restores, uploaded images |
| **Machine sets**, **Restores**, **Snapshot schedules**, **Quotas**, **Policies** and more | The remaining resource pages; the full list is in the [dashboard guide](guides/kairon-ui-dashboard.md) |
| **Account** | Change your own password; an admin account can reset another operator's |

For real, named per-operator accounts instead of the single generated admin,
set `ui.auth.users` -- generate each password's hash first:

```bash
# "-" reads the password from stdin, so it stays out of shell history and `ps`.
# Needs v0.10.11 or later. Earlier builds hash a literal "-": pass the password as the argument there.
# kairon-ui ships only as an image; with the dashboard already installed:
kubectl -n kairon-system exec -i deploy/kairon-ui -- /kairon-ui -hash-password - < password.txt
```

```bash
helm upgrade --install kairon ./charts/kairon -n kairon-system \
  --set ui.enabled=true \
  --set ui.auth.users[0].username=alice \
  --set ui.auth.users[0].passwordHash='$2a$10$...'
```

Usernames may not start with `oidc:` (reserved for OIDC session subjects): `kairon-ui` refuses to start with such an entry and would not let it log in. The seeded `admin` account and the default login are unchanged. `ui.auth.users` only seeds the accounts on the first install that sets it; later upgrades keep the stored `kairon-ui-users` Secret, so to add or change operators afterwards edit that Secret ([how](guides/kairon-ui-dashboard.md#adding-or-changing-operators-after-install)).

The legacy single shared token (`ui.token`, or `ui.allowUnauthenticated=true`
for local development) still works unchanged for existing deployments, and
is accepted alongside `ui.auth.users` if both are set.

Repeated failed logins against one username are rate-limited (5 failures
locks that username out for 5 minutes, `429` with `Retry-After`) -- tracked
per requested username, including unknown ones, so the lockout itself
can't be used to enumerate valid accounts.

### VNC console

```bash
helm upgrade --install kairon ./charts/kairon -n kairon-system --set ui.enabled=true --set console.enabled=true
```

Adds a "Console" button per Machine in the dashboard -- a real graphical
VNC session in the browser, for QEMU-backend Machines only (the button
hides itself for ineligible Machines, or entirely when `console.enabled`
is off). Read [SECURITY.md](https://github.com/zyvorai/zyvor-kairon/blob/main/SECURITY.md)'s "VNC console" section first:
FluxVM's own VNC socket has no auth of its own, so this feature's security
rests on kairon-ui's operator auth, a single-use connection ticket bound
to the requesting username (every session is audit-logged), and a shared
token between kairon-ui and every kairon-node -- appropriate for a trusted
operator team, not a hostile-network or multi-tenant deployment. That last
hop runs over one-way TLS by default (the chart generates a private CA and
certificate; `console.tls.secretName` brings your own, and
`console.tls.enabled: false` or `deploy-remote.sh --console-insecure-http`
opts out) -- see `console.tls.*` in `values.yaml`.

**Node setup for the graphical console.** Two things are needed, and without
them the console button and `kaironctl vnc` fail (`kaironctl vnc screenshot
NAME` prints the reason, and so does the `kairon-ui` log).

1. On a Helm install, mount FluxVM's per-VM directory into `kairon-node`:
   `--set console.vmSocketDir=/var/lib/fluxvm/instances` (from the
   `0.10.11` chart; `0.10.6` and earlier cannot do this).
2. FluxVM creates `vnc.sock` root-owned, and `kairon-node` runs as UID 65532
   without capabilities. On each VM node give that user access, including to
   sockets created later. A default ACL is not enough on its own: a new socket
   also takes FluxVM's umask, so that has to leave the group bits writable.

```bash
sudo setfacl -R -m u:65532:rwX,d:u:65532:rwX /var/lib/fluxvm/instances
sudo install -d /etc/systemd/system/fluxvm.service.d
printf '[Service]\nUMask=0002\n' | sudo tee /etc/systemd/system/fluxvm.service.d/console-acl.conf
sudo systemctl daemon-reload && sudo systemctl restart fluxvm   # running VMs are left alone
```

The ACL also lets that user read the VM disks in the same directory. VMs that
were already running before the umask change need a stop and start, or the
`setfacl -R` line again.

Bare-metal alternative:

```bash
scripts/deploy-remote.sh user@host --with-controller --with-ui --with-console
```

Installs `kairon-ui` as a systemd service alongside `kairon-node`/`kairon-controller`; a dashboard token is auto-generated and printed once at the end of the run. Building `web/dist` needs `npm` on the machine that builds it -- your own by default, or the host itself with `--remote-build`, in which case nothing is built locally. `--with-console` (optionally `--console-port=N`, otherwise auto-picked if the default collides) generates the shared console token and wires it into both services' systemd env files. That hop is TLS by default (`--console-tls` is kept only for old scripts; `--console-insecure-http` opts out) -- with no `--console-tls-cert`/`-key`/`-ca`, a private CA and server certificate are generated locally and installed on the remote host automatically (SAN list is a best-effort guess at the host's own addresses; if kairon-ui's console button fails with a TLS error afterward, regenerate with explicit `--console-tls-cert`/`-key`/`-ca` covering the right one), or pass those three yourself to bring your own.

**Redeploy caveats:**

- Existing `/etc/kairon/kairon-node.env` and `kairon-ui.env` are **left untouched**. `--with-console` / `--ui-token` / `--kube-*` do not rewrite them — add matching `KAIRON_NODE_CONSOLE_TOKEN` (and `KAIRON_NODE_CONSOLE_PORT=8090` on the UI side) by hand, then `systemctl restart kairon-node kairon-ui`. Without that shared token, dashboard **Network** / diagnostics / VNC return `501 diagnostics are not enabled`.
- Health ports default to controller `:32301`, node `:32302`, UI `:18082` (change with `--ui-port=N`, `KAIRON_UI_LISTEN`, or the chart's `ui.service.port`). If a default is busy, the script picks a random free port, or you can pin `--controller-port=N` / `--node-port=N`.
- A port held by the kairon service being redeployed counts as free, so a redeploy keeps the same ports without stopping the services first.
- `--reserved-cpus=LIST` sets `KAIRON_RESERVED_CPUS` in the node env file; adding `--cpu-pinning` (which requires reserved CPUs) turns on `pinnable-cpus` discovery by also installing `kairon-cpustate.path`, which copies kubelet's root-only `cpu_manager_state` to where kairon-node can read it. `--no-cpu-pinning` undoes both. See [CPU pinning](guides/machine-cpu-pinning.md#turning-on-discovery).
- Opt-in controller features read env keys from `/etc/kairon/kairon-controller.env`, for example `KAIRON_STALE_EVACUATION=true` and `KAIRON_NODE_LIVENESS_LEASE_NAMESPACE=kairon-system` for [stale evacuation](guides/machine-fencing.md#automatic-still-attested---stale-evacuation); restart `kairon-controller` after editing.

- kairon-node keeps its per-Machine traffic baseline in `/var/lib/kairon-node/edge-baseline.json` (systemd `StateDirectory`), so a restart keeps the warm-up.
- Network **flows / stats / drop-reasons** need FluxVM's eBPF dataplane (`mode: tap`, `netns: true`, `dataplaneMode: ebpf`). A Machine on `network.mode: user` can still return `network-effective`, but flow/drop/stats relays typically 502.

## Network Fabric (eBPF edge)

Recommended production dataplane (FluxVM TC/eBPF — Kairon declares policy, FluxVM owns BPF):

```yaml
spec:
  network:
    mode: tap
    netns: true
    dataplaneMode: ebpf
    dataplaneRequired: true
```

```bash
kubectl apply -f examples/network-fabric-machine.yaml
kaironctl network status web
kaironctl network flows web --limit 20
kaironctl network drop-reasons web
```

On a cluster that already runs Cilium as the CNI, three **additional** opt-in paths exist (all off by default):

| Path | What you set |
|---|---|
| FluxVM cilium dataplane | `/etc/fluxvm.toml` `sandbox.dataplane.mode = "cilium"` and/or `spec.network.dataplaneMode: cilium` |
| Cluster network attach | Helm `network.ciliumAttach.enabled=true` plus `spec.network.ciliumAttach: true` (`mode: tap`, `netns: true`) |
| Policy visible to Hubble | Helm `network.ciliumPolicySync.enabled=true` plus `spec.cilium.sync: true` on a `MachineNetworkPolicy` |

- Tutorial: [tutorials/network-fabric.md](tutorials/network-fabric.md)
- User guides: [guides/machine-network.md](guides/machine-network.md), [guides/network-policy.md](guides/network-policy.md)
- Reference: [network-fabric.md](network-fabric.md)

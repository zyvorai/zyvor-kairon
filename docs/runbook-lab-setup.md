# Runbook: the Kairon lab (runner, cluster access, adding a node)

The nightly workflows (`hardware-migration.yml`, `lab-features.yml`) run on a
self-hosted runner labelled `kairon-lab`. This page records how the lab is
wired and the traps found while setting it up. Evidence rules (what a green
row has to be before a feature stops being experimental) are in
[`STABILITY.md`](STABILITY.md); the rows themselves are in
[`COMPATIBILITY.md`](COMPATIBILITY.md).

## Layout

| Part | Where |
|---|---|
| Runner `kairon-lab-a` (label `kairon-lab`, group `zyvor-build`) | control-plane host, user `ghrunner`, `~/runners/kairon-lab-a` |
| Cluster | k3s on the control-plane host (agent on the second host) |
| Drill identity | ServiceAccount `kairon-lab-drills` in `kairon-system` and a token Secret |
| Scratch namespace | `kairon-lab` (the only namespace where the drills may touch Secrets and ConfigMaps) |

Both hosts also run CI runners. Never drain the host that runs CI while a
workflow is in flight.

## Repository variables and secrets

| Name | Kind | Meaning |
|---|---|---|
| `KAIRON_HW_LAB` | var | `1` on a real lab. The matrix **fails** (not green-with-warning) when unset on the lab runner. |
| `KAIRON_LAB_NODE`, `KAIRON_LAB_NODE_B` | var | Kubernetes node names for single- and two-node drills |
| `KAIRON_HW_NAMESPACE` | var | `kairon-lab` |
| `KAIRON_KUBE_URL` | secret | API URL reachable from the runner (`https://127.0.0.1:6443` when co-located) |
| `KAIRON_KUBE_TOKEN` | secret | token of `kairon-lab-drills` |
| `KAIRON_KUBE_CA` | secret | PEM of the cluster CA |
| `KAIRON_LAB_IMAGE`, `KAIRON_LAB_PRESSURE_CMD`, `KAIRON_LAB_RELIEF_CMD`, `KAIRON_LAB_CBT_MACHINE`, `KAIRON_LAB_MINIO_SSH` | var | per-drill inputs; a drill missing its input is reported `skipped`, never `pass` |
| `KAIRON_HW_*`, `KAIRON_UI_URL`, `KAIRON_UI_TOKEN`, `KAIRON_MIGRATION_PORT` | var / secret | the migration matrix's inputs: the full table, and which are still unset, is in [`runbook-migration-matrix.md`](runbook-migration-matrix.md#inputs) (`scripts/migration-matrix.sh env`) |

Set secrets by piping, never on a command line:
`kubectl -n kairon-system get secret kairon-lab-drills-token -o jsonpath='{.data.token}' | base64 -d | gh secret set KAIRON_KUBE_TOKEN`.
Take the CA from the same Secret's `ca.crt`. An empty value is accepted by
`gh secret set` without error, so check the first run if auth fails.

### Incident bundle drill

`lab-features.yml` runs `lab-incident-bundle.sh` only when `KAIRON_LAB_NODE`,
`KAIRON_LAB_IMAGE`, `KAIRON_UI_URL` and `KAIRON_UI_TOKEN` are set; otherwise it
is `skipped` with a warning. The feature needs every row, so set the others too.

| Name | Kind | Needed for | Meaning |
|---|---|---|---|
| `KAIRON_UI_URL` | var | the drill | kairon-ui base URL reachable from the runner, with the node console relay enabled |
| `KAIRON_UI_TOKEN` | secret | the drill | the shared kairon-ui token (root-equivalent) |
| `KAIRON_LAB_UI_CA` | secret | self-signed kairon-ui | PEM of its certificate or CA; the certificate must survive restarts |
| `KAIRON_LAB_UI_INSECURE` | var | instead of the CA | `true` skips certificate verification; throwaway labs only |
| `KAIRON_LAB_UI_ADMIN_PASSWORD` | secret | `admin session` | password of the `admin` account |
| `KAIRON_LAB_UI_VIEWER_USERNAME` | var | `non-admin account refused` | an account with `admin: false`, no `role`, and access to the drill namespace |
| `KAIRON_LAB_UI_VIEWER_PASSWORD` | secret | `non-admin account refused` | its password |
| `KAIRON_LAB_EBPF` | var | `packet capture` | `1` boots the Machine on FluxVM's eBPF dataplane; the node needs it |
| `KAIRON_LAB_FLUXVM_TOKEN` | secret | token-protected FluxVM | bearer token of the runner's local FluxVM |

Add the non-admin account to `ui.auth.users` (the drill never creates or changes
accounts), with a hash from `kairon-ui -hash-password`, and
`namespaces: [<drill namespace>]` if namespace scoping is on.

The runner has to be on `KAIRON_LAB_NODE` itself: the drill reads the guest's
console from FluxVM on `127.0.0.1:7788` and checks FluxVM's diagnostics
directory (`/var/lib/fluxvm/diagnostics`) with `sudo -n test`. Without that
sudo right the `cleanup` case is `not run`. It also needs `curl`, `python3`,
`openssl`, `file` and GNU coreutils.

## Registering the runner

1. Create the runners directory as root if it does not exist and give it to
   the runner user: `sudo mkdir -p /home/ghrunner/runners && sudo chown ghrunner: /home/ghrunner/runners`.
2. Register with `--labels kairon-lab --runnergroup zyvor-build`, install and
   start the service.
3. A scheduled run may pick the runner up immediately; that is expected.

## Adding a node to the k3s cluster

- Copy the same `k3s` binary version as the server; skewed versions are not supported.
- Put the agent token in a root-only env file (`/etc/systemd/system/k3s-agent.service.env`, mode 600), not in the unit.
- Start with `k3s agent --server https://<server>:6443`. **Do not pass
  `--disable-kube-proxy` to the agent**: it is a server flag, the agent exits
  with `flag provided but not defined`. Kube-proxy replacement is set on the
  server (Cilium) and applies to the whole cluster.
- Check `kubectl get nodes` shows `Ready`, then that Cilium is Running on it.

## Resetting the lab to clean

Delete workloads, not the platform: uninstall the Helm releases, then delete
the application namespaces (`netra-system`, `veyron-*`, `envoy-gateway-system`).
Their PersistentVolumes use the `Delete` reclaim policy, so their data goes with
them. Keep k3s, Cilium, the Kairon host services, the runners, and the
`kairon-lab` ServiceAccount, RBAC and repo secrets: removing the cluster
invalidates `KAIRON_KUBE_TOKEN` and `KAIRON_KUBE_CA`. CRDs and cluster-scoped
roles of the removed apps outlive their namespaces; delete them by name.

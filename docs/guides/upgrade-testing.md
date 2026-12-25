---
title: Upgrade testing
description: Which release-to-release upgrade paths CI tests, what it checks, and what it cannot prove.
---

# Upgrade testing

The `kind-upgrade` workflow installs a **published** chart on a single-node kind
cluster, creates resources with it, upgrades to the chart and images built from
the commit under test, and checks the result
([`scripts/test-kind-upgrade.sh`](https://github.com/zyvorai/zyvor-kairon/blob/main/scripts/test-kind-upgrade.sh)).

## Tested paths

| From (published chart) | How it upgrades |
| --- | --- |
| 0.10.14 | CRDs with `kubectl apply`, then `helm upgrade --reset-then-reuse-values` |
| 0.11.0-rc1 | CRDs with `kubectl apply`, then `helm upgrade --reset-then-reuse-values` |
| 0.10.14 | `kaironctl upgrade` |

The plain Helm path is:

```bash
# CRDs first, from the release you are upgrading to.
kubectl apply --server-side --force-conflicts -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/vX.Y.Z/deploy/crd.yaml
helm upgrade kairon oci://ghcr.io/zyvorai/charts/kairon --version X.Y.Z -n kairon-system --reset-then-reuse-values
```

`--force-conflicts` is needed because `helm install` owns the CRDs' fields; see
[CRD versioning](crd-versioning.md#upgrading-an-existing-cluster).

## What is checked after the upgrade

- `kairon-controller` rolls out and answers `/readyz`; the new `kairon-node` Pod
  runs and answers `/healthz`; no container restarted.
- The live CRDs match `deploy/crd.yaml`, and a value set at install is still in
  effect.
- Every permission the chart's Roles and ClusterRoles give its ServiceAccounts
  is granted, and neither component logged a refusal from the API server.
- Machines, sets, pools, instance types, preferences, quotas, budgets, network
  objects, policies, a snapshot schedule and an image keep their UID and `spec`,
  and the new CRDs still accept them as stored.
- The new controller schedules a new Machine and keeps a running reservation Pod
  for Machine capacity (new in 0.11.0).

## What this does not prove

kind has no FluxVM and no KVM, so no VM ever exists. The test says nothing about:

- running VMs surviving a `kairon-node` restart, or their disks and networking;
- live or cold migration, during or after an upgrade, or between nodes on
  different versions (there is one node);
- `kairon-node` becoming Ready: its readiness follows FluxVM;
- deleting a scheduled Machine: `kairon-node` keeps its finalizer until FluxVM
  confirms the VM is gone;
- the dashboard, admission webhook, migration TLS, CSI driver, gateway and the
  other optional components, which the test leaves off;
- rollback, `deploy/*.yaml` or systemd installs, and releases older than 0.10.14.

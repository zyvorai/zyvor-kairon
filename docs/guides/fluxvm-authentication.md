# Running Kairon against an authenticated FluxVM

> **Version requirement.** Everything on this page, except the problem description, is **on `main` and unreleased**:
> `--fluxvm-token-file`, the `KAIRON_FLUXVM_TOKEN` fallback and the chart value `fluxvm.tokenSecretName` are **not** in
> the released Kairon v0.10.12 or chart 0.10.12. With v0.10.12, `--set fluxvm.tokenSecretName=...` is silently ignored,
> the node gets no token, every FluxVM call returns `401`, Machines go to `Error`, and `kaironctl doctor` still reports
> all ok. **With a released Kairon, run FluxVM without authentication (loopback only); that also rules out Studio
> sign-in on that host.** Use this page only with a Kairon built from `main` (or the next release, once cut).
> Also, `fluxctl user` and `fluxctl token` are missing from the published FluxVM 0.4.35; check your `fluxctl` before you
> rely on them. This was found in a clean-room run; see [Install](../getting-started.md#read-this-first-version-requirements).
>
> | Kairon | Authenticated FluxVM |
> |---|---|
> | v0.10.12 and earlier | not supported |
> | `main`, unreleased | supported as described below |
>
> Symptom on a release without it: Machines in `Error` and `fluxvm GET /v1/vms?name=...: HTTP 401` in
> `kubectl -n kairon-system logs ds/kairon-node`.

Once a node's FluxVM has any `[[auth.tokens]]`, `[[auth.users]]` (Studio login) or OIDC entry, it requires
authentication on **every** request, including requests from loopback. Without a token, `kairon-node` gets `401` and can
no longer see or manage its Machines. This page shows how to give Kairon a token. Nothing changes if FluxVM has no
authentication configured: with no token set, Kairon sends no `Authorization` header, as before.

`/healthz` and `/readyz` stay open, so a node still reports Ready while its token is missing or wrong. Watch the
Machines instead (see [What you will see](#what-you-will-see)).

## What reads the token

| Component | Flag | Fallback |
|---|---|---|
| `kairon-node` (DaemonSet `kairon-system/kairon-node`) | `--fluxvm-token-file PATH` | `$KAIRON_FLUXVM_TOKEN`, then `$FLUXVM_TOKEN` |
| `kairon-migration-adapter-fluxvm` | `--fluxvm-token-file PATH` | `$KAIRON_FLUXVM_TOKEN`, then `$FLUXVM_TOKEN` |

`kairon-controller`, `kairon-ui` and `kaironctl` do not talk to FluxVM. The UI reaches a node's FluxVM only through
`kairon-node`'s console relay, which uses the node's token for the upstream call (including the Studio proxy, the
console WebSocket, logs and backup downloads).

- The token is read from a file, trimmed, and **re-read when the file changes** (checked at most once a second). A
  rotated Secret takes effect without restarting the pod.
- It is never a flag value, so it cannot show up in `ps`, in `--help` or in a pod spec. Prefer the file; the environment
  variable is a fallback.
- It is never written to logs, errors, metrics, events or Machine status.
- Use a token with `role = "admin"`: Kairon creates, stops and deletes VMs. A `read-only` token gets `403` on the first
  write.

## Set it up

### 1. Make the token and keep it in a file

On a machine you trust, put a long random token in a file that only you can read. Do not type it on a command line.

```sh
umask 077
head -c 32 /dev/urandom | base64 | tr -d '\n=' > fluxvm-token.txt
```

### 2. Create the Secret (before enabling FluxVM auth)

```sh
kubectl -n kairon-system create secret generic fluxvm-token --from-file=token=./fluxvm-token.txt
```

The Secret name is yours to choose; the key must match `fluxvm.tokenSecretKey` (default `token`).

### 3. Upgrade Kairon

With Helm:

```sh
helm upgrade kairon charts/kairon -n kairon-system --reuse-values \
  --set fluxvm.tokenSecretName=fluxvm-token
```

The chart mounts the Secret read-only at `/etc/kairon/fluxvm-token` in `kairon-node` (and in the chart-managed
migration adapter) and passes `--fluxvm-token-file=/etc/kairon/fluxvm-token/token`. The Secret is mounted `0440` and
the pod's `fsGroup` is 65532, so the non-root node can read it. `fluxvm.tokenSecretName` unset (the default) renders
exactly what it did before.

Without Helm, mount the Secret yourself and add the flag to the `kairon-node` args:

```yaml
args: ["--fluxvm-token-file=/etc/kairon/fluxvm-token/token", "..."]
volumeMounts: [{name: fluxvm-token, mountPath: /etc/kairon/fluxvm-token, readOnly: true}]
volumes: [{name: fluxvm-token, secret: {secretName: fluxvm-token, defaultMode: 0440}}]
```

Make sure the pod can read it (`fsGroup: 65532`). For a `kairon-node` run directly on a host (macOS or systemd), use
`--fluxvm-token-file` with a file of mode `0600`, or `KAIRON_FLUXVM_TOKEN` in its environment file.

Check the node picked it up. The log line names the source, never the token:

```sh
kubectl -n kairon-system logs ds/kairon-node | grep "FluxVM authentication"
# {"msg":"FluxVM authentication","token":"file /etc/kairon/fluxvm-token/token"}
```

### 4. Add the token to FluxVM, on each node

Only now turn authentication on. In `/etc/fluxvm.toml` add an admin entry named `kairon`, with the same token as the
Secret holds:

```toml
[[auth.tokens]]
name  = "kairon"
role  = "admin"
token = "PASTE-THE-CONTENTS-OF-fluxvm-token.txt"
```

Edit the file as root (it holds a credential: mode `0600`, owned by root, never in a ticket or chat), then restart the
daemon (`systemctl restart fluxvm`). Adding a Studio user (`fluxctl user add NAME --role admin`) also turns
authentication on for every request, so the same order applies.

Within a reconcile pass (10 s by default) `kairon-node` is authenticating. To confirm:

```sh
kubectl get machines -A -o custom-columns=NS:.metadata.namespace,NAME:.metadata.name,PHASE:.status.phase
kubectl get machines -A -o jsonpath='{range .items[*]}{.metadata.name}{" "}{.status.conditions}{"\n"}{end}' | grep FluxVMAuthRequired
```

No Machine should carry `FluxVMAuthRequired`.

## Rollout order

1. Create the token Secret (step 2). Nothing changes yet.
2. Upgrade Kairon with `fluxvm.tokenSecretName` (step 3). FluxVM still accepts anonymous requests, and now also gets a
   bearer token it ignores.
3. Add the `[[auth.tokens]]` entry to `/etc/fluxvm.toml` and restart FluxVM, **one node at a time** (step 4). Check each
   node before the next.

Doing it the other way round (FluxVM auth first) makes `kairon-node` unauthenticated until the new Kairon is rolled out.
Running Machines keep running: the guests do not depend on the API, and Kairon keeps their phase (see below).

## What you will see

If FluxVM answers `401` or `403`:

- Each affected Machine keeps its phase (it is **not** moved to `Error`) and gets `Ready=False` with reason
  `FluxVMAuthRequired`. The message reads: `FluxVM requires a valid token: set --fluxvm-token-file (or
  KAIRON_FLUXVM_TOKEN) to the token of an [[auth.tokens]] entry in fluxvm.toml; see docs/guides/fluxvm-authentication.md`.
  `403` says the token's role is not enough and that Kairon needs `role = "admin"`.
- After a `401`, `kairon-node` stops calling FluxVM for 5 s, then 10 s, 20 s, up to 1 minute, and answers from memory
  meanwhile. A changed token file ends the wait at once. A `403` does not back off.
- `kairon-node` logs `FluxVM rejected this node's credentials` (once per change) and its console relay answers `502`
  with the same message instead of passing a `401` to the dashboard.
- The `--console-token` of the relay (`KAIRON_NODE_CONSOLE_TOKEN`) is unrelated: it is what `kairon-ui` presents to the
  node, not what the node presents to FluxVM.

## Rotate the token

1. Add a second `[[auth.tokens]]` entry (for example `name = "kairon-next"`) with the new token and restart FluxVM.
2. Update the Secret: `kubectl -n kairon-system create secret generic fluxvm-token --from-file=token=./new-token.txt
   --dry-run=client -o yaml | kubectl apply -f -`. Kubelet refreshes the mounted file within about a minute; Kairon
   re-reads it on its next request, no restart.
3. Remove the old entry from `fluxvm.toml` and restart FluxVM.

## Roll back

To go back to anonymous loopback: remove the `[[auth.tokens]]` / `[[auth.users]]` / OIDC entries from `/etc/fluxvm.toml`,
restart FluxVM, then (optionally) `helm upgrade ... --set fluxvm.tokenSecretName=` and delete the Secret. Kairon with a
token configured still works against an anonymous FluxVM; it just sends a header that is not checked. If you only want
to undo the Kairon side and keep FluxVM authentication, you cannot: `kairon-node` needs the token.

If a node was left on a bad token, fix the Secret (or the `fluxvm.toml` entry) and the node recovers on its own, within
the backoff or at once when the file changed.

## `fluxctl` on the host

`fluxctl` run on the FluxVM host (as root or as another user) in its default **local** mode opens the daemon's state
directory directly and does not use the REST API, so it needs no token. Commands that talk to a daemon over HTTP do, once
authentication is on: `--server URL` or `FLUXVM_URL`, a saved context, and the commands that query the running daemon
(for example `fluxctl alerts`). They read the token from, in order:

1. `--server-token TOKEN`, or the environment variable `FLUXVM_TOKEN` (the flag lands in the process list; prefer the
   variable);
2. the token of the current or `--context` context saved with `fluxctl context add NAME --server URL --token ...`, or
   `--token-keychain SERVICE` on macOS (kept in a `0600` file or the Keychain).

For a one-off command with the token in a file:

```sh
FLUXVM_TOKEN="$(cat /root/fluxvm-token.txt)" fluxctl --server http://127.0.0.1:7788 list
```

Use a separate `[[auth.tokens]]` entry for people (for example `name = "ops"`) rather than reusing Kairon's, so that each
can be rotated and revoked alone. A LaunchAgent never gets a token written into its plist; save it in a context.

`FLUXVM_TOKEN` and `FLUXVM_URL` are also what the `scripts/lab-*.sh` helpers read.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| Machines show `FluxVMAuthRequired`, message says "requires a valid token" | No token, a wrong one, or a rotated one FluxVM has not got | Compare the Secret with the `[[auth.tokens]]` entry (without printing either); check the pod runs with `--fluxvm-token-file` |
| Message says "refused this token's role" | A `read-only` token | Use `role = "admin"` |
| `read FluxVM token file` or "token file ... is empty" at start | Secret missing, or key name differs from `fluxvm.tokenSecretKey` | `kubectl -n kairon-system get secret fluxvm-token` (names only) |
| Node pod `CrashLoopBackOff` right after the upgrade | The Secret does not exist yet, so the volume cannot mount | Create the Secret first (step 2) |
| Studio or the console work in the browser but Machines show `FluxVMAuthRequired` | Studio login is separate from the API token | Add the `[[auth.tokens]]` entry |

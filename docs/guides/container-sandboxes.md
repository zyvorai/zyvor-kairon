# Container sandboxes (`spec.sandbox.oci`)

Run an OCI container image as a Machine on a FluxVM node, with a docker-like CLI. There is no Docker daemon and no Podman. On a macOS node
the image runs in its own lightweight VM; on a Linux node it runs as a native FluxVM container. Experimental.

## Where it runs

| Node | `runtime` | What you get |
|---|---|---|
| **macOS** (Virtualization.framework) | empty (the node's default), or `vm` | One lightweight VM per container: its own kernel, published `ports`, health checks, `offline`/`allowHosts`. `linux/amd64` images run under Rosetta. The host needs FluxVM's OCI boot artifacts (`oci-kernel`, `oci-initrd`, from FluxVM's `scripts/build-oci-boot.sh`; see FluxVM's `docs/oci-sandboxes.md`). |
| **Linux** | `container` | FluxVM's own container runtime (`docs/linux-runtime.md` in FluxVM): namespaces, cgroup v2 limits, seccomp and dropped capabilities, managed as a transient systemd unit. **It shares the node's kernel**, so it is for code you trust: `trust` must be `dev` or `trusted`. The image's architecture must be the node's. |

Pick the node type with a node selector (`kubernetes.io/os=darwin` or `linux`). A node whose FluxVM cannot run the track reports the error on
the Machine: Linux microVMs do not run container images (FluxVM answers `runtime=vm` for an OCI image on Linux with an error), which is why a
Linux node needs `runtime: container`.

What a native Linux container does **not** have yet (Kairon refuses these at admission rather than leaving the Machine in `Error`):
`healthCheck`, `maxRestarts` and `allowHosts`. It has loopback only by default; reach a server with published `ports` or with `hostNetwork: true`
(trust `dev` or `trusted`, the node's own network). `ports`, `mounts`, restart policy (`restart: on-failure|always`), `env`, `user`, `workdir`,
`writableRoot`, `exitPolicy`, `offline` and `spec.resources` work.

## Published ports

| | macOS (`vm`, or `runtime` empty) | Linux (`runtime: container`) |
|---|---|---|
| Syntax | `HOST:CONTAINER` or `PORT`, optional `/tcp` | `[HOSTIP:]HOST:CONTAINER[/udp]` or `PORT` |
| Listens on | the node's `127.0.0.1` | `127.0.0.1` unless `HOSTIP` is given (`0.0.0.0:8080:80`, `[::1]:8080:80`) |
| Host ports | 1024 and up | any; at most 32 entries |
| With `offline` | refused | allowed: the container needs no network card |
| With `hostNetwork` | not applicable | refused |

Admission applies the Linux rules only when `runtime` is `container`; an empty or `auto` runtime keeps the macOS ones. On Linux, the FluxVM
daemon serves the ports and must run as root. The app inside sees every client as `127.0.0.1`. A port already taken on the node fails the
create. The port is on the node, not on a Service or a guest IP, so `NetworkPolicy` does not filter it.

**A non-loopback `HOSTIP` exposes the container on the node's network**, to anyone who can reach the node. Whoever may create a Machine may
ask for that (as with `hostNetwork`); Kairon has no further gate on it.

## Bind mounts

```yaml
  sandbox:
    oci:
      image: alpine:3.22
      runtime: container
      trust: dev
      mounts:
        - {source: /srv/kairon/team-a, target: /data}
        - {source: /srv/kairon/app.conf, target: /etc/app.conf, readOnly: true}
```

A bind mount gives the container part of the node, so it is refused until **both** of these allow it:

1. **Kairon**, per namespace: `kairon-node --container-mount-allow=team-a=/srv/kairon/team-a,*=/srv/kairon/app.conf`
   (Helm: `node.containerMountAllow`; env `KAIRON_CONTAINER_MOUNT_ALLOW`). Empty, the default, refuses every mount. `source` must **equal** a
   listed path: a sub-directory needs its own entry, and no listed path may lie inside another. `*` means every namespace. Give one path to
   two namespaces only if they may read and change each other's data.
2. **FluxVM**, on the node: `sandbox.container.mount_roots` must contain the source after symbolic links are resolved. FluxVM also refuses a
   source holding its own state, a tenant-scoped token, and `untrusted` or `agent` trust.

Why exact paths: a container with a writable mount can create a symbolic link below it, and FluxVM follows links before checking
`mount_roots`, which is one list for the whole node. A sub-path rule would let that link lead into another namespace's directory. Keep the
parents of every listed path writable only by the operator.

Anyone who can create a Machine in a listed namespace can use its entries. Without `readOnly`, a container running as root (`user: "0"`) writes
to the host path as root, including set-uid files; prefer `readOnly: true`. At most 16 mounts; `target` must be absolute, without `.` or `..`,
not `/` and not under `/proc`, `/sys` or `/dev`. A node checks its list when it creates or starts a container; removing an entry does not stop
a running one.

## The CLI

```bash
# Run to completion, print the exit code, remove the Machine
kaironctl container run --wait --rm alpine:3.22 sh -c 'echo hi; exit 3'
echo $?          # 3

# A long-running service with a published port and a restart policy
kaironctl container run --name web -p 8080:10000 --restart always envoyproxy/envoy:v1.40.0

# x86-64 image under Rosetta, pinned to Mac nodes
kaironctl container run --platform linux/amd64 --node-selector kubernetes.io/os=darwin \
  --wait alpine:3.22 uname -m

# A native container on a Linux node (shares the node's kernel: trust dev or trusted)
kaironctl container run --runtime container --trust dev --node-selector kubernetes.io/os=linux \
  --wait --rm alpine:3.22 echo hi

# A service on a Linux node: a published port (127.0.0.1 only unless you name an address) and a read-only mount
kaironctl container run --runtime container --trust trusted --restart always \
  -p 0.0.0.0:8080:8080 --mount /srv/kairon/web:/usr/share/nginx/html:ro \
  --node-selector kubernetes.io/os=linux --name web nginxinc/nginx-unprivileged:1.30-alpine

# Or listen on the node's own network
kaironctl container run --runtime container --trust trusted --host-network --restart always \
  --node-selector kubernetes.io/os=linux --name web-host nginxinc/nginx-unprivileged:1.30-alpine

kaironctl container ps [-a]
kaironctl container inspect web
kaironctl container rm web
```

Flags go before the image, as with `docker run`; everything after the image
is the container's command. `--wait` waits for the process to exit and
returns its exit code; `--rm` implies `--wait` and deletes the Machine
afterwards; `-d` returns once the Machine exists.

## The Machine

```yaml
apiVersion: kairon.zyvor.dev/v1
kind: Machine
metadata: {name: web}
spec:
  resources: {cpu: "1", memory: 512Mi}      # optional; memory is at least 512Mi
  sandbox:
    oci:
      image: envoyproxy/envoy:v1.40.0
      ports: ["8080:10000"]                     # host ports 1024+, TCP only
      restart: always
      healthCheck: {command: [bash, -c, "echo > /dev/tcp/127.0.0.1/10000"], intervalSeconds: 5}
```

Fields: `image` (required), `platform`, `command`, `entrypoint`, `env`
(`KEY=value`), `workdir`, `user`, `writableRoot`, `exitPolicy` (`keep` or
`poweroff`), `ports`, `restart` (`no`, `on-failure`, `always`),
`mounts` (`source`, `target`, `readOnly`), `maxRestarts`, `healthCheck`, `offline`, `allowHosts` (an egress allow-list),
`profile` (`tiny`, `small`, `standard`), `runtime` (`auto`, `container`, `vm`), `trust` (`dev`, `trusted`, `untrusted`, `agent`) and `hostNetwork`.

Rules checked at admission:

- It excludes `spec.image`, `spec.sandbox.templateName` and `spec.volumes`.
- Without `runtime: container`, `ports` cannot combine with `offline` or
  `allowHosts`, which have no network card to publish on.
- `runtime: container` needs a `trust` of `dev` or `trusted` for a shared-kernel container (FluxVM refuses `untrusted` and `agent` unless
  its operator allows it, and `hostNetwork` is only for `dev` or `trusted`); it refuses `healthCheck`, `maxRestarts` and `allowHosts`;
  `hostNetwork` needs `runtime: container` and cannot combine with `offline` or `ports`.
- `mounts` needs `runtime: container` and trust `dev` or `trusted`.
- `spec.sandbox.oci` is immutable: delete and recreate the Machine to
  change the container.

`status.container` carries the process state, read from FluxVM's sandbox
logs endpoint on each reconcile: `exitCode` once it has exited, `restarts`,
`health` and `initError`.

## Not included yet

- **Secrets:** FluxVM supports write-only `secret_env`, but a Machine
  object is readable by anyone who can read Machines, so there is no field
  for it until Secret references are wired in. Do not put credentials in
  `env`.
- **Logs:** `kaironctl container logs` is not provided; the console tail
  and exit code are on FluxVM's `GET /v1/sandboxes/{id}/logs`, which Kairon
  reads only for `status.container`.
- **Volumes, exec and compose:** named volumes, `container exec` and a
  Docker Engine API socket (for `DOCKER_HOST` and `podman --url`) are
  follow-ups.
- **Linux:** health checks, an egress allow-list and `untrusted` workloads (these need a microVM per image, which FluxVM
  does not do on Linux yet). Not verified on a Linux node from this repo's tests (published ports and bind mounts included): they cover validation, the node's mount gate and the request sent to FluxVM; the run
  itself is FluxVM's native runtime.

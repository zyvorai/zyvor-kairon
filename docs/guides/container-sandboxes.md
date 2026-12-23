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

What a native Linux container does **not** have yet (Kairon refuses these at admission rather than leaving the Machine in `Error`): published
`ports`, `healthCheck`, `maxRestarts` and `allowHosts`. It has loopback only by default; set `hostNetwork: true` (trust `dev` or `trusted`) to
use the node's own network, which is how a server is reached. Restart policy (`restart: on-failure|always`), `env`, `user`, `workdir`,
`writableRoot`, `exitPolicy`, `offline` and `spec.resources` work.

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

# A service on a Linux node: no published ports, so it listens on the node's network
kaironctl container run --runtime container --trust trusted --host-network --restart always \
  --node-selector kubernetes.io/os=linux --name web nginxinc/nginx-unprivileged:1.30-alpine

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
`maxRestarts`, `healthCheck`, `offline`, `allowHosts` (an egress allow-list),
`profile` (`tiny`, `small`, `standard`), `runtime` (`auto`, `container`, `vm`), `trust` (`dev`, `trusted`, `untrusted`, `agent`) and `hostNetwork`.

Rules checked at admission:

- It excludes `spec.image`, `spec.sandbox.templateName` and `spec.volumes`.
- `ports` cannot combine with `offline` or `allowHosts`, which have no
  network card to publish on.
- `runtime: container` needs a `trust` of `dev` or `trusted` for a shared-kernel container (FluxVM refuses `untrusted` and `agent` unless
  its operator allows it, and `hostNetwork` is only for `dev` or `trusted`); it refuses `ports`, `healthCheck`, `maxRestarts` and `allowHosts`;
  `hostNetwork` needs `runtime: container` and cannot combine with `offline`.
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
- **Linux:** published ports, health checks, an egress allow-list and `untrusted` workloads (these need a microVM per image, which FluxVM
  does not do on Linux yet). Not verified on a Linux node from this repo's tests: they cover validation and the request sent to FluxVM; the run
  itself is FluxVM's native runtime.

# Machine image import

How to boot a Machine from a remote qcow2/raw image URL instead of a file an
operator already placed on the node, and what today's real limits are.

## `spec.image.source` vs. `spec.image.path`

| Field | What it means | Node-placement requirement |
|---|---|---|
| `spec.image.path` (default) | A plain file path already present on the node the Machine is scheduled to | An operator/image pipeline has to put the file there first |
| `spec.image.source.httpURL` | A plain `http(s)://` URL to a qcow2/raw image | `kairon-node` downloads it itself into a node-local, digest-keyed cache -- see below |
| `spec.image.source.oci` | A containerDisk registry reference (`quay.io/containerdisks/fedora:40`) | `kairon-node` pulls it by manifest digest into the same cache -- see [OCI containerDisks](#oci-containerdisks) |
| `spec.image.source.format` | `qcow2`/`raw` (default, booted as downloaded) or `ova`, `vmdk`, `vhd`, `vhdx` | Converted through FluxVM's image import before boot -- see [Converting and repairing](#converting-and-repairing) |
| `spec.image.source.repair` | Offline virtio repair for VMs from VMware or another hypervisor | Same |

`spec.image.source` and `spec.volumes` are mutually exclusive with each
other in practice (a Machine only has one boot disk); when `spec.volumes` is
set it still takes priority, exactly as it already does over
`spec.image.path` -- see [`machine-storage.md`](machine-storage.md).

```yaml
apiVersion: kairon.zyvor.dev/v1
kind: Machine
metadata:
  name: web-1
spec:
  image:
    source:
      httpURL: https://cloud-images.example.com/noble-server-cloudimg-amd64.img
    digest: sha256:8f434346648f6b96df89dda901c5176b10a6d83961dd3c1ac88b59b2dc327aa
  resources: {cpu: "2", memory: "4Gi"}
  runtime: {backend: qemu}
  powerState: Running
```

`spec.image.digest` is **required** whenever `spec.image.source` is set --
it's the cache key: without it, two Machines pointing at the same (mutable)
URL would have no way to know whether they mean the same bytes. Format is
`sha256:<64 hex characters>`, the same convention Kairon already uses for
`spec.image.digest` on a plain `spec.image.path` Machine.

## Setup

Set `node.imageCacheDir` in the Helm chart (empty/off by default):

```bash
helm upgrade --install kairon ./charts/kairon -n kairon-system \
  --set node.imageCacheDir=/var/lib/fluxvm/images/cache
```

Create the directory on every VM node first and give it to UID 65532 (`install -d -o 65532 -g 65532 DIR`):
`kairon-node` runs non-root and Kubernetes `fsGroup` does not apply to hostPath volumes. If FluxVM is confined by AppArmor,
the profile must allow the path as well.

This mounts a writable `hostPath` volume into `kairon-node`'s container at
exactly that path (unlike `--image-root`, which only ever validates a path
*string* -- `kairon-node` itself never reads or writes an operator-placed
image file today). The downloaded bytes land at this same absolute path on
the host, which is what makes them visible to FluxVM (a separate process on
the same host) once `spec.image.path` is set to the cache path.

## Self-signed image servers

`source.insecureSkipTLSVerify: true` downloads `httpURL` without verifying
the server certificate, for in-cluster image stores with a self-signed
certificate (Veyron's upload store, for example). The sha256 digest is still
checked before the file enters the cache, so the bytes can't be swapped;
only the transfer's confidentiality is lost. Leave it off for anything on a
public network.

Named, versioned images (`spec.image.imageRef`) live in the
[`MachineImage`](machine-images.md) catalog.

## How it works

On the first reconcile of a `spec.image.source` Machine, `kairon-node`:

1. Streams the URL into a temp file under `<imageCacheDir>/sha256/`, hashing
   as it downloads.
2. Verifies the result against `spec.image.digest` -- a mismatch deletes the
   temp file and the Machine's reconcile fails with a clear error, retried
   next tick.
3. Atomically renames the verified file to `<imageCacheDir>/sha256/<hex digest>`.
4. Sets `spec.image.path` to that cache path in memory for the rest of this
   reconcile -- `resolveBootDiskPath`/FluxVM's own `CreateWithVFIO` see an
   ordinary path, exactly as if an operator had placed it there.

A second Machine (or a later reconcile tick of the same Machine) naming the
same digest skips straight to step 4 -- no re-download. This is the whole
answer to "50 Machines booting the same golden image": the cache path is
content-addressed and immutable once written, so it's shared for free.

## Pre-import inspection

`kaironctl import preflight SOURCE` runs a read-only GuestKit doctor (or reads a
saved report) and calls out common repair issues **before** FluxVM converts
the disk. It is offline: it never contacts a cluster and never writes to the
image.

```bash
kaironctl import preflight ./web01.vmdk
kaironctl import preflight ./web01.ova --firmware efi
guestkit doctor disk.qcow2 --target kvm -o json > doctor.json
kaironctl import preflight disk.qcow2 --from-json doctor.json -o json
```

The table uses `PASS`, `WARN` and `FAIL`; the command exits non-zero on any
`FAIL` (`--strict` also on `WARN`). What it can say is limited to data the
inspection actually exposes:

| Check | Where the data comes from |
| --- | --- |
| `format` | The source name, against the formats Kairon imports (`qcow2`, `raw`, `ova`, `vmdk`, `vhd`, `vhdx`). GuestKit can open VDI; Kairon cannot, so `.vdi` fails here. |
| `firmware` | OVF `firmware` (and `--firmware bios\|efi` for a mismatch), plus GuestKit `BOOT-005` / `BOOT-012` when doctor is run |
| `virtio` / `windows-virtio` | GuestKit `BOOT-006` (missing virtio modules, or a Windows guest that needs virtio-win injection) |
| `fstab` | GuestKit `BOOT-001` (fstab UUID vs partition table). Device names such as `/dev/sdX` are reported only when inspect JSON lists those mounts. |
| `cloud-init` | GuestKit `BOOT-008`, including "Cloud-init not configured" |
| `guest-agent` | Only when inspect JSON lists a qemu-guest-agent package or service — a short `packages.sample` is not treated as absence. GuestKit doctor has no dedicated guest-agent check today. |

### Optional hardening and identity audit

`--audit` adds a second, read-only pass: `guestkit image-audit -o json` on the
same disk, with its findings merged into the report (hardening, boot and
identity rule sets by default).

```bash
kaironctl import preflight ./vnf.qcow2 --audit
kaironctl import preflight ./vnf.qcow2 --audit-scope telecom \
  --audit-rules deploy/guestkit/telecom-audit-rules.yaml \
  --audit-waivers deploy/guestkit/telecom-audit-waivers.yaml -o json
```

| Flag | Passed to guestkit as |
| --- | --- |
| `--audit-scope SCOPE` | `--scope SCOPE`, verbatim. Kairon does not validate it. |
| `--audit-rules FILE` | `--rules FILE` (your own rules) |
| `--audit-waivers FILE` | `--waivers FILE` (accepted risks, with reason and optional expiry) |

Any `--audit-*` flag implies `--audit`. It needs a local disk, so it cannot be
combined with `--from-json` and is skipped (with a warning) for an OVA or URL.

Each finding becomes one row (check `audit-<category>`, with the guestkit rule
id in the JSON `id` field and `source: image-audit`). `critical` and `high`
findings are `FAIL`; `medium` and `low` are `WARN`; `info` is recorded as
`PASS` so `--strict` is not tripped by notes. A leading `audit` row gives the
scope, finding count and how many findings were waived.

If the installed guestkit has no `image-audit` command, or does not know the
scope you asked for (the `telecom` scope ships separately from the command),
preflight adds a single `audit` `WARN` saying so and keeps the doctor results.
Any other `image-audit` failure, such as an invalid rules file, is a `FAIL`
with guestkit's error line.

`deploy/guestkit/telecom-audit-rules.yaml` and `telecom-audit-waivers.yaml` are
starting points in guestkit's rules and waivers formats; adjust paths and
patterns to your image. The Go tests check their field names against
guestkit's strict parsers, but they have not been run through a live
`guestkit`.

An OVA/OVF is parsed for firmware and OS, but is not handed to `guestkit`
(it is an archive). Preflight the VMDK (or converted qcow2) for virtio,
fstab and cloud-init. `guestkit` must be on `PATH` unless you pass
`--from-json`. See [CLI.md](../CLI.md) and
[migrate-from-vmware.md](migrate-from-vmware.md).

## Converting and repairing

With `format: ova` (or `vmdk`, `vhd`, `vhdx`) or `repair: true`, kairon-node
downloads and verifies the file as above, then calls FluxVM's
`POST /v1/images/import` with the cached path. FluxVM converts it to raw and,
with `repair`, fixes the guest offline: VMware tools disabled, virtio modules
added to the initramfs and the initramfs rebuilt, `/dev/sdX` moved to
`/dev/vdX` in fstab and grub, persistent NIC rules dropped and a DHCP fallback
added. A Windows guest gets the virtio-win drivers (viostor, vioscsi,
NetKVM, vioserial) injected instead, when FluxVM has `virtio_win_dir` set
(see FluxVM's `docs/import-vmware.md`). The resulting disk paths are
recorded in `<imageCacheDir>/imported/kairon-<digest prefix>[-repaired].json`,
so the import runs once per digest per node.

Every disk of a multi-disk OVA is attached. The first is the boot disk; each
further disk N becomes data disk `import-diskN` (SCSI serial `import-diskN`),
created by FluxVM as a per-Machine qcow2 overlay on the imported file before
the first boot. Machines booted from the same import never share writes.
`spec.disks` names may not start with `import-disk`.

FluxVM reads the file from the same path kairon-node downloaded it to, so
`imageCacheDir` must be the same host directory for both. The chart mounts
`node.imageCacheDir` from the host at the same path, so this holds whenever
it is set. `kaironctl import ova` builds such a Machine from an
OVA; see [migrate-from-vmware.md](migrate-from-vmware.md).

```yaml
spec:
  image:
    source:
      httpURL: https://files.example.com/web01.ova
      format: ova
      repair: true
    digest: sha256:...
```

Releases before `0.10.11` handed FluxVM the cached OVA without its `.ova` name,
so it was converted as one raw disk and the Machine ran without booting. After
upgrading, delete such a Machine, then the record
`<imageCacheDir>/imported/kairon-<digest>*.json` and the directory of the same
name under FluxVM's `images/imported/`, and create the Machine again.

## UEFI guests

A guest installed on VMware with EFI firmware needs UEFI to boot. Set it per Machine:

```yaml
spec:
  firmware: uefi
  runtime: {backend: qemu}
```

On each node that should run such Machines:

1. Install OVMF (AAVMF on arm64).
2. In FluxVM's config set `qemu_ovmf_vars_template` to the vars file that matches
   the code image (a 4M code image needs the 4M vars file).
3. Give kairon-node the code image: `--uefi-firmware=/usr/share/OVMF/OVMF_CODE_4M.fd`,
   `KAIRON_UEFI_FIRMWARE`, or the chart's `node.uefiFirmware`. It is a path on the
   node as FluxVM sees it; kairon-node passes it on and does not open it.

Without step 3 the Machine fails with an error naming the flag. The scheduler does
not know which nodes are set up, so use `spec.placement.nodeSelector` or label the
nodes consistently. Use the same path on nodes you migrate between.

What this does not do:

- There is no `firmware: bios`. An unset field keeps the node's FluxVM default,
  and a node whose FluxVM sets `qemu_ovmf_code` boots every qemu VM with UEFI.
  Leave `qemu_ovmf_code` unset to run BIOS and UEFI Machines on one node.
- With `spec.security.secureBoot: true`, kairon-node sends no firmware path:
  Secure Boot keeps using FluxVM's `qemu_ovmf_code` and vars template.
- VMware's NVRAM is not imported. The new variable store has no boot entries, so
  the guest needs a bootloader at the fallback path (`EFI/BOOT/BOOTX64.EFI`).
- The field applies when the VM is created. A later change is not applied by stop and start
  unless `spec.image.onStop: Discard` rebuilds the VM.

Covered by unit tests only; no UEFI guest has been booted from this path.

## OCI containerDisks

`spec.image.source.oci` boots the same containerDisk images KubeVirt uses:
a container image whose layers hold the disk under `/disk/` (for example
`quay.io/containerdisks/fedora`). No container runtime is involved;
kairon-node speaks the registry v2 API directly.

```yaml
spec:
  image:
    source:
      oci: quay.io/containerdisks/fedora:40
    digest: sha256:<manifest or index digest>
```

- `spec.image.digest` is the **manifest (or multi-arch index) digest**,
  for example from `crane digest quay.io/containerdisks/fedora:40` or
  `skopeo inspect`. The pull is always by that digest; the tag is a label.
  A reference that carries its own `@sha256:` must match it.
- For an index, the `linux/<node arch>` manifest is used. Layers are
  searched top-down for the first regular file under `disk/`. Every
  manifest and layer is checked against its digest while streaming, and
  nothing reaches the cache unless all checks pass.
- The disk lands at `<imageCacheDir>/oci/sha256/<manifest digest>` and is
  shared by every Machine on the node naming that digest. `format` and
  `repair` work as for `httpURL`.
- HTTPS only, anonymous pulls only (including the anonymous bearer-token
  flow Docker Hub, quay.io and ghcr.io use for public images). gzip and
  uncompressed layers; zstd layers are rejected.

## Size limit

`kairon-node` caps what it will fetch for one image: `-image-max-download-bytes` (env
`KAIRON_IMAGE_MAX_DOWNLOAD_BYTES`), **256 GiB** by default (`0` means the default). It applies to an `httpURL`
download (a larger `Content-Length`, or a body that runs past the limit, fails the download and leaves no temp file, so an
endless response cannot fill the cache disk) and to an OCI containerDisk pull (the compressed layer and the extracted
disk file, each). The digest pin still decides whether the bytes are accepted; the cap only bounds how many are read.
The error says `exceeds the N byte limit (kairon-node -image-max-download-bytes)`.

On a Helm install set `node.imageMaxDownloadBytes` (for example `--set node.imageMaxDownloadBytes=107374182400` for
100 GiB); the chart passes it to `kairon-node` as `--image-max-download-bytes`, and leaving it at `0` renders no flag,
so the 256 GiB default applies. On a `deploy-remote.sh` host put the environment variable in
`/etc/kairon/kairon-node.env`, which the script leaves untouched on redeploys. The limit itself has been exercised by
unit tests only; the Helm value is checked by `helm template` in `make helm-check` and has not been installed on a
cluster.

## Backing files are refused

A qcow2 whose header names a backing file is refused on the node: for an image that arrives through
`spec.image.source` (an `httpURL`, an `oci` containerDisk, an uploaded or catalog image) the Machine fails with
`image ... is a qcow2 with a backing file; flatten it (qemu-img convert) before use`. The backing path would be opened
on the node by `qemu-img` and by the hypervisor, so an image author could otherwise pull any file `kairon-node` can read
into the guest's disk, and the digest pin does not help because the author controls the bytes. Flatten such an image first:

```bash
qemu-img convert -O qcow2 backed.qcow2 flat.qcow2
```

Conversions of qcow2 sources now pass `-f qcow2` instead of letting `qemu-img` probe the format. A file you place at
`spec.image.path` yourself is not part of this check (it is an operator-placed path). Unit tests cover the refusal;
it has not been tried with a real backed image on a node.

Before an import, kairon-node also checks the downloaded source and fails the Machine, without calling FluxVM, when:

- an OVA holds anything but plain files with a bare name (repack with `tar --format=ustar`, or `gnu` for
  members over 8 GiB), more than 64 of them, a repeated name, or not exactly one `.ovf` of at most 1 MiB;
- the OVF has a DTD, a compressed or chunked file, or references a file that is not in the OVA;
- a disk is a text VMDK descriptor, a split or delta VMDK, ESX sparse or QED, a qcow2 with a backing or external
  data file, or declares more than 64 TiB.

Imports already recorded on a node are not checked again.

## Uploading images

For an image that isn't already on a web server or registry, upload it to
kairon-ui's image store and boot it through the same `httpURL` path:

The routes are `GET /api/v1/images` (any session), `PUT` and `DELETE
/api/v1/images/{name}` (administrator only) and `GET /images/sha256/{digest}`,
which `kairon-node` uses to download the image and is unauthenticated: it
verifies the bytes against `spec.image.digest`, and anyone who can reach
kairon-ui and knows a digest can fetch that image. See the
[kairon-ui API reference](kairon-ui-api.md).

```bash
helm upgrade kairon ./charts/kairon -n kairon-system --reuse-values \
  --set ui.enabled=true --set ui.imageStore.enabled=true \
  --set node.imageCacheDir=/var/lib/fluxvm/images/cache

export KAIRON_UI_URL=https://kairon-ui.example.com KAIRON_UI_TOKEN=<admin session token>
kaironctl image upload ./noble-server-cloudimg-amd64.qcow2 --name ubuntu-24.04
```

```yaml
image:
  source:
    httpURL: https://kairon-ui.kairon-system.svc:18082/images/sha256/8f43...
    format: qcow2
    insecureSkipTLSVerify: true   # only when kairon-ui serves a self-signed certificate
  digest: sha256:8f43...
```

- kaironctl hashes the file first and sends the digest; kairon-ui rejects
  the upload if the bytes it received hash differently. Blobs are stored
  once per digest on a PVC (`ui.imageStore.size`, `storageClassName`, or
  `existingClaim`); names are pointers, and deleting the last name pointing
  at a blob deletes it.
- Upload and delete need an admin account; listing needs any login.
- `GET /images/sha256/<digest>` is **unauthenticated** so kairon-node can
  fetch without kairon-ui credentials (it verifies the digest itself).
  Anyone who can reach kairon-ui and knows a digest can download that
  image; keep secrets out of uploaded images or restrict network access.
- `ui.imageStore.publicURL` sets the URL nodes download from. The default
  `https://kairon-ui.<namespace>.svc:<port>` needs cluster DNS from the node
  host (kairon-node runs with `hostNetwork`). kairon-ui serves HTTPS, usually
  with a self-signed certificate, so `kaironctl image upload` prints
  `insecureSkipTLSVerify: true` in the snippet whenever the dashboard's
  certificate is self-signed: the transfer is still encrypted and the pinned
  `sha256` still guarantees the bytes, only the server's identity is not
  verified. Give the dashboard a certificate your nodes trust
  (`ui.tls.secretName`) and the flag disappears.
- One upload is capped at `ui.imageStore.maxBytes` (64Gi by default).

## Real limits today (v1 of this feature)

- **Imported data disks live and die with the runtime.** Like the boot
  overlay, `import-diskN` is kept across Stop and lost when the runtime is deleted
  (the Machine is deleted, or stopped with `spec.image.onStop: Discard`). Use `spec.disks` with a PVC for data that must
  survive that.
- **No private sources.** No credentials-Secret mechanism for either
  `httpURL` or `oci` (a URL with embedded credentials works the same as any
  other `http.Client` request; private registries are refused).
- **No cache eviction.** `<imageCacheDir>` only ever grows; freeing disk
  space is an operator concern (`du`/manual cleanup), not something Kairon
  automates.
- **Single-node cache, not cluster-wide.** Two Machines scheduled to
  *different* nodes each download their own copy into their own node's
  `imageCacheDir` -- there's no cluster-wide image registry/replication.
- **Validated at admission time only when `webhook.enabled`.** With the
  admission webhook off (the default), a malformed `spec.image.source` (no
  digest, non-`http(s)` URL) still surfaces -- just later, as a stuck
  Machine reconcile error instead of an immediate `kubectl apply` rejection.

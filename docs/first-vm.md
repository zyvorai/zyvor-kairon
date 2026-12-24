---
title: Your first VM
description: Boot one Machine from an OCI image, from the dashboard or with kubectl, then delete it.
---

# Your first VM

Boot one Machine from a public containerDisk image, check it, and delete it. Creating a Machine from an
OCI image and the New machine form have been run on a live single node ([what was tested](STATUS.md#tested-live)).

> This page follows `main`. The latest release is v0.10.14; what changed since is under **Unreleased** in the
> [release notes](https://github.com/zyvorai/zyvor-kairon/blob/main/RELEASE_NOTES.md) and needs a build from `main`, including the dashboard's OCI image choice and size presets.

## Before you start

- Kairon is [installed](getting-started.md) and one node is labelled `kairon.zyvor.dev/capable=true`.
- The node has an image cache, because the node downloads the image into it. Create the directory on the
  node and set the chart value; the directory must belong to UID 65532:

```bash
sudo install -d -o 65532 -g 65532 /var/lib/kairon-node/image-cache          # on the node
kaironctl config set node.imageCacheDir=/var/lib/kairon-node/image-cache    # from your workstation
```

- The digest of the image you want, for example from `crane digest quay.io/containerdisks/ubuntu:24.04`
  or `skopeo inspect`. Pulls are anonymous and HTTPS only.

## From the dashboard

You need the dashboard ([enable it](getting-started.md#deploy-the-web-dashboard)) and an **administrator**
account: only administrators can boot a registry image.

1. Open **Compute > Machines** and choose **New machine**.
2. Enter a name.
3. Under **Image**, choose **OCI image from a registry…**, then enter the reference and its `sha256:` digest.
4. Under **Size**, pick **Small** (1 CPU, 1Gi), **Medium** (2 CPU, 2Gi), **Large** (4 CPU, 8Gi),
   **X-large** (8 CPU, 16Gi) or **Custom**. The line below says whether any node has room by CPU and memory.
   It is a warning only.
5. Leave **Backend** on `qemu`. See the [Firecracker known issue](troubleshooting.md#known-issues).
6. Paste an SSH public key. Without one the form asks you to confirm, because it sets no password.
7. Choose **Create machine**.

The other image choices (a `MachineImage`, an uploaded image, a node catalog entry, or a path on the node)
are in the [dashboard guide](guides/kairon-ui-dashboard.md#machine-page-and-drawer).

## With kubectl

Save this as `first-vm.yaml` and replace the digest and the key:

```yaml
apiVersion: kairon.zyvor.dev/v1
kind: Machine
metadata:
  name: first-vm
  namespace: default
spec:
  image:
    source:
      oci: quay.io/containerdisks/ubuntu:24.04
    digest: "sha256:0000000000000000000000000000000000000000000000000000000000000000"
  resources:
    cpu: "1"
    memory: 1Gi
  runtime:
    backend: qemu
  cloudInit:
    sshAuthorizedKeys:
      - ssh-ed25519 AAAA... you@example
  powerState: Running
```

```bash
kaironctl preflight first-vm.yaml     # offline schema and rule check
kubectl apply -f first-vm.yaml
kaironctl wait first-vm --for phase=Running --timeout 10m
kaironctl describe machine first-vm
```

The first start downloads the image, so it can take several minutes. A create that takes longer than the
node waits for FluxVM shows `Starting` with reason `Creating`, not `Error`; leave it. This needs a FluxVM that
finishes a create after the client disconnects, otherwise the create is rolled back and retried.

## What you should know about this Machine

- It has no `spec.volumes`, so its disk lives only on the node it runs on. **Stop** and **Halt** both keep it;
  deleting the Machine removes it. `spec.image.onStop: Discard` makes Stop throw it away. See
  [the disk across Stop](guides/machine-halt.md#the-disk-across-stop).
- The default `user` network blocks guest outbound traffic with a current FluxVM until the Machine has an
  [egress policy](guides/machine-egress.md).
- The cloud-init user is `cloud` unless you set `spec.cloudInit.user`.

## If it does not start

```bash
kaironctl diagnose machine first-vm
kaironctl events -n default --warnings
```

A failed create can be fixed from the dashboard with **Delete and recreate…**. See
[troubleshooting](troubleshooting.md#a-machine-that-could-not-be-created).

## Delete it

```bash
kaironctl delete machine first-vm
kaironctl wait first-vm --for delete
```

## Next

- [Everyday operations](operations.md)
- [Machine lifecycle tutorial](tutorials/machine-lifecycle.md)
- [Image import](guides/machine-image-import.md): HTTP URLs, uploads, OVA and VMDK

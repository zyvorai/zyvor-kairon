# Custom Krew index

This directory is the Krew custom-index layout for this repository:

```bash
kubectl krew index add kairon https://github.com/zyvorai/zyvor-kairon.git
kubectl krew install kairon/kairon
```

`kairon.yaml` carries the checksums of one release's archives (currently
`v0.10.11`). It is never committed with placeholders: Krew requires `sha256` to
be a 64-character hex digest. After each GitHub Release, copy the filled release
asset into this directory and merge that commit to the default branch:

```bash
./scripts/krew-index-sync.sh vX.Y.Z
```

You can also install from a release asset or a local package; see
[docs/CLI.md](../docs/CLI.md#install-via-krew).

`kubectl krew install kairon` (no prefix) talks to the public default index
and needs a separate PR to [kubernetes-sigs/krew-index](https://github.com/kubernetes-sigs/krew-index).
See [docs/RELEASING.md](../docs/RELEASING.md#public-krew-index).

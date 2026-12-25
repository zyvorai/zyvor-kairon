# Install the whole stack

Install in this order. Netra and Kavach do not depend on the others.

| Step | Product | Where | Needs |
|---|---|---|---|
| 1 | [FluxVM](https://github.com/zyvorai/zyvor-fluxvm) | every VM host | Linux x86_64 with `/dev/kvm` |
| 2 | [Kairon](https://github.com/zyvorai/zyvor-kairon) | Kubernetes | FluxVM on the VM hosts |
| 3 | [Veyron](https://github.com/zyvorai/veyron) (optional console) | Kubernetes | FluxVM and Kairon; about 12 GB of RAM plus swap to build |
| 4 | [Netra](https://github.com/zyvorai/zyvor-netra) | Kubernetes | a cluster |
| 5 | [Kavach](https://github.com/zyvorai/zyvor-kavach) | Kubernetes | a cluster, Docker or Podman |

On AWS, Google Cloud or Azure, read [cloud-deployment.md](cloud-deployment.md) first (KVM node pools, FluxVM on the node, metadata guard; not yet run on a cloud).
You provide the Kubernetes cluster (k3s works) and, for Kavach and Veyron builds, access to it from where you build.
Each product's README has the details, options and uninstall steps. This page is the shortest path through them.

> **Licence: an Order comes first.** The [Zyvor Production Licence v2.0](https://github.com/zyvorai/zyvor-kairon/blob/main/LICENSE) requires, subject to its terms (section 2),
> a paid Order before the first local copy, build, installation, execution, modification or deployment of Kairon or FluxVM,
> evaluation included. Under the [Free Use Addendum](https://github.com/zyvorai/zyvor-kairon/blob/main/FREE-USE-ADDENDUM.md), evaluation is free for 60 days on any number of nodes (no production use), and use on up to 3 nodes for your own internal operations, production included, is free; beyond that a paid Order is needed.
> Check the licence of each other product in its repository.

## All dependencies in one step

On Debian or Ubuntu, in an empty directory:

```bash
sudo apt-get update && sudo apt-get install -y git
for r in zyvor-fluxvm zyvor-kairon veyron zyvor-netra zyvor-kavach; do
  git clone "https://github.com/zyvorai/$r.git" && "./$r/scripts/install-deps.sh" || break
done
git clone https://github.com/zyvorai/zyvor-guestkit.git guestkit   # FluxVM and Veyron build against it
. "$HOME/.cargo/env"
export KUBECONFIG=${KUBECONFIG:-$HOME/.kube/config}                # k3s as root: /etc/rancher/k3s/k3s.yaml
```

## 1. FluxVM (on each VM host)

```bash
git -C guestkit checkout "$(cat zyvor-fluxvm/packaging/guestkit.ref)"
cd zyvor-fluxvm
sudo ./scripts/bootstrap-host.sh vmbr0
cargo build --release
./scripts/build-ebpf.sh
sudo install -m 0755 target/release/fluxctl target/release/fluxvm-hypervisor /usr/local/bin/
sudo mkdir -p /usr/lib/fluxvm/bpf && sudo cp dist/bpf/*.o /usr/lib/fluxvm/bpf/
sudo test -f /etc/fluxvm.toml || sudo install -m 0644 config.example.toml /etc/fluxvm.toml
sudo install -m 0644 packaging/systemd/fluxvm.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now fluxvm
curl -i http://127.0.0.1:7788/readyz          # 200 when ready
sudo install -d -o 65532 -g 65532 /var/lib/kairon-node/image-cache
# for the browser console: let kairon-node (UID 65532) reach each VM's console socket
sudo setfacl -m u:65532:rwx /var/lib/fluxvm/instances && sudo setfacl -d -m u:65532:rwx /var/lib/fluxvm/instances
sudo install -d /etc/systemd/system/fluxvm.service.d
printf '[Service]\nUMask=0002\n' | sudo tee /etc/systemd/system/fluxvm.service.d/console-acl.conf
sudo systemctl daemon-reload && sudo systemctl restart fluxvm
cd ..
```

## 2. Kairon

Label every VM host, then install the published chart with the dashboard on and a random password:

```bash
kubectl label node <vm-host> kairon.zyvor.dev/capable=true
helm upgrade --install kairon oci://ghcr.io/zyvorai/charts/kairon --version 0.11.0 \
  -n kairon-system --create-namespace \
  --set node.imageCacheDir=/var/lib/kairon-node/image-cache \
  --set ui.enabled=true --set ui.auth.wellKnownDefault=false \
  --set console.enabled=true --set console.vmSocketDir=/var/lib/fluxvm/instances
```

The dashboard password is random from chart `0.10.11`; `ui.auth.wellKnownDefault=false` only matters for older charts.
The [Kairon README](https://github.com/zyvorai/zyvor-kairon/blob/main/README.md) and [Install](../getting-started.md) cover the CLI, the self-test and the production profile.

## 3. Veyron (optional)

```bash
git -C guestkit fetch origin && git -C guestkit checkout "$(awk '/GUESTKIT_REF:/{print $2}' veyron/.github/workflows/ci.yml)"
cd veyron && ./scripts/deploy-remote.sh <node-host> <ssh-user>   # builds on the node; allow about an hour
cd ..
```

With `console.enabled=true` above, `deploy-remote.sh` links Veyron to Kairon's console relay on its own, so consoles, guest exec and logs work. Without it the Console button fails; details: [Veyron getting started](https://github.com/zyvorai/veyron/blob/main/docs/getting-started.md#2-deploy-veyron).

## 4. Netra

```bash
helm upgrade --install netra ./zyvor-netra/helm/netra -n netra-system --create-namespace
```

## 5. Kavach

On a k3s node with Docker:

```bash
cd zyvor-kavach
docker build -t kavach:local .
docker save kavach:local | sudo k3s ctr -n k8s.io images import -
helm upgrade --install kavach ./helm/kavach -n kavach-system --create-namespace \
  --set image.repository=docker.io/library/kavach --set image.tag=local \
  --set agent.enabled=false --wait
cd ..
```

## Sign in

Each dashboard signs in as `admin`. Read each password with:

| Product | Command | Where it listens by default |
|---|---|---|
| Kairon | `kubectl -n kairon-system get secret kairon-ui-session -o jsonpath='{.data.defaultAdminPassword}' \| base64 -d; echo` | `kubectl -n kairon-system port-forward svc/kairon-ui 18082:18082` |
| Veyron | `kubectl -n veyron-system get secret veyron-api-key -o jsonpath='{.data.admin-password}' \| base64 -d; echo` | `https://<node-ip>:30151/console` |
| Netra | `kubectl -n netra-system get secret netra-auth -o jsonpath='{.data.api-key}' \| base64 -d; echo` | `kubectl -n netra-system port-forward svc/netra 30870:30870` |
| Kavach | `kubectl -n kavach-system get secret kavach-auth -o jsonpath='{.data.token}' \| base64 -d; echo` | `https://<node-ip>:30899/` |

NodePort services are reachable by anyone who can reach the node. Firewall them on a public host.

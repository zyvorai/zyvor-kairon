# Design: the Cluster API infrastructure provider

**Status: built, experimental.** It lives in `cluster-api/`; see the
[Cluster API guide](guides/cluster-api.md) for use and for what has and has not
been tested. This page records why it looks the way it does.

## Decisions

- **Same repository, separate Go module.** The earlier proposal was a separate
  repository. A nested module gives the same dependency isolation without one.
  It does not import Kairon's Go packages: it creates `Machine` objects as
  unstructured data, treating Kairon's API the way a cloud provider treats a
  cloud API.
- **One cluster.** Management cluster and Kairon cluster are the same, so a
  `KaironMachine` can own its `Machine` through `ownerReferences`. A finalizer
  still orders deletion. Kairon's core needed no change.
- **Translate cloud-init instead of adding a raw user-data field.** A raw field
  needs new support in FluxVM. Translation is strict: what cannot be carried is
  an error. The kubeadm commands are written to one script, because cloud-init
  runs `runcmd` as a single shell script while FluxVM runs each entry in its own
  shell.
- **Bootstrap data in a Secret.** `kairon-node` reads it through
  `spec.cloudInit.secretRef`, with a per-Secret Role rather than namespace or
  cluster Secret read, and checks the Secret's type and owner itself.
- **providerID from the kubelet.** There is no cloud controller manager, so the
  templates set `--provider-id` from the hostname.
- **The user supplies the control plane endpoint.** Kairon has no load balancer
  that could front a cluster before its nodes exist.
- **No admission webhooks.** CRD validation rules cover the schema, so the
  provider needs no serving certificate.

## Open

- Cluster key material reaches the node's disk in FluxVM's files, which need
  owner-only modes in FluxVM.
- `kairon-node` shares one ServiceAccount across nodes, so a grant to read a
  cloud-init Secret is a grant to every node.
- ClusterClass, MachinePool, scale from zero, `clusterctl move`, a release and
  published images, and Cluster API's e2e conformance suite.

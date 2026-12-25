#!/usr/bin/env python3
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

from pathlib import Path
import re
import sys
import yaml

root = Path(__file__).resolve().parents[1]
errors = []

def fail(msg):
    errors.append(msg)

required = [
    "go.mod", "LICENSE", "README.md", "VERSION", "RELEASE_NOTES.md",
    "deploy/crd.yaml", "deploy/rbac.yaml", "deploy/controller.yaml", "deploy/node.yaml", "deploy/ui.yaml",
    "charts/kairon/Chart.yaml", "charts/kairon/values.yaml", "charts/kairon/values-production.yaml", ".github/workflows/ci.yml", ".github/workflows/ci-extra.yml",
]
for f in required:
    if not (root / f).exists():
        fail(f"missing {f}")

raw_yaml = [
    root / "deploy/crd.yaml", root / "deploy/rbac.yaml", root / "deploy/controller.yaml", root / "deploy/node.yaml", root / "deploy/ui.yaml",
] + sorted((root / "examples").glob("*.yaml")) + sorted((root / "charts/kairon/crds").glob("*.yaml"))
for f in raw_yaml:
    try:
        docs = list(yaml.safe_load_all(f.read_text()))
        if not docs or any(d is None for d in docs):
            fail(f"empty YAML document in {f.relative_to(root)}")
    except Exception as e:
        fail(f"invalid YAML {f.relative_to(root)}: {e}")

try:
    crds = list(yaml.safe_load_all((root / "deploy/crd.yaml").read_text()))
    names = {d["metadata"]["name"] for d in crds}
    expected = {
        "machines.kairon.zyvor.dev",
        "machinemigrations.kairon.zyvor.dev",
        "machinesnapshots.kairon.zyvor.dev",
        "machinenetworkpolicies.kairon.zyvor.dev",
        "networksecuritygroups.kairon.zyvor.dev",
        "machinedisruptionbudgets.kairon.zyvor.dev",
        "machinequotas.kairon.zyvor.dev",
        "machinesnapshotrestores.kairon.zyvor.dev",
        "machineexports.kairon.zyvor.dev",
        "machinesets.kairon.zyvor.dev",
        "machinepools.kairon.zyvor.dev",
        "machineclaims.kairon.zyvor.dev",
        "machineinstancetypes.kairon.zyvor.dev",
        "machineclusterinstancetypes.kairon.zyvor.dev",
        "machinepreferences.kairon.zyvor.dev",
        "machineclusterpreferences.kairon.zyvor.dev",
        "machineimages.kairon.zyvor.dev",
        "migrationpolicies.kairon.zyvor.dev",
        "machinesnapshotschedules.kairon.zyvor.dev",
        "machinebackups.kairon.zyvor.dev",
        "machinebackuprestores.kairon.zyvor.dev",
        "machinebackuppolicies.kairon.zyvor.dev",
        "machineprotectionplans.kairon.zyvor.dev",
        "machineacceleratorprofiles.kairon.zyvor.dev",
        "macnetworks.kairon.zyvor.dev",
        "nodetopologies.kairon.zyvor.dev",
        "virtualnetworks.kairon.zyvor.dev",
        "agentsessions.kairon.zyvor.dev",
    }
    fleet_resources = {"machinehaprofiles", "nodefencerequests", "machineactionapprovals", "machinebalancepolicies", "machineautoscalers", "machinerecoveryplans", "machinebackupgroups", "machineimportplans", "machinetemplateversions", "machinetemplateclaims", "machinevirtualnetworks", "machinenetworkclaims", "machineusageledgers"}
    expected |= {r + ".fleet.kairon.zyvor.dev" for r in fleet_resources}
    if names != expected:
        fail(f"unexpected CRD set: {sorted(names)}")
    # MachineInstanceType is pure reference/config data (a named
    # cpu/memory shape a Machine looks up, nothing kairon-controller
    # itself ever observes or reports back) -- no status subresource, the
    # same real-world precedent a StorageClass/PriorityClass already sets
    # among Kubernetes' own built-in CRD-shaped resources.
    no_status = {"machineinstancetypes.kairon.zyvor.dev", "machineclusterinstancetypes.kairon.zyvor.dev", "machinepreferences.kairon.zyvor.dev", "machineclusterpreferences.kairon.zyvor.dev", "machineimages.kairon.zyvor.dev"}
    for d in crds:
        if d["metadata"]["name"] in {r + ".fleet.kairon.zyvor.dev" for r in fleet_resources}:
            versions = d["spec"]["versions"]
            if d["spec"]["group"] != "fleet.kairon.zyvor.dev" or len(versions) != 1 or versions[0]["name"] != "v1alpha1" or not versions[0].get("storage") or not versions[0].get("served") or "status" not in versions[0].get("subresources", {}):
                fail(f"invalid fleet CRD group/version/status for {d['metadata']['name']}")
            continue
        if d["spec"]["group"] != "kairon.zyvor.dev":
            fail(f"unexpected group for {d['metadata']['name']}")
        versions = {v["name"]: v for v in d["spec"]["versions"]}
        v = d["spec"]["versions"][0]
        if v["name"] != "v1" or not v.get("storage"):
            fail(f"{d['metadata']['name']} must store v1 (first version)")
        elif any(n not in versions or not versions[n].get("served") or versions[n].get("storage") for n in ("v1beta1", "v1alpha1")):
            fail(f"{d['metadata']['name']} must still serve v1beta1 and v1alpha1 (not as storage)")
        elif any(versions[n].get("schema") != v.get("schema") for n in ("v1beta1", "v1alpha1")):
            fail(f"{d['metadata']['name']} v1beta1/v1alpha1 and v1 schemas must match (conversion: None)")
        elif d["metadata"]["name"] not in no_status and "status" not in v.get("subresources", {}):
            fail(f"{d['metadata']['name']} must expose v1 + status")
    # MachineSet's scale subresource is what `kubectl scale`, HPA and KEDA
    # drive (docs/guides/machineset-autoscaling.md); status.selector is
    # populated by internal/controller/machineset.go.
    machineset = next(d for d in crds if d["metadata"]["name"] == "machinesets.kairon.zyvor.dev")
    want_scale = {"specReplicasPath": ".spec.replicas", "statusReplicasPath": ".status.replicas", "labelSelectorPath": ".status.selector"}
    for ver in machineset["spec"]["versions"]:
        if ver.get("subresources", {}).get("scale") != want_scale:
            fail(f"MachineSet {ver['name']} must expose the scale subresource {want_scale}")
    ms_status = machineset["spec"]["versions"][0]["schema"]["openAPIV3Schema"]["properties"]["status"]["properties"]
    if "selector" not in ms_status:
        fail("MachineSet.status.selector missing (scale subresource labelSelectorPath)")
    # spec.paused (internal/controller/machineset.go): visible in
    # `kubectl get machinesets` on every served version, and status.paused/
    # status.conditions declared so structural pruning doesn't drop them.
    for ver in machineset["spec"]["versions"]:
        if not any(c.get("name") == "Paused" and c.get("jsonPath") == ".spec.paused" for c in ver.get("additionalPrinterColumns", [])):
            fail(f"MachineSet {ver['name']} must have a Paused printer column on .spec.paused")
    ms_props = machineset["spec"]["versions"][0]["schema"]["openAPIV3Schema"]["properties"]
    if "paused" not in ms_props["spec"]["properties"] or not {"paused", "conditions", "observedGeneration"} <= set(ms_props["status"]["properties"]):
        fail("MachineSet spec.paused and status.paused/conditions/observedGeneration must be in the CRD schema")
    # observedGeneration is written by reconcileMachineSet on every
    # successful status patch (docs/guides/machine-sets.md). Without this
    # field in the CRD schema, the API server prunes the value.
    for ver in machineset["spec"]["versions"]:
        props = ver["schema"]["openAPIV3Schema"]["properties"]["status"]["properties"]
        if "observedGeneration" not in props:
            fail(f"MachineSet {ver['name']} status.observedGeneration missing")
    # spec.powerState: Hibernated (docs/guides/machine-hibernate.md): the
    # Hibernated condition is visible in `kubectl get machines` on every
    # served version, and Hibernated stays in the powerState enum.
    machine = next(d for d in crds if d["metadata"]["name"] == "machines.kairon.zyvor.dev")
    hib_path = '.status.conditions[?(@.type=="Hibernated")].status'
    for ver in machine["spec"]["versions"]:
        if not any(c.get("name") == "Hibernated" and c.get("jsonPath") == hib_path for c in ver.get("additionalPrinterColumns", [])):
            fail(f"Machine {ver['name']} must have a Hibernated printer column on {hib_path}")
    if "Hibernated" not in machine["spec"]["versions"][0]["schema"]["openAPIV3Schema"]["properties"]["spec"]["properties"]["powerState"].get("enum", []):
        fail("Machine spec.powerState enum must include Hibernated")
    migration = next(d for d in crds if d["metadata"]["name"] == "machinemigrations.kairon.zyvor.dev")
    props = migration["spec"]["versions"][0]["schema"]["openAPIV3Schema"]["properties"]
    if "destination" in props["spec"]["properties"]:
        fail("MachineMigration.spec.destination must not exist in v0.3")
    migration_status = props["status"]["properties"]
    for field in ["sessionID", "transferID", "transferPhase", "backend"]:
        if field not in migration_status:
            fail(f"MachineMigration.status missing {field}")
except Exception as e:
    fail(f"CRD semantic check failed: {e}")

chart_crds = {
    d["metadata"]["name"]: d
    for p in sorted((root / "charts/kairon/crds").glob("*.yaml"))
    for d in yaml.safe_load_all(p.read_text())
}
bundle_crds = {d["metadata"]["name"]: d for d in yaml.safe_load_all((root / "deploy/crd.yaml").read_text())}
if chart_crds != bundle_crds:
    drift = sorted(n for n in chart_crds.keys() | bundle_crds.keys() if chart_crds.get(n) != bundle_crds.get(n))
    fail(f"deploy/crd.yaml differs from charts/kairon/crds ({', '.join(drift)}); run `make crds`")

# VERSION is the single source of truth for the release; the chart must agree with it.
release_version = (root / "VERSION").read_text().strip()
if not re.fullmatch(r"v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?", release_version):
    fail(f"VERSION must look like vMAJOR.MINOR.PATCH[-pre], got {release_version!r}")
chart_version = release_version[1:]

try:
    chart = yaml.safe_load((root / "charts/kairon/Chart.yaml").read_text())
    if chart.get("version") != chart_version or chart.get("appVersion") != chart_version:
        fail(f"Helm chart version/appVersion must be {chart_version} (VERSION is {release_version})")
except Exception as e:
    fail(f"Chart semantic check failed: {e}")

# MCP Registry metadata: server.json must track the release version and the
# image that carries the ownership label (Dockerfile `mcp` target).
try:
    import json
    server = json.loads((root / "server.json").read_text())
    ver = (root / "VERSION").read_text().strip()
    if server.get("version") != ver.lstrip("v"):
        fail(f"server.json version {server.get('version')!r} must equal VERSION without the leading v")
    ident = server["packages"][0]["identifier"]
    if ident != f"ghcr.io/zyvorai/kairon-mcp:{ver}":
        fail(f"server.json package identifier {ident!r} must be ghcr.io/zyvorai/kairon-mcp:{ver}")
    if len(server.get("description", "")) > 100:
        fail("server.json description exceeds the registry limit of 100 characters")
    label = None
    for line in (root / "Dockerfile").read_text().splitlines():
        if line.startswith("LABEL io.modelcontextprotocol.server.name="):
            label = line.split("=", 1)[1].strip('"')
    if label != server.get("name"):
        fail(f"Dockerfile mcp label {label!r} != server.json name {server.get('name')!r}")
    names = {e["name"] for e in server["packages"][0].get("environmentVariables", [])}
    if "KAIRON_MCP_ALLOW_WRITE" in names or any("allow-write" in a for a in server["packages"][0].get("runtimeArguments", []) + server["packages"][0].get("packageArguments", [])):
        fail("server.json must not enable writes by default")
    if "--allow-write" in next((l for l in (root / "Dockerfile").read_text().splitlines() if l.startswith("ENTRYPOINT") and "kaironctl" in l), ""):
        fail("the mcp image ENTRYPOINT must not carry --allow-write")
except Exception as e:
    fail(f"server.json check failed: {e}")

# README is a landing page; detail lives in the docs it links to.
readme_docs = ["README.md", "ARCHITECTURE.md", "docs/README.md", "docs/WHAT_SHIPS.md", "docs/STATUS.md"]
readme = "\n".join((root / p).read_text() for p in readme_docs)
for needle in [
    "pod per VM", "no libvirt", "FluxVM", "Zyvor Production Licence v2.0", "Production gaps",
    "MachineMigration", "MachineSnapshot", "adopt-only", "ResourceClaim", "vfio_devices",
    "MachineNetworkPolicy", "Network Fabric", "kaironctl install", "Cilium",
]:
    if needle not in readme:
        fail(f"README and linked docs ({', '.join(readme_docs)}) missing {needle!r}")

machine_crd = next(d for d in crds if d["metadata"]["name"] == "machines.kairon.zyvor.dev")
net_props = machine_crd["spec"]["versions"][0]["schema"]["openAPIV3Schema"]["properties"]["spec"]["properties"]["network"]["properties"]
for field in ("dataplaneMode", "ciliumAttach"):
    if field not in net_props:
        fail(f"Machine.spec.network missing {field}")
mnp = next(d for d in crds if d["metadata"]["name"] == "machinenetworkpolicies.kairon.zyvor.dev")
mnp_spec = mnp["spec"]["versions"][0]["schema"]["openAPIV3Schema"]["properties"]["spec"]["properties"]
if "cilium" not in mnp_spec:
    fail("MachineNetworkPolicy.spec missing cilium")

for path, needles in {
    "docs/CLI.md": ["kaironctl network status", "embedded Helm"],
    "docs/network-fabric.md": ["CiliumExternalWorkload", "cilium.sync"],
    "docs/DEPENDENCIES.md": ["raw REST", "helm.sh/helm/v3"],
    "docs/getting-started.md": ["network.ciliumAttach.enabled"],
}.items():
    text = (root / path).read_text()
    for needle in needles:
        if needle not in text:
            fail(f"{path} missing {needle!r}")

# Shared node capacity (docs/guides/node-capacity.md): Kairon reads Pods,
# kube-scheduler sees Machines through placeholders.
try:
    rbac = list(yaml.safe_load_all((root / "deploy/rbac.yaml").read_text()))
    roles = {(d["kind"], d["metadata"]["name"]): d for d in rbac}
    def pod_verbs(kind, name):
        return {v for r in roles[(kind, name)]["rules"] if "pods" in r.get("resources", []) for v in r["verbs"]}
    if pod_verbs("ClusterRole", "kairon-controller") != {"list"}:
        fail("ClusterRole kairon-controller must grant exactly list on pods")
    if "list" not in pod_verbs("ClusterRole", "kairon-ui"):
        fail("ClusterRole kairon-ui must grant list on pods (node capacity)")
    if pod_verbs("Role", "kairon-controller-capacity") != {"list", "create", "delete"}:
        fail("Role kairon-controller-capacity must grant exactly list, create, delete on pods")
    ctl = {(d["kind"], d["metadata"]["name"]): d for d in yaml.safe_load_all((root / "deploy/controller.yaml").read_text())}
    if ("ConfigMap", "kairon-reservations") not in ctl:
        fail("deploy/controller.yaml missing the kairon-reservations owner ConfigMap")
    priority = ctl[("PriorityClass", "kairon-machine-reservation")]
    if priority["value"] >= 2000000000 or priority["preemptionPolicy"] != "Never":
        fail("kairon-machine-reservation must stay below kubelet's critical priority and never preempt")
    chart_template = (root / "charts/kairon/templates/capacity-reservation.yaml").read_text()
    if f"value: {priority['value']}\n" not in chart_template:
        fail("chart and deploy/controller.yaml disagree on the reservation PriorityClass value")
except KeyError as e:
    fail(f"capacity reservation manifests incomplete: missing {e}")

for f in [
    "docs/network-fabric.md",
    "docs/tutorials/network-fabric.md",
    "docs/guides/machine-network.md",
    "docs/guides/network-policy.md",
    "examples/network-fabric-machine.yaml",
]:
    if not (root / f).exists():
        fail(f"missing {f}")

if errors:
    print("VALIDATION FAILED")
    for e in errors:
        print(" -", e)
    sys.exit(1)
print("validation: OK")

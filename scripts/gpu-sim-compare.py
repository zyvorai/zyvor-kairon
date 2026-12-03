#!/usr/bin/env python3
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
"""gpu-sim-compare.py -- SIMULATED comparison of Kairon GPU placement with Zyvor Janus.

Runs the scenarios in internal/gpusim/testdata through Kairon's scheduler (via
the Go test) and through the Zyvor Janus simulator, checks Janus's placements
against the same hardware invariants, and reports where the two start a job at
a different step. Expected differences carry janusStart and janusWhy in the
scenario file; any other difference, or a Janus invariant violation, fails.

No GPU is involved. The output is not hardware evidence and does not belong in
docs/COMPATIBILITY.md. See docs/gpu-simulation.md.

Usage: gpu-sim-compare.py --janus=DIR [--janus-bin=PATH]
  --janus      a Janus checkout (for its MIG profile table)
  --janus-bin  the zyvor-janus binary (default DIR/target/release/zyvor-janus,
               built with: cargo build --release -p zyvor-janus-cli)
"""

from __future__ import annotations

import argparse
import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
DATA = ROOT / "internal" / "gpusim" / "testdata"
STEP = 1000  # Janus seconds per scenario step
GAP = 100  # a job ends this long before the step it releases at
FOREVER = 10_000_000
HORIZON = 1000  # Janus starts later than this many steps count as never


def kairon_results(tmp: Path) -> dict:
    out = tmp / "kairon.json"
    subprocess.run(
        ["go", "test", "-count=1", "-run", "^TestSimulatedScenarios$", "./internal/gpusim"],
        cwd=ROOT,
        env={**os.environ, "KAIRON_GPUSIM_OUT": str(out)},
        check=True,
    )
    return json.loads(out.read_text())


def run_janus(sc: dict, catalog: dict, janus: Path, binary: Path, tmp: Path) -> dict:
    """Return job name -> {start, gpus} for one scenario. JSON is valid YAML."""
    work = tmp / sc["name"]
    (work / "hardware").mkdir(parents=True)
    (work / "mig").mkdir()
    gpus_all = [g for n in sc["nodes"] for g in n["gpus"]]
    for profile in {g["profile"] for g in gpus_all}:
        mig = any(g.get("mig") for g in gpus_all if g["profile"] == profile)
        hardware = {"name": profile, "memory_gb": catalog["gpus"][profile]["memoryGiB"], "mig": mig}
        (work / "hardware" / f"{profile.lower()}.yaml").write_text(json.dumps(hardware))
        if mig:
            shutil.copy(janus / "configs" / "mig" / f"{profile.lower()}.yaml", work / "mig")

    nodes = []
    for n in sc["nodes"]:
        roots = sorted({g["root"] for g in n["gpus"]})
        # Janus has no GPU health, so Unhealthy GPUs are left out of its
        # cluster. That makes it agree by construction, not independently.
        gpus = [
            {"id": f"{n['name']}/{g['id']}", "profile": g["profile"], "nvlink_group": roots.index(g["root"])}
            for g in n["gpus"]
            if g.get("health") != "Unhealthy"
        ]
        nodes.append({"id": n["name"], "gpus": gpus})

    jobs = []
    for j in sc["jobs"]:
        runtime = j["for"] * STEP - GAP if j.get("for") else FOREVER
        job = {
            "id": j["name"], "name": j["name"], "arrival_time": j["at"] * STEP, "runtime": runtime,
            "gpu_count": j["count"], "gpu_memory_gb": 0, "gpu_type": j["profile"], "priority": 1,
        }
        if j.get("mig"):
            job.update(gpu_count=1, mig_profile=j["mig"], mig_count=j["count"])
        else:
            # A Machine lives on one node: a one-node gang.
            job.update(gang_enabled=True, gang_size_nodes=1)
        jobs.append(job)

    (work / "workload.yaml").write_text(json.dumps({"jobs": jobs}))
    config = {
        "cluster": {"nodes": nodes},
        "scheduler": {"type": "fifo"},
        "workload": {"path": "workload.yaml"},
        "hardware_profiles_dir": "hardware",
        "mig_profiles_dir": "mig",
    }
    (work / "cluster.yaml").write_text(json.dumps(config))
    proc = subprocess.run(
        [str(binary), "run", "--config", "cluster.yaml", "--jobs-output", "jobs.json", "--output", "metrics.json"],
        cwd=work,
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        raise RuntimeError(f"janus failed on {sc['name']}: {proc.stderr.strip()}")
    out = {}
    for j in json.loads((work / "jobs.json").read_text())["jobs"]:
        start = -1
        if j["start_time"] is not None and j["start_time"] < HORIZON * STEP:
            # Nearest step: starts drift by a few percent of a step from
            # chained GAPs, topology inflation and MIG repartition delay.
            start = round(j["start_time"] / STEP)
        out[j["job_id"]] = {
            "start": start,
            "gpus": j["assigned_gpus"] if start >= 0 else [],
            "from": j["start_time"],
            "to": j["finish_time"],
        }
    return out


def violations(sc: dict, catalog: dict, placed: dict) -> list[str]:
    """Hardware invariants over Janus's placements."""
    bad = []
    jobs = {j["name"]: j for j in sc["jobs"]}
    gpus = {f"{n['name']}/{g['id']}": g for n in sc["nodes"] for g in n["gpus"]}
    held: dict[str, list] = {}
    for name, p in placed.items():
        if p["start"] < 0:
            continue
        job, ids = jobs[name], p["gpus"]
        if len(ids) != job["count"] or len(set(ids)) != len(ids):
            bad.append(f"{name}: asked for {job['count']}, got {ids}")
        # A MIG slice id is "<gpu id>-mig-<n>".
        parents = [i.split("-mig-")[0] for i in ids]
        if len({p_.split("/")[0] for p_ in parents}) > 1:
            bad.append(f"{name}: spans nodes {ids}")
        for i, parent in zip(ids, parents):
            gpu = gpus[parent]
            if gpu["profile"] != job["profile"]:
                bad.append(f"{name}: asked for {job['profile']}, got {parent}")
            if gpu.get("health") == "Unhealthy":
                bad.append(f"{name}: got Unhealthy {parent}")
            held.setdefault(i, []).append((p["from"], p["to"], name))
    for resource, spans in held.items():
        spans.sort()
        for (_, end, a), (start, _, b) in zip(spans, spans[1:]):
            if start < end:
                bad.append(f"{resource}: held by {a} and {b} at once")
    # MIG capacity per GPU at every start.
    for at in [p["from"] for p in placed.values() if p["start"] >= 0]:
        used: dict[str, list[int]] = {}
        for name, p in placed.items():
            job = jobs[name]
            if p["start"] < 0 or not job.get("mig") or not p["from"] <= at < p["to"]:
                continue
            table = catalog["mig"][job["profile"]]
            prof = next(m for m in table["profiles"] if m["name"] == job["mig"])
            for i in p["gpus"]:
                u = used.setdefault(i.split("-mig-")[0], [0, 0])
                u[0] += prof["slices"]
                u[1] += prof["memoryGiB"]
        for parent, (slices, gib) in used.items():
            profile = gpus[parent]["profile"]
            if slices > catalog["mig"][profile]["slices"] or gib > catalog["gpus"][profile]["memoryGiB"]:
                bad.append(f"{parent}: {slices} slices, {gib}GiB in use at t={at}")
    return bad


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--janus", required=True, type=Path)
    ap.add_argument("--janus-bin", type=Path)
    args = ap.parse_args()
    janus = args.janus.resolve()
    binary = (args.janus_bin or janus / "target" / "release" / "zyvor-janus").resolve()
    if not binary.is_file():
        print(f"no Janus binary at {binary}", file=sys.stderr)
        return 2

    catalog = json.loads((DATA / "profiles.json").read_text())
    scenarios = json.loads((DATA / "scenarios.json").read_text())["scenarios"]
    failures = 0
    with tempfile.TemporaryDirectory() as d:
        tmp = Path(d)
        kairon = kairon_results(tmp)
        print("SIMULATED comparison (no GPU hardware)")
        for sc in scenarios:
            if not sc.get("janus"):
                print(f"skip  {sc['name']}: uses something Janus does not model")
                continue
            placed = run_janus(sc, catalog, janus, binary, tmp)
            notes = []
            bad = violations(sc, catalog, placed)
            for j in sc["jobs"]:
                k, got = kairon[sc["name"]][j["name"]]["start"], placed[j["name"]]["start"]
                want = j.get("janusStart", k)
                if got != want:
                    bad.append(f"{j['name']}: Janus start {got}, expected {want} (Kairon {k})")
                elif got != k:
                    notes.append(f"{j['name']}: Kairon {k}, Janus {got} -- {j['janusWhy']}")
            failures += bool(bad)
            verdict = "FAIL" if bad else "differ" if notes else "agree"
            print(f"{verdict:<5} {sc['name']}")
            for line in bad + notes:
                print(f"        {line}")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())

#!/usr/bin/env python3
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
"""Pure-logic helpers for scripts/lab-telecom-upgrade.sh (no cluster access).

  history                 stdin: `kaironctl history -o json`
                          prints "CUR_REV CUR_CHART PREV_REV PREV_CHART"
                          (PREV_* are "-" when there is no earlier revision)
  chart-is VERSION        stdin: a chart name like kairon-0.10.7; exit 0 when
                          it is that version (a leading "v" is ignored)
  rollout                 stdin: a Deployment or DaemonSet; exit 0 when the
                          rollout is complete, 1 otherwise; prints a summary
  outage LOG              LOG lines "EPOCH_MS HTTP_CODE" (000 = no answer);
                          prints probe count, failures and the gap between the
                          first failed and the first later successful probe
  loss LOG                LOG lines "EPOCH_MS NAME OK" (OK is 1 or 0); prints
                          "NAME sent lost longest_run_lost" per name
  phases LOG              LOG lines "EPOCH_MS NAME PHASE"; prints
                          "samples not_running api_errors"
"""
import json
import sys


def history(raw):
    rows = json.loads(raw)
    if not isinstance(rows, list) or not rows:
        return "- - - -"
    rows = sorted(rows, key=lambda r: r["revision"])
    deployed = [r for r in rows if (r.get("status") or "").lower() == "deployed"]
    cur = deployed[-1] if deployed else rows[-1]
    earlier = [r for r in rows if r["revision"] < cur["revision"]]
    prev = earlier[-1] if earlier else None
    f = lambda r, k: (r.get(k) or "-") if r else "-"
    return "%s %s %s %s" % (cur["revision"], f(cur, "chart"), prev["revision"] if prev else "-", f(prev, "chart"))


def chart_is(chart, version):
    version = version.lstrip("v")
    return chart.strip().endswith("-" + version)


def rollout(raw):
    o = json.loads(raw)
    st, spec, kind = o.get("status") or {}, o.get("spec") or {}, o.get("kind")
    gen_ok = st.get("observedGeneration", 0) >= (o.get("metadata") or {}).get("generation", 0)
    if kind == "DaemonSet":
        want = st.get("desiredNumberScheduled", 0)
        done = (gen_ok and want > 0 and st.get("updatedNumberScheduled", 0) == want
                and st.get("numberAvailable", 0) == want and st.get("numberUnavailable", 0) == 0)
        return done, "%d/%d updated, %d available" % (st.get("updatedNumberScheduled", 0), want, st.get("numberAvailable", 0))
    want = spec.get("replicas", 1)
    done = (gen_ok and st.get("replicas", 0) == want and st.get("updatedReplicas", 0) == want
            and st.get("availableReplicas", 0) == want)
    return done, "%d/%d updated, %d available, %d total" % (
        st.get("updatedReplicas", 0), want, st.get("availableReplicas", 0), st.get("replicas", 0))


def read_rows(path, n):
    out = []
    try:
        with open(path) as fh:
            for line in fh:
                p = line.split()
                if len(p) >= n:
                    out.append(p)
    except OSError:
        pass
    return out


def outage(path):
    rows = [(int(p[0]), p[1]) for p in read_rows(path, 2)]
    if not rows:
        return "no probes recorded"
    ok = lambda c: c.startswith("2")
    failed = [r for r in rows if not ok(r[1])]
    head = "%d probes, %d failed" % (len(rows), len(failed))
    if not failed:
        return head + ", no failed probe: unavailability under the probe interval"
    first = failed[0][0]
    later = [t for t, c in rows if t > first and ok(c)]
    if not later:
        return head + ", first failure with no later success (still down at the end of the window)"
    return head + ", first failed to first successful probe %.1fs" % ((later[0] - first) / 1000.0)


def loss(path):
    per = {}
    for p in read_rows(path, 3):
        per.setdefault(p[1], []).append(p[2] == "1")
    lines = []
    for name in sorted(per):
        seq, run, longest = per[name], 0, 0
        for okv in seq:
            run = 0 if okv else run + 1
            longest = max(longest, run)
        lines.append("%s %d %d %d" % (name, len(seq), seq.count(False), longest))
    return "\n".join(lines)


def phases(path):
    rows = read_rows(path, 3)
    err = sum(1 for p in rows if p[2] == "ERR")
    bad = sum(1 for p in rows if p[2] not in ("Running", "ERR"))
    return "%d %d %d" % (len(rows), bad, err)


def main(argv):
    cmd = argv[1] if len(argv) > 1 else ""
    if cmd == "history":
        print(history(sys.stdin.read()))
    elif cmd == "chart-is":
        sys.exit(0 if chart_is(sys.stdin.read(), argv[2]) else 1)
    elif cmd == "rollout":
        done, msg = rollout(sys.stdin.read())
        print(msg)
        sys.exit(0 if done else 1)
    elif cmd == "outage":
        print(outage(argv[2]))
    elif cmd == "loss":
        print(loss(argv[2]))
    elif cmd == "phases":
        print(phases(argv[2]))
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main(sys.argv)

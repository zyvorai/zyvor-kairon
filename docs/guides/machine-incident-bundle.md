# Machine incident bundles

`kaironctl diagnose machine NAME --deep` writes one tar.gz with what you need to
debug a Machine after the fact: its Kubernetes state, and from its node the
VMM's view (QMP), cgroup and pressure files, the serial console, the
dataplane, and optionally a packet capture and a guest memory dump.

```sh
export KAIRON_UI_URL=https://kairon-ui.example:27231 KAIRON_UI_TOKEN=...
kaironctl diagnose machine web                       # ranked causes only (JSON), no bundle
kaironctl diagnose machine web --deep --file web.tar.gz  # cluster + node bundle
kaironctl diagnose machine web --deep --pcap 10s --pcap-filter 'tcp port 443'
kaironctl diagnose machine db --deep --memory-dump   # also dump guest memory on the node
kaironctl diagnose memory-dump db 3f9c0a1b2c3d4e5f --file db.elf
```

## What is in the bundle

```text
manifest.json             kind KaironIncidentBundle, Machine, node, runtime id, what was skipped,
                          the node job (sections, sha256, memory dump path/size/sha256/pause)
README.txt                the layout, what was redacted, what was not collected
cluster/machine.json      the Machine as stored (redacted)
cluster/events.json       Events for the Machine
cluster/migrations.json   MachineMigrations of the Machine
cluster/diagnosis.json    the ranked causes ("kaironctl agent diagnose --no-ai")
cluster/node.json         the Node
cluster/nodetopology.json the NodeTopology
node/...                  FluxVM's bundle: manifest.json, vm/record.json, vm/metrics.json,
                          vm/pressure.json, vm/cgroup/*, logs/console.log, qmp/*.json,
                          network/{status,stats,flows,drops}.json, network/datapath.txt
                          (ip, tc, bpftool), network/capture.pcap, host/*.json
```

The node part is collected by FluxVM as an asynchronous job: kaironctl starts
it through kairon-ui, polls it, downloads the tar.gz, checks its sha256 against
the job and copies it under `node/`. A section FluxVM cannot read (no balloon
device, no eBPF dataplane) is listed in `node/manifest.json` with its error
instead of failing the bundle. A part kaironctl cannot get (no runtime yet,
`KAIRON_UI_URL` unset, node unreachable) is listed under `skipped` and in
`README.txt`; the cluster part is still written.

The node keeps the last 5 bundles per VM under FluxVM's `diagnostics_dir`
(default `<state_dir>/diagnostics`) and removes them when the VM is deleted.

## Memory dumps

`--memory-dump` has QEMU write the guest's memory as an ELF core
(`dump-guest-memory`). **The guest is paused while the dump is written** (about
1 s per GiB on local NVMe in the lab). The dump stays on the node, next to the
bundle; the manifest gives its path, size, sha256 and the pause, and kaironctl
prints the `kaironctl diagnose memory-dump` command that downloads it and checks
the sha256. Open it with `crash` or `gdb` and the guest's `vmlinux` debug
symbols.

FluxVM refuses a dump for non-QEMU runtimes, Machines that are not Running or
Paused, confidential VMs, guests larger than `diagnostics_max_memory_dump_mib`
(default 16384; 0 disables dumps) and when the directory lacks the guest's
memory plus 1 GiB of free space.

## Redaction

By default secrets are replaced with `redacted:sha256:<16 hex>` (the same value
gives the same fingerprint, so bundles can be compared):

- `cluster/`: values under credential-like keys and the Machine's
  `spec.cloudInit`, as in `kaironctl sysdump`.
- `node/`: JSON values under keys such as `password`, `token`, `secret`,
  `user_data`, `content` (cloud-init `write_files`); in every other JSON string
  and in text files, the value after `password=`, `token:`, `Bearer ` and
  similar is replaced with `[redacted]`.

Redaction is pattern-based. A secret the guest prints to its console without
such a key word is kept, and packet captures and memory dumps are never
redacted. Review a bundle before you share it. `--no-redact` keeps everything.

## Access

The kairon-ui diagnostics routes need an administrator account or the shared
`KAIRON_UI_TOKEN` (which is root-equivalent on every route); other accounts get
`403`. They go through the node console relay, so kairon-ui and kairon-node need
the same `KAIRON_NODE_CONSOLE_TOKEN`; without it the routes return `501`.
kairon-ui logs every start and memory dump download, and FluxVM audits starts,
finishes and deletes. Only one bundle runs per VM at a time (`409` otherwise). See
[kairon-ui-api.md](kairon-ui-api.md#incident-bundles).

## Metrics and alerts

kairon-node counts the bundles its relay starts and watches each one until it
finishes, whether or not the client keeps polling. kairon-ui counts every
request to the diagnostics routes. Both are on the usual `/metrics`
([observability.md](observability.md#scraping-with-prometheus-operator)).

| Metric | From | Labels |
|---|---|---|
| `kairon_node_incident_bundle_requests_total` | kairon-node | `result`: `started`, `refused` (FluxVM 4xx: already running, dump not allowed), `error` (FluxVM unreachable or 5xx) |
| `kairon_node_incident_bundle_jobs_total` | kairon-node | `result`: `done`, `failed`, `lost` |
| `kairon_node_incident_bundle_duration_seconds` | kairon-node | `result`: `done`, `failed` (histogram) |
| `kairon_node_incident_bundle_size_bytes` | kairon-node | `artifact`: `bundle`, `memory_dump` (histogram) |
| `kairon_node_incident_bundle_section_errors_total` | kairon-node | `section`: `vm`, `logs`, `qmp`, `network`, `pcap`, `host`, `memory-dump`, `other` |
| `kairon_ui_incident_bundle_requests_total` | kairon-ui | `operation`: `start`, `status`, `delete`, `bundle`, `memory_dump`; `result`: `ok`, `denied` (401/403), `refused` (other 4xx, or 501 without the console relay), `error` |

A `done` job can still have section errors. Some are normal on a given host
(`qmp` for a guest without a balloon device, `pcap` without the eBPF
dataplane), so only `memory-dump` is alerted on.

[`charts/kairon/alerts.yaml`](https://github.com/zyvorai/zyvor-kairon/blob/main/charts/kairon/alerts.yaml)'s
`kairon-incident-bundles` group, rendered by
`metrics.prometheusRule.enabled=true`, has the alerts to set:

| Alert | Fires when | First step |
|---|---|---|
| `KaironIncidentBundleFailed` | a job `failed` or was `lost` in the last hour | kairon-node and FluxVM logs on that node; `GET .../diagnostics/{token}` names a failed job's error |
| `KaironIncidentBundleMemoryDumpFailed` | a requested dump was not written | `memory-dump` in the bundle's `node/manifest.json`; free space in `diagnostics_dir` |
| `KaironIncidentBundleNodeStartErrors` | FluxVM was unreachable or failed on a start | FluxVM's service and `/readyz` on that node |
| `KaironIncidentBundleRelayErrors` | more than 3 kairon-ui `error` results in 15 minutes | node reachability on the console port; `KAIRON_NODE_CONSOLE_TOKEN` and CA on both sides |
| `KaironIncidentBundleAccessDenied` | more than 5 denials in 15 minutes | kairon-ui log lines `incident bundle denied` |

The `Kairon / Fleet overview` Grafana dashboard has an incident bundle row.

## Limits

- `--pcap` needs the Machine on FluxVM's eBPF dataplane; otherwise the capture
  section records why there is none. At most 30 s.
- QMP state and memory dumps are QEMU only.
- `kaironctl diagnose machine --deep` exits 0 when it wrote a bundle, even
  without the node part or the requested memory dump. Both are printed as
  `not collected` and listed under `skipped` in `manifest.json`; a script
  should check that list. Other failed node sections are only in
  `node/manifest.json`.
- At most 20000 console log lines. kaironctl leaves a node file over 256 MiB
  out of the bundle (listed under `skipped`).
- kaironctl gives up after `--timeout` (20 minutes); FluxVM gives a memory dump
  30. The job goes on on the node after kaironctl stops.
- Redaction under `cluster/` is by key name only: free text, such as an Event
  message, is not scanned.
- The kairon-node metrics cover bundles started through its relay (kaironctl,
  the dashboard, the API), not ones started on FluxVM directly. A job in flight
  when kairon-node restarts is not counted, and neither is anything kaironctl
  skips before calling kairon-ui.
- The dashboard's Machine inspector can collect and download the node part only
  (administrators, with the console relay enabled): packet capture length and
  redaction are the only options. The `cluster/` files and memory dumps need
  `kaironctl`.

Lab results: [`COMPATIBILITY.md`](../COMPATIBILITY.md#incident-bundles)
(`scripts/lab-incident-bundle.sh`).

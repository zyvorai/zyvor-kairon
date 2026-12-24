# Single-host live-migration test

`run.sh` starts two FluxVM daemons and two `kairon-migration-adapter-fluxvm`
processes on one Linux x86_64 machine with KVM, and drives real QEMU live
migrations between them with the agent's migration reconciler and the peer
server (`internal/agent/live_migration_e2e_test.go`). The guest
(`guest/main.go`) is a kernel plus a small init that rewrites memory at a
chosen rate and checks it. A TCP proxy limits the migration stream to
400 Mbit/s and can cut it. CI: `.github/workflows/live-migration.yml`.

It asserts, on every case, that exactly one copy of the guest ran, that it was
not rebooted and that its memory is intact.

## What it cannot show

One machine is not two hosts. It says nothing about:

- a real network: latency, loss, MTU, a switch, or speeds above the proxy's;
- two different CPUs, QEMU builds, firmware or option ROMs;
- shared storage (NFS, Ceph): both daemons open one local file, so cache
  coherence, locking and a storage outage are not exercised, and the guest
  does not write to its disk;
- guest networking across the move (the guest uses QEMU user networking), and
  the eBPF dataplane and connection tracking;
- migration TLS and the peer's mTLS (both are off here);
- a host crashing, rebooting or being partitioned;
- real workloads: several vCPUs, large memory, huge pages, devices.

Those need the two-host matrix (`scripts/migration-matrix.sh`).

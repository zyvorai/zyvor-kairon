# Managed by kairon-runtime. Do not edit: changes are overwritten. Put local
# rules in /etc/apparmor.d/local/kairon-runtime, or delete this first line to
# take the file over.
#
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
#
# Derived from zyvor-fluxvm deploy/apparmor/fluxvm (d9f02a8). The profiles are
# named, not attached to a path, and applied by the unit's AppArmorProfile=, so
# they never compete with a profile FluxVM's own packaging installs.

include <tunables/global>

profile kairon-fluxvm flags=(attach_disconnected) {
  #include <abstractions/base>
  #include <abstractions/nameservice>

  /usr/local/bin/fluxctl mrix,
  /usr/local/bin/fluxvm mr,
  /usr/local/bin/fluxvm-hypervisor Px -> kairon-fluxvm-hypervisor,
  /usr/bin/qemu-system-x86_64 rix,
  /usr/bin/qemu-storage-daemon rix,
  /usr/local/bin/cloud-hypervisor rix,
  /usr/local/bin/ch-remote rix,
  /usr/local/bin/firecracker rix,
  /usr/local/bin/jailer rix,
  /usr/libexec/virtiofsd rix,
  /usr/bin/virtiofsd rix,
  /usr/lib/qemu/virtiofsd rix,
  /usr/bin/swtpm rix,
  /usr/bin/qemu-img rix,
  /usr/bin/qemu-nbd rix,
  /usr/bin/cloud-localds rix,
  # cloud-localds is a shell script; its helpers must inherit too
  /usr/bin/{getopt,cat,cp,mv,mkdir,mktemp,sed,tar,truncate,id,file,mcopy,genisoimage,xorriso} rix,
  # Ubuntu 26.04 replaces GNU coreutils with uutils: /usr/bin/cat, mkdir, mktemp... are symlinks into
  # /usr/lib/cargo/bin/coreutils, and AppArmor checks the resolved path, so the rule above alone denies them
  # (cloud-localds then fails with "mktemp: Permission denied" and no cloud-init VM boots). GNU cp/mv stay as /usr/bin/gnu*.
  /usr/lib/cargo/bin/coreutils/* rix,
  /usr/bin/gnu{cp,mv,sed,tar} rix,
  /usr/sbin/mkfs.vfat rix,
  /usr/sbin/mkfs.fat rix,
  # Native KVM image injection (agent token, hostname, ssh keys) runs debugfs on the raw ext4 root disk.
  /usr/sbin/debugfs rix,
  /usr/bin/ip rix,
  /usr/sbin/nft rix,
  /usr/sbin/sysctl rix,
  /usr/sbin/tc rix,
  /usr/sbin/dnsmasq rix,
  /usr/bin/kill rix,
  # The native container launcher, on its host path. The daemon runs it to
  # enter a container (exec, logs); it confines the container itself, so it
  # must not inherit this profile's exec rules.
  /var/lib/kairon/runtime/bin/fluxvm-container-run Ux,
  /proc/sys/** r,
  /proc/sys/net/** rw,
  /usr/sbin/iptables rix,

  # eBPF dataplane. Ubuntu's /usr/sbin/bpftool is a wrapper script that
  # execs the kernel-versioned binary under /usr/lib/linux-tools*.
  /usr/sbin/bpftool rix,
  /usr/bin/bpftool rix,
  /usr/lib/linux-tools/*/bpftool rix,
  /usr/lib/linux-tools-*/bpftool rix,
  /usr/lib/linux-tools/*/lib/** mr,
  /usr/lib/linux-tools-*/lib/** mr,
  /usr/bin/{uname,basename} rix,
  /usr/libexec/fluxvm/fluxvm-tcx rix,
  /usr/bin/nsenter rix,
  # VM-edge packet capture
  /usr/{bin,sbin}/tcpdump rix,
  /usr/lib/fluxvm/bpf/** r,
  /sys/fs/bpf/ r,
  /sys/fs/bpf/** rwk,
  /sys/class/net/ r,
  /sys/class/net/** r,
  /sys/devices/**/net/** r,
  /sys/kernel/btf/** r,
  /sys/kernel/debug/tracing/** r,
  /proc/sys/kernel/** r,

  # build-image / guestkit host helpers (inherit fluxctl)
  /usr/bin/kmod rix,
  /usr/bin/modprobe rix,
  /usr/sbin/modprobe rix,
  /sbin/modprobe rix,
  /usr/bin/sync rix,
  /bin/sync rix,
  /usr/bin/chroot rix,
  /usr/sbin/chroot rix,
  /usr/bin/mount rix,
  /usr/bin/umount rix,
  /bin/mount rix,
  /bin/umount rix,
  /usr/sbin/blkid rix,
  /sbin/blkid rix,
  /usr/sbin/losetup rix,
  /sbin/losetup rix,
  /usr/sbin/parted rix,
  /usr/bin/parted rix,
  /usr/sbin/partprobe rix,
  /sbin/partprobe rix,
  /usr/bin/udevadm rix,
  /bin/udevadm rix,
  /usr/bin/lsblk rix,
  /bin/lsblk rix,

  # `fluxctl` detection (Studio Environment, Docker page, `fluxctl doctor`) runs
  # `<tool> --version` for the container runtimes and Kubernetes tools it finds
  # on the host. Without these rules the enforced profile answers EACCES and
  # Studio says "version unknown". `rix` keeps each probe inside this profile,
  # so it can do nothing the daemon could not already do; the probe runs with
  # a cleared environment and a 5 s deadline (crates/fluxvm-core/src/detect.rs).
  /usr/local/bin/{k3s,rke2,k0s,kubelet,kubectl,k3d,kind,colima,docker,dockerd,podman,containerd,crio,cri-o} rix,
  /usr/bin/{k3s,rke2,k0s,kubelet,kubectl,k3d,kind,colima,docker,dockerd,podman,containerd,crio,cri-o} rix,
  /bin/{k3s,rke2,k0s,kubelet,kubectl,k3d,kind,colima,docker,dockerd,podman,containerd,crio,cri-o} rix,
  /usr/local/sbin/{k3s,rke2,k0s,kubelet,kubectl,k3d,kind,colima,docker,dockerd,podman,containerd,crio,cri-o} rix,
  /usr/sbin/{k3s,rke2,k0s,kubelet,kubectl,k3d,kind,colima,docker,dockerd,podman,containerd,crio,cri-o} rix,
  /sbin/{k3s,rke2,k0s,kubelet,kubectl,k3d,kind,colima,docker,dockerd,podman,containerd,crio,cri-o} rix,
  /opt/bin/{k3s,rke2,k0s,kubelet,kubectl,k3d,kind,colima,docker,dockerd,podman,containerd,crio,cri-o} rix,
  /usr/bin/findmnt rix,
  /bin/findmnt rix,
  /usr/bin/zcat rix,
  /bin/zcat rix,
  /usr/bin/gzip rix,
  /bin/gzip rix,
  /usr/bin/cpio rix,
  /bin/cpio rix,
  /usr/bin/lsof Ux,
  /usr/bin/fuser Ux,
  /usr/sbin/lvm rix,
  /sbin/lvm rix,
  /usr/sbin/lvs rix,
  /usr/sbin/vgs rix,
  /usr/sbin/pvs rix,
  /usr/sbin/lvchange rix,
  /usr/sbin/vgchange rix,
  /usr/bin/rm rix,
  /bin/rm rix,
  /usr/bin/bash ix,
  /bin/bash ix,
  /usr/bin/sh ix,
  /bin/sh ix,
  /usr/bin/dash ix,
  /bin/dash ix,

  # guestkit bind-mounts guest root + proc/sys/dev under /run|/tmp/guestkit-*
  mount,
  remount,
  umount,
  pivot_root,

  /dev/kvm rw,
  /dev/net/tun rw,
  /dev/null rw,
  /dev/urandom r,
  /dev/random r,
  /dev/nbd* rwk,
  /dev/loop* rwk,
  /dev/mapper/** rwk,
  /dev/disk/** r,
  /dev/block/** r,

  # lsof (guestkit cleanup) walks from /
  / r,
  /**/ r,

  /var/lib/fluxvm/** rwk,

  # Native Linux containers (--runtime container). The daemon starts each container as a transient systemd unit and
  # the launcher then runs under its own profile (deploy/apparmor/fluxvm-container-run), so the daemon needs only these:
  /usr/bin/systemd-run rix,
  /usr/bin/systemctl rix,                # stop / reset-failed of a container's unit
  /run/systemd/private rw,
  /run/dbus/system_bus_socket rw,
  dbus (send, receive) bus=system,
  # Unpacking an image layer keeps its hard links (zoneinfo, busybox, ...) and `writable_root` copies the rootfs with
  # `cp -a`; without `l` both fail with "hard link ...: Permission denied".
  /var/lib/fluxvm/ctr/** l,
  /var/lib/fluxvm/instances/** l,
  /run/fluxvm/** rwk,
  /run/guestkit*/** rwlkmix,
  /run/lock/guestkit* rwk,
  /run/blkid/** rwlk,
  /tmp/** rwk,
  /tmp/guestkit-*/** rwlkmix,
  /var/tmp/** rwk,
  /etc/fluxvm.toml r,
  /etc/ceph/** r,

  # Kairon's node image cache: base images are owned by the kairon user
  # (mode 0600), so `owner` below never matches; FluxVM opens them as the
  # backing file of a new Machine's disk. Read-only, with k for the
  # shared lock QEMU takes on a backing file.
  /var/lib/kairon-node/image-cache/** rk,

  # User-owned build specs, copy_in sources, and outputs outside state_dir.
  # k: a storage=shared disk can live anywhere (an NFS mount, a shared
  # block-device path), and QEMU takes its image lock on it.
  owner /** rwk,

  @{PROC}/@{pid}/cgroup r,
  @{PROC}/@{pid}/mountinfo r,
  @{PROC}/@{pid}/mounts r,
  @{PROC}/@{pid}/status r,
  @{PROC}/sys/vm/** r,
  /proc/*/ns/* r,
  /sys/fs/cgroup/** rwk,
  /sys/devices/system/node/** r,
  /sys/devices/system/cpu/** r,
  /sys/block/** r,
  /sys/dev/block/** r,
  /sys/module/nbd/** r,
  /run/netns/ rk,
  /run/netns/** rwk,

  capability net_admin,
  capability sys_admin,
  capability sys_chroot,
  capability dac_override,
  capability dac_read_search,
  capability setuid,
  capability setgid,
  capability chown,
  capability fowner,
  capability fsetid,
  capability kill,
  capability ipc_lock,
  capability sys_rawio,
  capability sys_ptrace,
  capability sys_resource,
  capability mknod,
  capability bpf,
  capability perfmon,
  capability net_raw,
  capability sys_module,

  # udevadm settle / guestkit partition probe
  ptrace (read,trace),
  signal (send,receive),

  network inet,
  network inet6,
  network netlink raw,
  network packet raw,
  network unix,
  network vsock,

  include if exists <local/kairon-runtime>
}

profile kairon-fluxvm-hypervisor flags=(attach_disconnected) {
  #include <abstractions/base>
  /usr/local/bin/fluxvm-hypervisor mr,
  /usr/local/bin/firecracker rix,
  /dev/kvm rw,
  /dev/net/tun rw,
  # Demand-paged snapshot restore (FLUXVM_KVM_UFFD=1). With vm.unprivileged_userfaultfd=0 the userfaultfd(2) call needs
  # CAP_SYS_PTRACE; the device node is the narrower way in.
  /dev/userfaultfd rw,
  # lsof (guestkit cleanup) walks from /
  / r,
  /**/ r,

  /var/lib/fluxvm/** rwk,
  /run/fluxvm/** rwk,
  capability sys_admin,
  capability net_admin,
  network unix,
  network inet,

  # The tokio runtime sizes its worker pool with std::thread::available_parallelism, which on
  # Linux reads the process's own cgroup (/proc/self/cgroup -> mountinfo -> <cgroup>/cpu.max) to
  # honour a cpu.max quota. Without these the kernel denies the first open (a logged
  # apparmor="DENIED" name="/proc/<pid>/cgroup"); std then silently falls back to the CPU
  # affinity mask, so it was never fatal. Own process only, read only.
  owner @{PROC}/@{pid}/cgroup r,
  owner @{PROC}/@{pid}/mountinfo r,
  /sys/fs/cgroup/**/cpu.max r,

  # The daemon stops and deletes a VM by signalling its hypervisor (terminate_pid: kill -TERM,
  # then -KILL). Without these the kernel denies the signal, `kill` exits "Permission denied",
  # and deleting a firecracker/flux-vm Machine fails with "failed to terminate pid".
  signal (receive) peer=kairon-fluxvm,
  # The hypervisor supervises its own guest process.
  signal (send,receive) peer=kairon-fluxvm-hypervisor,
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package runtimeinstall

import (
	"fmt"
	"path"
	"strings"
)

// Marker starts the first line of every host file this installer owns. A file
// without it is somebody else's and is never written or removed.
const Marker = "# Managed by kairon-runtime."

// Host paths, as the host sees them.
const (
	runtimeDir   = "/var/lib/kairon/runtime"
	sharedDir    = runtimeDir + "/shared" // what kairon-node mounts
	tokenPath    = sharedDir + "/token"
	statusPath   = sharedDir + "/status.json"
	statePath    = runtimeDir + "/state.json"
	prevDir      = runtimeDir + "/previous"
	unitPath     = "/etc/systemd/system/fluxvm.service"
	configPath   = "/etc/fluxvm.toml"
	modulesPath  = "/etc/modules-load.d/kairon-runtime.conf"
	modprobePath = "/etc/modprobe.d/kairon-runtime.conf"
	stateDir     = "/var/lib/fluxvm"
	unitName     = "fluxvm.service"
	profilePath  = "/etc/apparmor.d/kairon-runtime"
	binDir       = runtimeDir + "/bin" // host-executed helpers
	launcherPath = binDir + "/fluxvm-container-run"
)

// reservedDirs may not be exposed to FluxVM as extra image directories: a
// chart value must not turn into a mount over the runtime itself or over host
// system files.
var reservedDirs = []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/root", "/run", "/sbin", "/sys", "/usr", "/var/run", "/var/lib/kairon", "/var/lib/systemd"}

// ValidateImageDir accepts an absolute, clean directory outside the reserved
// paths, with no character that systemd would read as a separator or specifier.
func ValidateImageDir(dir string) error {
	if !path.IsAbs(dir) || path.Clean(dir) != dir || dir == "/" || dir == "/var" || dir == "/var/lib" {
		return fmt.Errorf("image directory %q must be a clean absolute path other than /, /var or /var/lib", dir)
	}
	for _, c := range dir {
		if !strings.ContainsRune("/-_.abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789", c) {
			return fmt.Errorf("image directory %q may only contain letters, digits, '/', '-', '_' and '.'", dir)
		}
	}
	for _, r := range reservedDirs {
		if dir == r || strings.HasPrefix(dir, r+"/") {
			return fmt.Errorf("image directory %q is inside the reserved path %s", dir, r)
		}
	}
	return nil
}

// renderUnit follows FluxVM's packaging/systemd/fluxvm.service, run with the
// staged tree as its root directory. KillMode=process is what keeps VMs
// running across a restart and must not change.
func renderUnit(root string, imageDirs []string, confine, containers bool) string {
	var b strings.Builder
	b.WriteString(Marker + ` Do not edit: changes are overwritten.
# Put local settings in /etc/systemd/system/fluxvm.service.d/ instead.
[Unit]
Description=Zyvor FluxVM (managed by Kairon)
After=network-online.target apparmor.service
Wants=network-online.target

[Service]
Type=simple
RootDirectory=` + root + `
MountAPIVFS=yes
RuntimeDirectory=fluxvm
# Without this, stopping the unit deletes the control sockets of running VMs.
RuntimeDirectoryPreserve=yes
StateDirectory=fluxvm
BindPaths=/dev:/dev:rbind /run:/run:rbind /sys:/sys:rbind /var/lib/fluxvm -/var/lib/kubelet:/var/lib/kubelet:rbind -/var/lib/kairon/csi:/var/lib/kairon/csi:rbind -/var/lib/kairon-node
BindReadOnlyPaths=/etc/fluxvm.toml -/etc/resolv.conf -/etc/hosts -/etc/ceph -/lib/modules
`)
	for _, d := range imageDirs {
		fmt.Fprintf(&b, "BindPaths=%s:%s:rbind\n", d, d)
	}
	if confine {
		b.WriteString("AppArmorProfile=" + apparmorName + "\n")
	}
	if containers {
		// The launcher is started by the host's systemd, so it is at the same
		// path inside and outside the tree. Without SYSTEMD_IGNORE_CHROOT,
		// systemctl sees RootDirectory= and ignores requests.
		b.WriteString("BindReadOnlyPaths=" + binDir + "\nEnvironment=SYSTEMD_IGNORE_CHROOT=1\n")
	}
	b.WriteString(`ExecStart=/usr/local/bin/fluxctl --config /etc/fluxvm.toml serve
Restart=on-failure
RestartSec=2
LimitMEMLOCK=infinity
KillMode=process
Delegate=yes
AmbientCapabilities=CAP_NET_ADMIN CAP_SYS_ADMIN CAP_NET_BIND_SERVICE CAP_NET_RAW CAP_SYS_CHROOT CAP_DAC_OVERRIDE
NoNewPrivileges=false
PrivateTmp=true

[Install]
WantedBy=multi-user.target
`)
	return b.String()
}

// renderConfig writes /etc/fluxvm.toml. The API always requires the node's
// token: an unauthenticated loopback API would let any hostNetwork pod create
// privileged VMs.
func renderConfig(arch, token string, dataplaneRequired, containers bool) string {
	qemu := "qemu-system-x86_64"
	if arch == "arm64" {
		qemu = "qemu-system-aarch64"
	}
	conf := fmt.Sprintf(`%s Do not edit: changes are overwritten.
listen = "127.0.0.1:7788"
state_dir = "/var/lib/fluxvm"
run_dir = "/run/fluxvm"
qemu_binary = %q
qemu_img_binary = "qemu-img"
cloud_localds_binary = "cloud-localds"
swtpm_binary = "swtpm"

[auth]
require = true

[[auth.tokens]]
token = %q
role = "admin"
name = "kairon"

[sandbox.dataplane]
mode = "ebpf"
required = %t
`, Marker, qemu, token, dataplaneRequired)
	if containers {
		conf += fmt.Sprintf("\n[sandbox.container]\nlauncher = %q\n", launcherPath)
	}
	return conf
}

const modulesConf = Marker + "\nkvm\nnbd\ntun\nvhost_net\n"

const modprobeConf = Marker + "\noptions nbd max_part=16\n"

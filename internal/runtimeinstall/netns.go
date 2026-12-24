// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package runtimeinstall

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var netnsRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// pinNetnsScript mounts a process's network namespace at /run/netns/NAME in
// the host's mount namespace. It refuses the host's own namespace.
const pinNetnsScript = `set -e
if ip netns exec "$1" true 2>/dev/null; then exit 0; fi
ns=$(readlink "/proc/$2/ns/net")
[ -n "$ns" ] && [ "$ns" != "$(readlink /proc/1/ns/net)" ]
mkdir -p /run/netns
rm -f "/run/netns/$1"
: > "/run/netns/$1"
mount --bind "/proc/$2/ns/net" "/run/netns/$1"`

// pinNetns gives every running VM's network namespace a handle on the host.
//
// FluxVM's "ip netns add" mounts the handle inside the service's own mount
// namespace, so a restarted daemon has only an empty file and "ip netns exec"
// fails. A mount made on the host propagates into the service, including the
// ones started later. FluxVM's own unit behaves the same way; this bridges it
// until FluxVM repairs the handle itself. It only mounts: no VM is touched.
func (i *Installer) pinNetns(ctx context.Context) {
	records, err := readRecords(i.host(stateDir + "/vms.json"))
	if err != nil {
		i.Log.Warn("read VM records", "error", err)
		return
	}
	for id, r := range records {
		if !netnsRe.MatchString(r.NetNS) || r.PID <= 0 || !pidAlive(i.ProcDir, r.PID) {
			continue
		}
		// The PID may have been reused since the record was written.
		cmdline, err := os.ReadFile(filepath.Join(i.ProcDir, strconv.Itoa(r.PID), "cmdline"))
		if err != nil || !strings.Contains(string(cmdline), id) {
			continue
		}
		if _, err := i.Run.Run(ctx, "sh", "-c", pinNetnsScript, "sh", r.NetNS, strconv.Itoa(r.PID)); err != nil {
			i.Log.Warn("pin network namespace", "vm", id, "netns", r.NetNS, "error", err)
		}
	}
}

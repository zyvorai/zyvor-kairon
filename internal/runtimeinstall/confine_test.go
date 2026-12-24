// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package runtimeinstall

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestAppArmorProfileLifecycle(t *testing.T) {
	n := newNode(t)
	n.apparmor = true
	in := n.installer(payload(t, "0.4.36"))
	st := in.Reconcile(context.Background())
	mustState(t, st, StateReady)
	if st.AppArmor != "enforced" || !n.loaded || n.read(profilePath) != apparmorProfile {
		t.Fatalf("apparmor=%q loaded=%v", st.AppArmor, n.loaded)
	}
	if !strings.Contains(n.read(unitPath), "AppArmorProfile="+apparmorName+"\n") {
		t.Fatal("unit is not confined")
	}
	// A reboot without the cache: loaded again, without a restart.
	n.loaded = false
	before := n.count("systemctl restart fluxvm.service")
	in.Reconcile(context.Background())
	if !n.loaded || n.count("systemctl restart fluxvm.service") != before {
		t.Fatal("profile not reloaded in place")
	}
	in.Remove(context.Background())
	if n.loaded || n.read(profilePath) != "" {
		t.Fatal("profile left behind")
	}
}

func TestAppArmorUnavailable(t *testing.T) {
	n := newNode(t)
	st := n.installer(payload(t, "0.4.36")).Reconcile(context.Background())
	mustState(t, st, StateReady)
	if !strings.HasPrefix(st.AppArmor, "unconfined") || n.read(profilePath) != "" || strings.Contains(n.read(unitPath), "AppArmorProfile") {
		t.Fatalf("apparmor=%q", st.AppArmor)
	}
}

func TestForeignProfileIsNeverTouched(t *testing.T) {
	const theirs = "# hand written\n"
	for _, loaded := range []bool{false, true} {
		n := newNode(t)
		n.apparmor, n.loaded = true, loaded
		n.write(profilePath, theirs)
		in := n.installer(payload(t, "0.4.36"))
		st := in.Reconcile(context.Background())
		mustState(t, st, StateReady)
		if strings.Contains(n.read(unitPath), "AppArmorProfile") != loaded {
			t.Fatalf("loaded=%v apparmor=%q", loaded, st.AppArmor)
		}
		in.Remove(context.Background())
		if n.read(profilePath) != theirs {
			t.Fatal("foreign profile changed")
		}
		for _, c := range n.calls {
			if strings.HasPrefix(c, "apparmor_parser") {
				t.Fatalf("ran %q", c)
			}
		}
	}
}

func TestContainerLauncher(t *testing.T) {
	pay := payload(t, "0.4.36")
	root := filepath.Join(pay, "root")
	if err := os.WriteFile(filepath.Join(root, "usr/local/bin/fluxvm-container-run"), []byte("launcher"), 0o755); err != nil {
		t.Fatal(err)
	}
	m, err := BuildManifest(root, "0.4.36", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(pay, "manifest.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	n := newNode(t)
	in := n.installer(pay)
	in.Reconcile(context.Background())
	if n.read(launcherPath) != "launcher" {
		t.Fatal("launcher not installed on the host")
	}
	for file, want := range map[string]string{configPath: "launcher = \"" + launcherPath + "\"", unitPath: "Environment=SYSTEMD_IGNORE_CHROOT=1"} {
		if !strings.Contains(n.read(file), want) {
			t.Fatalf("%s lacks %s", file, want)
		}
	}
	in.Remove(context.Background())
	if n.read(launcherPath) != "" {
		t.Fatal("launcher left behind")
	}
}

func TestPinNetnsOnlyRunningVMs(t *testing.T) {
	n := newNode(t)
	n.write(stateDir+"/vms.json", `{"a":{"pid":41,"netns":"eph-a"},"b":{"pid":42,"netns":"eph-b"},"c":{"pid":43,"netns":"../x"}}`)
	for pid, cmd := range map[int]string{41: "qemu -uuid a", 42: "unrelated", 43: "qemu -uuid c"} {
		n.process(pid, n.root)
		if err := os.WriteFile(filepath.Join(n.proc, strconv.Itoa(pid), "cmdline"), []byte(cmd), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	n.installer("").pinNetns(context.Background())
	var pins []string
	for _, c := range n.calls {
		if strings.Contains(c, "mount --bind") {
			pins = append(pins, c[strings.LastIndex(c, " sh ")+4:])
		}
	}
	if len(pins) != 1 || pins[0] != "eph-a 41" {
		t.Fatalf("pins = %v", pins)
	}
}

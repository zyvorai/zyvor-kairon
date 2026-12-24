// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package runtimeinstall

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// node is a fake host: a directory tree, a fake systemd and a fake FluxVM.
type node struct {
	t       *testing.T
	root    string
	proc    string
	calls   []string
	present []string // host paths the detection script reports
	active  bool
	// behaviour of the runtime tree a restart starts, by tree version
	broken    map[string]bool
	onRestart func()
	running   string // RootDirectory of the running daemon
	runErr    error
	apparmor  bool // the host has AppArmor
	loaded    bool // the profile is loaded
}

func newNode(t *testing.T) *node {
	n := &node{t: t, root: t.TempDir(), proc: t.TempDir(), broken: map[string]bool{}}
	for _, d := range []string{"etc/systemd/system", "var/lib/fluxvm"} {
		n.mkdir(d)
	}
	return n
}

func (n *node) mkdir(p string) {
	if err := os.MkdirAll(filepath.Join(n.root, p), 0o755); err != nil {
		n.t.Fatal(err)
	}
}

func (n *node) write(p, body string) {
	n.mkdir(filepath.Dir(p))
	if err := os.WriteFile(filepath.Join(n.root, p), []byte(body), 0o600); err != nil {
		n.t.Fatal(err)
	}
}

func (n *node) read(p string) string {
	b, err := os.ReadFile(filepath.Join(n.root, p))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		n.t.Fatal(err)
	}
	return string(b)
}

// process adds a fake /proc entry whose root is dir.
func (n *node) process(pid int, dir string) {
	p := filepath.Join(n.proc, strconv.Itoa(pid))
	if err := os.MkdirAll(p, 0o755); err != nil {
		n.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "stat"), []byte(strconv.Itoa(pid)+" (x) S 1"), 0o600); err != nil {
		n.t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(p, "root"))
	if err := os.Symlink(dir, filepath.Join(p, "root")); err != nil {
		n.t.Fatal(err)
	}
}

func (n *node) kill(pid int) { _ = os.RemoveAll(filepath.Join(n.proc, strconv.Itoa(pid))) }

var rootDirRe = regexp.MustCompile(`(?m)^RootDirectory=(.*)$`)

func (n *node) Run(_ context.Context, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	n.calls = append(n.calls, line)
	if n.runErr != nil {
		return "", n.runErr
	}
	switch {
	case name == "uname":
		return "6.8.0-generic", nil
	case name == "sh" && strings.Contains(args[1], "parameters/enabled"):
		if n.apparmor {
			return "yes", nil
		}
	case name == "sh" && strings.Contains(args[1], "apparmor/profiles"):
		if n.loaded {
			return "yes", nil
		}
	case name == "apparmor_parser":
		n.loaded = args[0] == "--replace"
	case name == "sh" && strings.Contains(args[1], "mount --bind"):
		return "", nil
	case name == "sh" && len(args) > 2:
		return strings.Join(n.present, "\n"), nil
	case line == "systemctl is-active --quiet fluxvm.service" && !n.active:
		return "", errors.New("inactive")
	case line == "systemctl restart fluxvm.service" || line == "systemctl start fluxvm.service":
		m := rootDirRe.FindStringSubmatch(n.read(unitPath))
		if m == nil {
			return "", errors.New("no unit")
		}
		n.running, n.active = m[1], true
		n.process(1000, filepath.Join(n.root, n.running))
		if n.onRestart != nil {
			n.onRestart()
		}
	case line == "systemctl stop fluxvm.service":
		n.running, n.active = "", false
		n.kill(1000)
	case strings.HasPrefix(line, "systemctl show"):
		return "1000", nil
	}
	return "", nil
}

func (n *node) Ready(context.Context) error {
	if !n.active {
		return errors.New("connection refused")
	}
	for v := range n.broken {
		if strings.Contains(n.running, "/"+v+"-") {
			return errors.New("/readyz answered 503")
		}
	}
	return nil
}

func (n *node) Probe(_ context.Context, token string) (int, error) {
	if !n.active {
		return 0, errors.New("connection refused")
	}
	if token == "" {
		return 401, nil
	}
	return 200, nil
}

func payload(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	if err := os.MkdirAll(filepath.Join(root, "usr/local/bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "usr/local/bin/fluxctl"), []byte("fluxctl "+version), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("fluxctl", filepath.Join(root, "usr/local/bin/fluxvm")); err != nil {
		t.Fatal(err)
	}
	m, err := BuildManifest(root, version, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (n *node) installer(pay string) *Installer {
	return &Installer{
		Config: Config{HostRoot: n.root, Payload: pay, ProcDir: n.proc, TokenGID: 65532, DataplaneRequired: true, RequireKVM: true, AppArmor: true, HealthTimeout: 20 * time.Millisecond},
		Run:    n, API: n, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		arch: "amd64", unprivileged: true, pollEvery: time.Millisecond,
	}
}

func (n *node) count(call string) int {
	c := 0
	for _, l := range n.calls {
		if l == call {
			c++
		}
	}
	return c
}

func (n *node) trees() []string {
	m, _ := filepath.Glob(filepath.Join(n.root, runtimeDir, "*", "root"))
	out := make([]string, 0, len(m))
	for _, p := range m {
		out = append(out, filepath.Base(filepath.Dir(p)))
	}
	return out
}

func mustState(t *testing.T, st Status, want string) {
	t.Helper()
	if st.State != want {
		t.Fatalf("state = %s (%s), want %s", st.State, st.Message, want)
	}
}

const restart = "systemctl restart fluxvm.service"

func TestFreshInstallThenIdle(t *testing.T) {
	n := newNode(t)
	in := n.installer(payload(t, "1.0.0"))
	mustState(t, in.Reconcile(context.Background()), StateReady)
	unit := n.read(unitPath)
	for _, want := range []string{Marker, "KillMode=process", "RuntimeDirectoryPreserve=yes", "RootDirectory=" + runtimeDir + "/1.0.0-"} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q", want)
		}
	}
	token := strings.TrimSpace(n.read(tokenPath))
	if len(token) != 64 || !strings.Contains(n.read(configPath), token) || !strings.Contains(n.read(configPath), "require = true") {
		t.Fatalf("config does not require the node token")
	}
	if info, err := os.Stat(filepath.Join(n.root, configPath)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode: %v %v", info.Mode(), err)
	}
	if err := CheckStatus(n.root, time.Minute); err != nil {
		t.Fatal(err)
	}
	mustState(t, in.Reconcile(context.Background()), StateReady)
	if n.count(restart) != 1 {
		t.Fatalf("restarted %d times, want 1", n.count(restart))
	}
}

func TestExistingInstallsAreLeftAlone(t *testing.T) {
	cases := map[string]func(n *node){
		"unit":       func(n *node) { n.write(unitPath, "[Service]\nExecStart=/usr/local/bin/fluxctl serve\n") },
		"config":     func(n *node) { n.write(configPath, "listen = \"0.0.0.0:7788\"\n") },
		"binary":     func(n *node) { n.present = []string{"/usr/bin/fluxctl"} },
		"host agent": func(n *node) { n.present = []string{"/etc/systemd/system/kairon-node.service"} },
		"port":       func(n *node) { n.active = true },
		"masked unit": func(n *node) {
			if err := os.Symlink("/dev/null", filepath.Join(n.root, unitPath)); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			n := newNode(t)
			setup(n)
			unit, conf := "", n.read(configPath)
			if name == "unit" {
				unit = n.read(unitPath)
			}
			in := n.installer(payload(t, "1.0.0"))
			mustState(t, in.Reconcile(context.Background()), StateExternal)
			mustState(t, in.Remove(context.Background()), map[bool]string{true: StateExternal, false: StateRemoved}[name == "unit" || name == "masked unit"])
			if n.read(configPath) != conf || name == "unit" && n.read(unitPath) != unit || len(n.trees()) != 0 {
				t.Fatal("host was changed")
			}
			for _, c := range n.calls {
				if strings.HasPrefix(c, "systemctl") || strings.HasPrefix(c, "modprobe") {
					t.Fatalf("ran %q on an external node", c)
				}
			}
		})
	}
}

func TestUnreachableHostIsNotAnEmptyHost(t *testing.T) {
	n := newNode(t)
	n.runErr = errors.New("nsenter: permission denied")
	mustState(t, n.installer(payload(t, "1.0.0")).Reconcile(context.Background()), StateFailed)
	if n.read(unitPath) != "" {
		t.Fatal("installed without being able to look")
	}
}

func TestUpgradeKeepsVMsAndRollbackTree(t *testing.T) {
	n := newNode(t)
	ctx := context.Background()
	mustState(t, n.installer(payload(t, "1.0.0")).Reconcile(ctx), StateReady)
	n.process(4242, "/")
	n.write(stateDir+"/vms.json", `{"a":{"pid":4242}}`)
	mustState(t, n.installer(payload(t, "1.1.0")).Reconcile(ctx), StateReady)
	mustState(t, n.installer(payload(t, "1.2.0")).Reconcile(ctx), StateReady)
	got := strings.Join(n.trees(), " ")
	if strings.Contains(got, "1.0.0") || !strings.Contains(got, "1.1.0") || !strings.Contains(got, "1.2.0") {
		t.Fatalf("trees = %s, want current and previous only", got)
	}
}

func TestTreeInUseIsKept(t *testing.T) {
	n := newNode(t)
	ctx := context.Background()
	mustState(t, n.installer(payload(t, "1.0.0")).Reconcile(ctx), StateReady)
	n.process(4242, filepath.Join(n.root, n.running)) // a VM started from 1.0.0
	for _, v := range []string{"1.1.0", "1.2.0"} {
		mustState(t, n.installer(payload(t, v)).Reconcile(ctx), StateReady)
	}
	if !strings.Contains(strings.Join(n.trees(), " "), "1.0.0") {
		t.Fatal("removed the tree a VM runs from")
	}
}

func TestFailedUpgradeRollsBackOnceAndIsNotRetried(t *testing.T) {
	n := newNode(t)
	ctx := context.Background()
	mustState(t, n.installer(payload(t, "1.0.0")).Reconcile(ctx), StateReady)
	good := n.read(unitPath)
	n.broken["2.0.0"] = true
	bad := n.installer(payload(t, "2.0.0"))
	st := bad.Reconcile(ctx)
	mustState(t, st, StateFailed)
	if !strings.Contains(st.Message, "rolled back") || n.read(unitPath) != good || !strings.Contains(n.running, "1.0.0") {
		t.Fatalf("not rolled back: %s", st.Message)
	}
	before := n.count(restart)
	mustState(t, bad.Reconcile(ctx), StateFailed)
	if n.count(restart) != before {
		t.Fatal("retried a runtime that already failed")
	}
	// Going back to the good image is fine.
	mustState(t, n.installer(payload(t, "1.0.0")).Reconcile(ctx), StateReady)
}

func TestLosingAVMRollsBack(t *testing.T) {
	n := newNode(t)
	ctx := context.Background()
	mustState(t, n.installer(payload(t, "1.0.0")).Reconcile(ctx), StateReady)
	good := n.read(unitPath)
	n.process(4242, "/")
	n.write(stateDir+"/vms.json", `{"a":{"pid":4242}}`)
	n.onRestart = func() { n.kill(4242) }
	st := n.installer(payload(t, "1.1.0")).Reconcile(ctx)
	mustState(t, st, StateFailed)
	if !strings.Contains(st.Message, "is gone") || n.read(unitPath) != good {
		t.Fatalf("message %q", st.Message)
	}
}

func TestFailedFreshInstallLeavesNothing(t *testing.T) {
	n := newNode(t)
	n.broken["1.0.0"] = true
	mustState(t, n.installer(payload(t, "1.0.0")).Reconcile(context.Background()), StateFailed)
	if n.read(unitPath) != "" || n.read(configPath) != "" || n.active {
		t.Fatal("left a broken install behind")
	}
}

func TestInterruptedSwitchKeepsTheLastGoodCopy(t *testing.T) {
	n := newNode(t)
	ctx := context.Background()
	mustState(t, n.installer(payload(t, "1.0.0")).Reconcile(ctx), StateReady)
	good := n.read(unitPath)
	n.broken["2.0.0"] = true
	stop, cancel := context.WithCancel(ctx)
	n.onRestart = cancel // the pod is stopped in the middle of the switch
	in := n.installer(payload(t, "2.0.0"))
	in.HealthTimeout = time.Minute
	mustState(t, in.Reconcile(stop), StateFailed)
	n.onRestart = nil
	mustState(t, n.installer(payload(t, "2.0.0")).Reconcile(ctx), StateFailed)
	if n.read(unitPath) != good {
		t.Fatal("rollback did not restore the unit that was good before the crash")
	}
}

func TestPreflightReportsEverything(t *testing.T) {
	n := newNode(t)
	in := n.installer(payload(t, "1.0.0"))
	in.arch = "arm64"
	st := in.Reconcile(context.Background())
	mustState(t, st, StateFailed)
	if !strings.Contains(st.Message, "payload is for amd64") || n.read(unitPath) != "" {
		t.Fatalf("message %q", st.Message)
	}
}

func TestTamperedPayloadIsNotInstalled(t *testing.T) {
	n := newNode(t)
	pay := payload(t, "1.0.0")
	if err := os.WriteFile(filepath.Join(pay, "root/usr/local/bin/fluxctl"), []byte("evil"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustState(t, n.installer(pay).Reconcile(context.Background()), StateFailed)
	if len(n.trees()) != 0 || n.read(unitPath) != "" {
		t.Fatal("installed a payload that does not match its manifest")
	}
}

func TestImageCacheAndCSIDirsAreBound(t *testing.T) {
	n := newNode(t)
	in := n.installer(payload(t, "1.0.0"))
	in.ImageCacheDir, in.ImageDirs = "/srv/cache", []string{"/srv/images"}
	mustState(t, in.Reconcile(context.Background()), StateReady)
	for _, d := range []string{"/srv/cache", "/srv/images", "/var/lib/kairon/csi"} {
		if !strings.Contains(n.read(unitPath), d+":"+d+":rbind") {
			t.Errorf("unit does not bind %s", d)
		}
	}
}

func TestResetStatusIsNotReady(t *testing.T) {
	n := newNode(t)
	in := n.installer(payload(t, "1.0.0"))
	mustState(t, in.Reconcile(context.Background()), StateReady)
	if err := in.ResetStatus(); err != nil {
		t.Fatal(err)
	}
	if CheckStatus(n.root, time.Minute) == nil {
		t.Fatal("a previous pod's result made a new pod ready")
	}
}

func TestRemove(t *testing.T) {
	n := newNode(t)
	ctx := context.Background()
	in := n.installer(payload(t, "1.0.0"))
	mustState(t, in.Reconcile(ctx), StateReady)
	n.write(stateDir+"/vms.json", `{"a":{"pid":0}}`)
	mustState(t, in.Remove(ctx), StateRefused)
	n.write(stateDir+"/vms.json", `not json`)
	mustState(t, in.Remove(ctx), StateRefused)
	if !n.active || n.read(unitPath) == "" {
		t.Fatal("a refused removal changed the node")
	}
	n.write(stateDir+"/vms.json", `{}`)
	mustState(t, in.Remove(ctx), StateRemoved)
	if n.read(unitPath) != "" || n.read(configPath) != "" || n.read(tokenPath) != "" || len(n.trees()) != 0 || n.active {
		t.Fatal("left managed files behind")
	}
	if n.read(stateDir+"/vms.json") == "" {
		t.Fatal("removed FluxVM state")
	}
	mustState(t, in.Remove(ctx), StateRemoved)
}

func TestManifestRefusesEscapes(t *testing.T) {
	for _, files := range [][]Entry{
		{{Path: "../x", Kind: kindFile}},
		{{Path: "/etc/passwd", Kind: kindFile}},
		{{Path: "a/b", Kind: kindFile}},
		{{Path: "a", Kind: kindLink, Link: "/etc"}, {Path: "a/passwd", Kind: kindFile}},
		{{Path: "a", Kind: "c"}},
	} {
		if err := (&Manifest{Version: "1", Files: files}).validate(); err == nil {
			t.Errorf("accepted %+v", files)
		}
	}
}

func TestValidateImageDir(t *testing.T) {
	for _, ok := range []string{"/srv/images", "/var/lib/libvirt/images", "/mnt/nfs_1"} {
		if err := ValidateImageDir(ok); err != nil {
			t.Error(err)
		}
	}
	for _, bad := range []string{"", "/", "srv", "/etc", "/usr/share", "/var/lib", "/var/lib/kairon/x", "/srv/../etc", "/srv/a b", "/srv/a:b", "/srv/%h"} {
		if ValidateImageDir(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

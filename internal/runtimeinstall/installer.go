// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package runtimeinstall

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Status values written to status.json.
const (
	StateReady      = "ready"      // managed FluxVM is running and healthy
	StateExternal   = "external"   // somebody else's install: left alone
	StateInstalling = "installing" // a change is in progress
	StateFailed     = "failed"     // see Message
	StateRemoved    = "removed"    // nothing managed is left on the node
	StateRefused    = "refused"    // removal refused, nothing changed
)

// Status is the installer's result for this node.
type Status struct {
	State     string    `json:"state"`
	Message   string    `json:"message,omitempty"`
	Version   string    `json:"fluxvmVersion,omitempty"`
	Digest    string    `json:"digest,omitempty"`
	AppArmor  string    `json:"apparmor,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type install struct {
	Version string `json:"version"`
	Dir     string `json:"dir"` // name under the runtime directory
	Key     string `json:"key"` // hash of tree manifest, unit and config
}

type record struct {
	Current  *install `json:"current,omitempty"`
	Previous *install `json:"previous,omitempty"`
	Pending  string   `json:"pending,omitempty"` // key being switched to
	Failed   string   `json:"failed,omitempty"`  // key that failed and is not retried
	FailedAt string   `json:"failedReason,omitempty"`
}

// Config says what to install and where the host is visible.
type Config struct {
	HostRoot          string // where the host's /etc and /var/lib are mounted
	Payload           string // directory holding manifest.json and root/
	ProcDir           string // /proc with hostPID
	ImageDirs         []string
	ImageCacheDir     string
	TokenGID          int // group kairon-node reads the token as
	DataplaneRequired bool
	RequireKVM        bool
	AppArmor          bool // confine FluxVM where the node has AppArmor
	HealthTimeout     time.Duration
}

// Installer converges one node on the payload.
type Installer struct {
	Config
	Run  Runner
	API  API
	Log  *slog.Logger
	arch string // tests only; empty means runtime.GOARCH
	// unprivileged skips chown in tests.
	unprivileged bool
	pollEvery    time.Duration
}

func (i *Installer) host(p string) string { return filepath.Join(i.HostRoot, p) }

func (i *Installer) goarch() string {
	if i.arch != "" {
		return i.arch
	}
	return runtime.GOARCH
}

// Validate checks the configuration before anything is touched.
func (i *Installer) Validate() error {
	for _, d := range i.ImageDirs {
		if err := ValidateImageDir(d); err != nil {
			return err
		}
	}
	if i.ImageCacheDir != "" {
		return ValidateImageDir(i.ImageCacheDir)
	}
	return nil
}

// Reconcile installs, upgrades or checks the runtime and records the result.
func (i *Installer) Reconcile(ctx context.Context) Status {
	st, err := i.reconcile(ctx)
	if err != nil {
		st.State, st.Message = StateFailed, err.Error()
	}
	return i.writeStatus(st)
}

func (i *Installer) reconcile(ctx context.Context) (Status, error) {
	var st Status
	if err := i.Validate(); err != nil {
		return st, err
	}
	why, err := i.external(ctx)
	if err != nil {
		return st, fmt.Errorf("detect an existing install: %w", err)
	}
	if why != "" {
		st.State, st.Message = StateExternal, why+"; leaving this node's FluxVM alone"
		return st, nil
	}
	man, digest, err := LoadManifest(filepath.Join(i.Payload, "manifest.json"))
	if err != nil {
		return st, err
	}
	st.Version, st.Digest = man.Version, digest
	for _, d := range []string{runtimeDir, sharedDir, prevDir} {
		if err := os.MkdirAll(i.host(d), 0o755); err != nil {
			return st, err
		}
	}
	rec, err := i.load()
	if err != nil {
		return st, err
	}
	token, err := i.token()
	if err != nil {
		return st, err
	}
	i.pinNetns(ctx)
	aa, err := i.apparmor(ctx)
	if err != nil {
		return st, fmt.Errorf("check AppArmor: %w", err)
	}
	st.AppArmor = aa.String()
	launcher, err := launcherBody(filepath.Join(i.Payload, "root"))
	if err != nil {
		return st, err
	}
	containers := launcher != ""
	name := man.Version + "-" + digest[:12]
	root := runtimeDir + "/" + name + "/root"
	binds := i.ImageDirs
	if i.ImageCacheDir != "" {
		binds = append(append([]string(nil), binds...), i.ImageCacheDir)
	}
	unit := renderUnit(root, binds, aa.confine, containers)
	conf := renderConfig(man.Arch, token, i.DataplaneRequired, containers)
	sum := sha256.Sum256([]byte(digest + "\x00" + unit + "\x00" + conf + "\x00" + aa.profile))
	want := &install{Version: man.Version, Dir: name, Key: hex.EncodeToString(sum[:])}

	if rec.Current != nil && rec.Current.Key == want.Key && rec.Pending == "" && sameContent(i.host(unitPath), unit) && sameContent(i.host(configPath), conf) &&
		(aa.profile == "" || sameContent(i.host(profilePath), aa.profile)) {
		if aa.profile != "" {
			loaded, err := i.profileLoaded(ctx)
			if err != nil {
				return st, err
			}
			if !loaded {
				if err := i.loadProfile(ctx, aa.profile); err != nil {
					return st, err
				}
			}
		}
		if err := i.installLauncher(name); err != nil {
			return st, err
		}
		if _, err := i.Run.Run(ctx, "systemctl", "is-active", "--quiet", unitName); err != nil {
			i.Log.Warn("managed FluxVM is not running; starting it")
			if _, err := i.Run.Run(ctx, "systemctl", "start", unitName); err != nil {
				return st, err
			}
		}
		// /readyz only: the fuller checks of a switch would add an audit
		// entry to FluxVM's log every interval.
		if err := i.waitReady(ctx); err != nil {
			return st, fmt.Errorf("installed runtime is unhealthy: %w", err)
		}
		i.collectGarbage(rec)
		st.State = StateReady
		return st, nil
	}
	if rec.Failed == want.Key {
		return st, fmt.Errorf("this runtime already failed on this node and is not retried (%s); deploy a different image, or delete %s", rec.FailedAt, statePath)
	}
	if err := i.preflight(ctx, man); err != nil {
		return st, fmt.Errorf("preflight: %w", err)
	}
	st.State, st.Message = StateInstalling, "staging "+name
	i.writeStatus(st)
	if err := i.stage(man, name); err != nil {
		return st, fmt.Errorf("stage runtime: %w", err)
	}
	if err := i.prepareHost(ctx); err != nil {
		return st, err
	}
	if err := i.switchTo(ctx, rec, want, root, files{unit: unit, conf: conf, profile: aa.profile, tree: name}, token); err != nil {
		return st, err
	}
	i.collectGarbage(rec)
	st.State, st.Message = StateReady, ""
	if !aa.confine {
		st.Message = "FluxVM is " + aa.String()
	}
	return st, nil
}

// external reports why the node's FluxVM, if any, is not ours.
func (i *Installer) external(ctx context.Context) (string, error) {
	unit, unitExists, err := readOwned(i.host(unitPath))
	if err != nil {
		return "", err
	}
	if unitExists && !unit {
		return unitPath + " exists and was not written by kairon-runtime", nil
	}
	conf, confExists, err := readOwned(i.host(configPath))
	if err != nil {
		return "", err
	}
	if confExists && !conf {
		return configPath + " exists and was not written by kairon-runtime", nil
	}
	// A host agent and the DaemonSet agent must not both reconcile a node.
	paths := []string{"/etc/systemd/system/kairon-node.service"}
	if !unitExists {
		paths = append(paths, "/usr/lib/systemd/system/fluxvm.service", "/lib/systemd/system/fluxvm.service", "/usr/local/bin/fluxctl", "/usr/bin/fluxctl")
	}
	// One command that succeeds whether or not the paths exist, so a failure
	// to reach the host cannot read as "nothing is there".
	out, err := i.Run.Run(ctx, "sh", append([]string{"-c", `for p in "$@"; do if [ -e "$p" ]; then echo "$p"; fi; done`, "sh"}, paths...)...)
	if err != nil {
		return "", err
	}
	if out != "" {
		return strings.Fields(out)[0] + " exists on the host", nil
	}
	if !unitExists {
		if code, err := i.API.Probe(ctx, ""); err == nil {
			return fmt.Sprintf("something already answers on the FluxVM port (HTTP %d)", code), nil
		}
	}
	return "", nil
}

var kernelRe = regexp.MustCompile(`^(\d+)\.(\d+)`)

// preflight is read-only and reports every failure at once.
func (i *Installer) preflight(ctx context.Context, man *Manifest) error {
	var bad []string
	if man.Arch != i.goarch() {
		bad = append(bad, fmt.Sprintf("payload is for %s, node is %s", man.Arch, i.goarch()))
	}
	check := func(msg, script string) {
		if _, err := i.Run.Run(ctx, "sh", "-c", script); err != nil {
			bad = append(bad, msg)
		}
	}
	if i.RequireKVM {
		check("/dev/kvm is missing", "test -c /dev/kvm")
	}
	check("systemd is not the init system", "test -d /run/systemd/system")
	check("cgroup v2 is not mounted at /sys/fs/cgroup", "test -f /sys/fs/cgroup/cgroup.controllers")
	out, err := i.Run.Run(ctx, "uname", "-r")
	m := kernelRe.FindStringSubmatch(out)
	switch {
	case err != nil || m == nil:
		bad = append(bad, "cannot read the kernel version")
	default:
		major, _ := strconv.Atoi(m[1])
		minor, _ := strconv.Atoi(m[2])
		if major < 5 || major == 5 && minor < 15 {
			bad = append(bad, "kernel "+out+" is older than 5.15")
		}
	}
	var fsst syscall.Statfs_t
	if err := syscall.Statfs(i.host(runtimeDir), &fsst); err != nil {
		bad = append(bad, "cannot read free disk space: "+err.Error())
	} else if free, need := int64(fsst.Bavail)*int64(fsst.Bsize), man.Bytes()+man.Bytes()/4; free < need { //nolint:unconvert // Bsize is uint32 on darwin
		bad = append(bad, fmt.Sprintf("need %d MiB free under %s, have %d MiB", need>>20, runtimeDir, free>>20))
	}
	if len(bad) > 0 {
		return errors.New(strings.Join(bad, "; "))
	}
	return nil
}

// stage copies the verified tree into place. A directory that exists under its
// final name is complete: it is renamed there only after every file matched.
func (i *Installer) stage(man *Manifest, name string) error {
	dir := i.host(runtimeDir + "/" + name)
	if _, err := os.Stat(dir + "/root"); err == nil {
		return nil
	}
	partial := dir + ".partial"
	if err := os.RemoveAll(partial); err != nil {
		return err
	}
	if err := os.Mkdir(partial, 0o755); err != nil {
		return err
	}
	if err := copyTree(man, filepath.Join(i.Payload, "root"), partial+"/root", !i.unprivileged); err != nil {
		_ = os.RemoveAll(partial)
		return err
	}
	return os.Rename(partial, dir)
}

func (i *Installer) prepareHost(ctx context.Context) error {
	for file, body := range map[string]string{modulesPath: modulesConf, modprobePath: modprobeConf} {
		owned, exists, err := readOwned(i.host(file))
		if err != nil {
			return err
		}
		if exists && !owned {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(i.host(file)), 0o755); err != nil {
			return err
		}
		if err := writeAtomic(i.host(file), body, 0o644); err != nil {
			return err
		}
	}
	// Built-in modules and architecture differences make failures normal here;
	// the health check is what decides.
	for _, args := range [][]string{{"kvm"}, {"nbd", "max_part=16"}, {"tun"}, {"vhost_net"}} {
		if _, err := i.Run.Run(ctx, "modprobe", args...); err != nil {
			i.Log.Warn("modprobe", "module", args[0], "error", err)
		}
	}
	// The unit's bind sources must exist before systemd builds the mount
	// namespace.
	dirs := append([]string{stateDir + "/images", "/var/lib/kubelet", "/var/lib/kairon/csi", "/var/lib/kairon-node"}, i.ImageDirs...)
	if _, err := i.Run.Run(ctx, "mkdir", append([]string{"-p", "--"}, dirs...)...); err != nil {
		return err
	}
	if i.ImageCacheDir != "" {
		gid := strconv.Itoa(i.TokenGID)
		if _, err := i.Run.Run(ctx, "install", "-d", "-o", gid, "-g", gid, "--", i.ImageCacheDir); err != nil {
			return err
		}
	}
	return nil
}

// files is what a switch puts on the host.
type files struct {
	unit, conf, profile string
	tree                string // whose launcher to install
}

// switchTo points the unit at the staged tree and restarts it, restoring what
// was there before if the new runtime does not come up with every VM alive.
func (i *Installer) switchTo(ctx context.Context, rec *record, want *install, root string, f files, token string) error {
	// A crash part-way leaves Pending set; the saved copies then already hold
	// the last good files and must not be overwritten by half-switched ones.
	if rec.Pending == "" {
		for _, file := range []string{unitPath, configPath, profilePath} {
			saved := i.host(prevDir + "/" + filepath.Base(file))
			b, err := os.ReadFile(i.host(file))
			switch {
			case errors.Is(err, fs.ErrNotExist) || rec.Current == nil || err == nil && !strings.HasPrefix(string(b), Marker):
				if err := os.Remove(saved); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			case err != nil:
				return err
			default:
				if err := writeAtomic(saved, string(b), 0o600); err != nil {
					return err
				}
			}
		}
	}
	running, err := i.runningVMs()
	if err != nil {
		return fmt.Errorf("list running VMs: %w", err)
	}
	rec.Pending = want.Key
	if err := i.save(rec); err != nil {
		return err
	}
	err = i.apply(ctx, f)
	if err == nil {
		err = i.waitHealthy(ctx, root, token, running)
	}
	if err == nil {
		if rec.Current != nil && rec.Current.Dir != want.Dir {
			rec.Previous = rec.Current
		}
		rec.Current, rec.Pending, rec.Failed, rec.FailedAt = want, "", "", ""
		return i.save(rec)
	}
	if ctx.Err() != nil {
		return err // shutting down: the next run finishes the switch
	}
	i.Log.Error("new runtime failed; rolling back", "error", err)
	rec.Pending, rec.Failed, rec.FailedAt = "", want.Key, err.Error()
	rerr := i.rollback(ctx, rec.Current)
	if serr := i.save(rec); serr != nil {
		rerr = errors.Join(rerr, serr)
	}
	if rerr != nil {
		return fmt.Errorf("%w; ROLLBACK ALSO FAILED: %w", err, rerr)
	}
	return fmt.Errorf("%w; rolled back", err)
}

func (i *Installer) apply(ctx context.Context, f files) error {
	// The unit names the profile, so it is loaded first.
	if err := i.loadProfile(ctx, f.profile); err != nil {
		return err
	}
	if f.tree != "" {
		if err := i.installLauncher(f.tree); err != nil {
			return err
		}
	}
	if err := writeAtomic(i.host(configPath), f.conf, 0o600); err != nil {
		return err
	}
	if err := writeAtomic(i.host(unitPath), f.unit, 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", unitName}, {"restart", unitName}} {
		if _, err := i.Run.Run(ctx, "systemctl", args...); err != nil {
			return err
		}
	}
	return nil
}

func (i *Installer) rollback(ctx context.Context, last *install) error {
	unit, uerr := os.ReadFile(i.host(prevDir + "/" + filepath.Base(unitPath)))
	conf, cerr := os.ReadFile(i.host(prevDir + "/" + filepath.Base(configPath)))
	if uerr == nil && cerr == nil {
		old := files{unit: string(unit), conf: string(conf)}
		if last != nil {
			old.tree = last.Dir
		}
		prof, perr := os.ReadFile(i.host(prevDir + "/" + filepath.Base(profilePath)))
		if perr == nil {
			old.profile = string(prof)
		}
		if err := i.apply(ctx, old); err != nil {
			return err
		}
		// The last good unit ran without a profile.
		if !strings.Contains(old.unit, "AppArmorProfile=") {
			return i.removeProfile(ctx)
		}
		return nil
	}
	// Nothing was here before: leave nothing behind. Stopping does not stop
	// VMs (KillMode=process).
	var errs []error
	for _, args := range [][]string{{"stop", unitName}, {"disable", unitName}} {
		_, err := i.Run.Run(ctx, "systemctl", args...)
		errs = append(errs, err)
	}
	errs = append(errs, removeOwned(i.host(unitPath)), removeOwned(i.host(configPath)), i.removeProfile(ctx))
	_, err := i.Run.Run(ctx, "systemctl", "daemon-reload")
	return errors.Join(append(errs, err)...)
}

// runningVMs returns the VMM processes that are alive now.
func (i *Installer) runningVMs() (map[string]int, error) {
	records, err := readRecords(i.host(stateDir + "/vms.json"))
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for id, r := range records {
		if r.PID > 0 && pidAlive(i.ProcDir, r.PID) {
			out[id] = r.PID
		}
	}
	return out, nil
}

func (i *Installer) waitReady(ctx context.Context) error {
	return i.until(ctx, func() (bool, error) {
		err := i.API.Ready(ctx)
		return err == nil, err
	})
}

// until polls check until it reports done or HealthTimeout passes.
func (i *Installer) until(ctx context.Context, check func() (bool, error)) error {
	poll := i.pollEvery
	if poll == 0 {
		poll = 2 * time.Second
	}
	deadline := time.Now().Add(i.HealthTimeout)
	for {
		done, err := check()
		if done || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

// waitHealthy waits until the daemon running from root is ready, accepts the
// token, refuses anonymous callers and has left every VM in running alive.
func (i *Installer) waitHealthy(ctx context.Context, root, token string, running map[string]int) error {
	return i.until(ctx, func() (bool, error) {
		err := i.healthy(ctx, root, token)
		for id, pid := range running {
			if !pidAlive(i.ProcDir, pid) {
				// Final: waiting cannot bring the VM back.
				return true, fmt.Errorf("VM %s (pid %d) was running before the switch and is gone", id, pid)
			}
		}
		return err == nil, err
	})
}

func (i *Installer) healthy(ctx context.Context, root, token string) error {
	if err := i.API.Ready(ctx); err != nil {
		return err
	}
	if code, err := i.API.Probe(ctx, token); err != nil || code != 200 {
		return fmt.Errorf("authenticated API request failed (HTTP %d): %v", code, err)
	}
	if code, err := i.API.Probe(ctx, ""); err != nil || code != 401 && code != 403 {
		return fmt.Errorf("the API answers anonymous requests (HTTP %d): %v", code, err)
	}
	// An operator drop-in or a leftover process must not pass for the new
	// runtime.
	out, err := i.Run.Run(ctx, "systemctl", "show", "--property=MainPID", "--value", unitName)
	if err != nil {
		return err
	}
	pid, _ := strconv.Atoi(out)
	if pid <= 0 {
		return errors.New("the service has no main process")
	}
	got, err := os.Stat(filepath.Join(i.ProcDir, out, "root"))
	if err != nil {
		return err
	}
	want, err := os.Stat(i.host(root))
	if err != nil {
		return err
	}
	if !os.SameFile(got, want) {
		return errors.New("the running daemon is not from the expected runtime tree")
	}
	return nil
}

// collectGarbage removes trees that are neither current nor the rollback
// target and that no process still runs from. A VM keeps the tree its QEMU was
// started from.
func (i *Installer) collectGarbage(rec *record) {
	keep := map[string]bool{}
	for _, in := range []*install{rec.Current, rec.Previous} {
		if in != nil {
			keep[in.Dir] = true
		}
	}
	i.removeTrees(keep)
}

func (i *Installer) removeTrees(keep map[string]bool) {
	entries, err := os.ReadDir(i.host(runtimeDir))
	if err != nil {
		return
	}
	for _, e := range entries {
		dir := i.host(runtimeDir + "/" + e.Name())
		if !e.IsDir() || keep[e.Name()] {
			continue
		}
		if _, err := os.Stat(dir + "/root"); err != nil {
			continue
		}
		pids, err := processesRootedAt(i.ProcDir, dir+"/root")
		if err != nil || len(pids) > 0 {
			i.Log.Info("keeping old runtime tree", "tree", e.Name(), "processes", len(pids), "error", err)
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			i.Log.Warn("remove old runtime tree", "tree", e.Name(), "error", err)
		}
	}
}

// Remove takes the managed runtime off the node. It refuses while FluxVM has
// any VM record, and keeps /var/lib/fluxvm (the disks).
func (i *Installer) Remove(ctx context.Context) Status {
	st, err := i.remove(ctx)
	if err != nil {
		st.State, st.Message = StateFailed, err.Error()
	}
	return i.writeStatus(st)
}

func (i *Installer) remove(ctx context.Context) (Status, error) {
	var st Status
	owned, exists, err := readOwned(i.host(unitPath))
	if err != nil {
		return st, err
	}
	if exists && !owned {
		st.State, st.Message = StateExternal, "this node's FluxVM is not managed by kairon-runtime; nothing removed"
		return st, nil
	}
	rec, err := i.load()
	if err != nil {
		return st, err
	}
	if !exists && rec.Current == nil && rec.Pending == "" {
		st.State, st.Message = StateRemoved, "nothing managed is installed"
		return st, nil
	}
	refuse := func() (string, error) {
		records, err := readRecords(i.host(stateDir + "/vms.json"))
		if err != nil {
			return "cannot read FluxVM's VM records: " + err.Error(), nil
		}
		if len(records) > 0 {
			return fmt.Sprintf("FluxVM still has %d VM record(s); delete or move those Machines first", len(records)), nil
		}
		return "", nil
	}
	if why, err := refuse(); why != "" || err != nil {
		st.State, st.Message = StateRefused, why
		return st, err
	}
	if exists {
		if _, err := i.Run.Run(ctx, "systemctl", "stop", unitName); err != nil {
			return st, err
		}
		// A VM created between the check and the stop.
		if why, _ := refuse(); why != "" {
			_, err := i.Run.Run(ctx, "systemctl", "start", unitName)
			st.State, st.Message = StateRefused, why
			return st, err
		}
		if _, err := i.Run.Run(ctx, "systemctl", "disable", unitName); err != nil {
			return st, err
		}
	}
	for _, f := range []string{unitPath, configPath, modulesPath, modprobePath} {
		if err := removeOwned(i.host(f)); err != nil {
			return st, err
		}
	}
	if _, err := i.Run.Run(ctx, "systemctl", "daemon-reload"); err != nil {
		return st, err
	}
	if err := i.removeProfile(ctx); err != nil {
		return st, err
	}
	i.removeTrees(nil)
	for _, f := range []string{tokenPath, statePath, launcherPath, prevDir + "/fluxvm.service", prevDir + "/fluxvm.toml", prevDir + "/kairon-runtime"} {
		if err := os.Remove(i.host(f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return st, err
		}
	}
	st.State, st.Message = StateRemoved, "removed; "+stateDir+" was kept"
	return st, nil
}

func (i *Installer) load() (*record, error) {
	rec := &record{}
	b, err := os.ReadFile(i.host(statePath))
	if errors.Is(err, fs.ErrNotExist) {
		return rec, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, rec); err != nil {
		return nil, fmt.Errorf("parse %s: %w", statePath, err)
	}
	return rec, nil
}

func (i *Installer) save(rec *record) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return writeAtomic(i.host(statePath), string(b), 0o600)
}

// token returns the node's API token, creating it on first use. kairon-node
// reads it as TokenGID.
func (i *Installer) token() (string, error) {
	file := i.host(tokenPath)
	b, err := os.ReadFile(file)
	tok := strings.TrimSpace(string(b))
	if errors.Is(err, fs.ErrNotExist) || err == nil && tok == "" {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		tok = hex.EncodeToString(raw)
		err = writeAtomic(file, tok+"\n", 0o640)
		if err == nil && !i.unprivileged {
			err = os.Chown(file, 0, i.TokenGID)
		}
		return tok, err
	}
	return tok, err
}

func (i *Installer) writeStatus(st Status) Status {
	st.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	b, err := json.Marshal(st)
	if err == nil {
		err = os.MkdirAll(i.host(sharedDir), 0o755)
	}
	if err == nil {
		err = writeAtomic(i.host(statusPath), string(b)+"\n", 0o644)
	}
	if err != nil {
		i.Log.Error("write status", "error", err)
	}
	return st
}

// ResetStatus forgets the previous pod's result, so a new pod is not ready
// (and a rolling update does not move on) before it has done its own check.
func (i *Installer) ResetStatus() error {
	err := os.Remove(i.host(statusPath))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// CheckStatus is the readiness probe: nil when the last result is recent and
// there is nothing left to do on the node.
func CheckStatus(hostRoot string, maxAge time.Duration) error {
	b, err := os.ReadFile(filepath.Join(hostRoot, statusPath))
	if err != nil {
		return err
	}
	var st Status
	if err := json.Unmarshal(b, &st); err != nil {
		return err
	}
	if age := time.Since(st.UpdatedAt); age > maxAge {
		return fmt.Errorf("status is %s old", age.Round(time.Second))
	}
	switch st.State {
	case StateReady, StateExternal, StateRemoved:
		return nil
	}
	return fmt.Errorf("%s: %s", st.State, st.Message)
}

// readOwned reports whether file exists and starts with Marker. A symlink (a
// masked or linked unit) is never ours.
func readOwned(file string) (owned, exists bool, err error) {
	info, err := os.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if !info.Mode().IsRegular() {
		return false, true, nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return false, true, err
	}
	return strings.HasPrefix(string(b), Marker), true, nil
}

func removeOwned(file string) error {
	owned, exists, err := readOwned(file)
	if err != nil || !exists || !owned {
		return err
	}
	return os.Remove(file)
}

func sameContent(file, want string) bool {
	b, err := os.ReadFile(file)
	return err == nil && string(b) == want
}

func writeAtomic(file, body string, mode fs.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(file), ".kairon-tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.WriteString(body)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), file)
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"encoding/base64"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// ---- item 1: --file on vnc screenshot and session screenshot/cat/export ----

func TestFileFlagOnScreenshotCatExport(t *testing.T) {
	opts := &Options{Namespace: "default"}
	cases := []struct {
		name string
		cmd  *cobra.Command
		old  string
	}{
		{"vnc screenshot", newVNCScreenshotCmd(opts), "output"},
		{"session screenshot", newSessionScreenshotCmd(opts), "output"},
		{"session cat", newSessionCatCmd(opts), "out"},
		{"session export", newSessionExportCmd(opts), "out"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.cmd.Flags().Lookup("file") == nil {
				t.Fatal("--file missing")
			}
			if f := c.cmd.Flags().Lookup(c.old); f == nil || !f.Hidden || f.Shorthand != "o" {
				t.Fatalf("--%s must stay as a hidden -o alias: %+v", c.old, f)
			}
			var errBuf strings.Builder
			c.cmd.SetErr(&errBuf)
			if err := c.cmd.ParseFlags([]string{"--file", "a"}); err != nil || errBuf.Len() != 0 {
				t.Fatalf("--file: %v %q", err, errBuf.String())
			}
			for _, arg := range []string{"-o", "--" + c.old} {
				errBuf.Reset()
				if err := c.cmd.ParseFlags([]string{arg, "b"}); err != nil {
					t.Fatal(err)
				}
				if got := c.cmd.Flags().Lookup("file").Value.String(); got != "b" {
					t.Fatalf("%s did not set --file, got %q", arg, got)
				}
				w := errBuf.String()
				if strings.Count(w, "\n") != 1 || !strings.Contains(w, "deprecated") || !strings.Contains(w, "--file") {
					t.Fatalf("%s: want a one-line deprecation warning, got %q", arg, w)
				}
			}
		})
	}
}

func TestSessionCatWritesFileWithFileAndDeprecatedOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"content_base64":"` + base64.StdEncoding.EncodeToString([]byte("hello")) + `","mode":420}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("KAIRON_UI_URL", srv.URL)
	t.Setenv("KAIRON_UI_TOKEN", "tok")
	dir := t.TempDir()
	for _, flagName := range []string{"--file", "--out", "-o"} {
		path := filepath.Join(dir, strings.TrimLeft(flagName, "-")+".txt")
		out, err := runRoot(t, "session", "cat", "demo", "/etc/x", flagName, path)
		if err != nil {
			t.Fatalf("%s: %v\n%s", flagName, err, out)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != "hello" {
			t.Fatalf("%s: file = %q, %v", flagName, b, err)
		}
		if dep := strings.Contains(out, "deprecated"); dep != (flagName != "--file") {
			t.Fatalf("%s: deprecation warning = %v, output %q", flagName, dep, out)
		}
	}
}

// ---- item 2: tables use tabwriter, not raw tabs ----

func TestDRTablesAreAligned(t *testing.T) {
	plans := []model.MachineProtectionPlan{
		{Metadata: model.ObjectMeta{Name: "a"}, Spec: model.MachineProtectionPlanSpec{Role: "Primary"}},
		{Metadata: model.ObjectMeta{Name: "longer-plan-name"}, Spec: model.MachineProtectionPlanSpec{Role: "Secondary"}},
	}
	var b strings.Builder
	printProtectionPlans(&b, plans)
	if strings.Contains(b.String(), "\t") {
		t.Fatalf("dr list must not print raw tabs:\n%q", b.String())
	}
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 3 || strings.Index(lines[0], "ROLE") != strings.Index(lines[2], "Secondary") {
		t.Fatalf("columns not aligned:\n%s", b.String())
	}

	var st strings.Builder
	printProtectionStatus(&st, plans[1])
	if strings.Contains(st.String(), "\t") {
		t.Fatalf("dr status must not print raw tabs:\n%q", st.String())
	}
	if !strings.Contains(st.String(), "Plan:") || !strings.Contains(st.String(), "Machines:") {
		t.Fatalf("dr status lost content:\n%s", st.String())
	}
}

func TestMachineSetTablesHaveNoRawTabs(t *testing.T) {
	ms, _, _ := rolledOutMachineSet()
	kc, _ := newMachineSetStore(t, ms)
	var h, s strings.Builder
	if err := machineSetHistory(context.Background(), kc, "prod", "web", &h); err != nil {
		t.Fatal(err)
	}
	if err := machineSetStatus(context.Background(), kc, "prod", "web", &s, time.Now()); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{"history": h.String(), "status": s.String()} {
		if strings.Contains(out, "\t") || !strings.Contains(out, "NAME  ") {
			t.Fatalf("machineset %s must be a space-aligned table:\n%q", name, out)
		}
	}
}

// ---- item 3: --wait on disk attach|detach and nic add|remove ----

// hotplugAPI serves one Machine. A PATCH flips it to the settled state; the
// settled state becomes visible after the next `lag` GETs.
type hotplugAPI struct {
	mu      sync.Mutex
	before  string
	after   string
	patched bool
	lag     int
	gets    int
	patches int
}

func (h *hotplugAPI) start(t *testing.T) *kube.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		switch {
		case r.Method == http.MethodPatch:
			h.patched = true
			h.patches++
			_, _ = w.Write([]byte(`{}`))
		case strings.Contains(r.URL.Path, "/persistentvolumeclaims/"):
			_, _ = w.Write([]byte(`{"metadata":{"name":"pvc"}}`))
		default:
			h.gets++
			if h.patched {
				if h.lag > 0 {
					h.lag--
				} else {
					_, _ = w.Write([]byte(h.after))
					return
				}
			}
			_, _ = w.Write([]byte(h.before))
		}
	}))
	t.Cleanup(srv.Close)
	old := hotplugPollInterval
	hotplugPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { hotplugPollInterval = old })
	return &kube.Client{BaseURL: srv.URL, HTTP: srv.Client()}
}

const hpBase = `{"metadata":{"name":"web-1","namespace":"default","uid":"u-1"},"spec":{"disks":[{"name":"data","claimName":"data-pvc"}],"network":{"mode":"tap","extraInterfaces":[{"name":"eth1","bridge":"br1"}]}},`

func TestDiskWaitAttachAndDetach(t *testing.T) {
	attach := &hotplugAPI{
		before: hpBase + `"status":{"phase":"Running","attachedDisks":["data"]}}`,
		after:  hpBase + `"status":{"phase":"Running","attachedDisks":["data","extra"]}}`,
		lag:    2,
	}
	kc := attach.start(t)
	cmdDisk(context.Background(), kc, []string{"attach", "web-1", "extra", "--claim", "pvc", "--wait", "--timeout", "5s"})
	if attach.patches != 1 || attach.gets < 3 {
		t.Fatalf("attach --wait must patch once and poll until settled: patches=%d gets=%d", attach.patches, attach.gets)
	}

	detach := &hotplugAPI{
		before: hpBase + `"status":{"phase":"Running","attachedDisks":["data"]}}`,
		after:  hpBase + `"status":{"phase":"Running"}}`,
		lag:    1,
	}
	kc = detach.start(t)
	cmdDisk(context.Background(), kc, []string{"detach", "web-1", "data", "--wait"})
	if detach.patches != 1 || detach.gets < 3 {
		t.Fatalf("detach --wait: patches=%d gets=%d", detach.patches, detach.gets)
	}
}

func TestNICWaitAddAndRemove(t *testing.T) {
	macAdd := model.ExtraInterfaceMAC("u-1", model.ExtraInterface{Name: "eth2"})
	add := &hotplugAPI{
		before: hpBase + `"status":{"phase":"Running"}}`,
		after:  hpBase + `"status":{"phase":"Running","attachedInterfaces":[{"name":"eth2","bridge":"br2","mac":"` + macAdd + `"}]}}`,
		lag:    1,
	}
	kc := add.start(t)
	cmdNIC(context.Background(), kc, []string{"add", "web-1", "eth2", "--bridge", "br2", "--wait"})
	if add.patches != 1 || add.gets < 3 {
		t.Fatalf("nic add --wait: patches=%d gets=%d", add.patches, add.gets)
	}

	macRm := model.ExtraInterfaceMAC("u-1", model.ExtraInterface{Name: "eth1"})
	rm := &hotplugAPI{
		before: hpBase + `"status":{"phase":"Running","attachedInterfaces":[{"name":"eth1","bridge":"br1","mac":"` + macRm + `"}]}}`,
		after:  hpBase + `"status":{"phase":"Running"}}`,
		lag:    1,
	}
	kc = rm.start(t)
	cmdNIC(context.Background(), kc, []string{"remove", "web-1", "eth1", "--wait", "--timeout", "5s"})
	if rm.patches != 1 || rm.gets < 3 {
		t.Fatalf("nic remove --wait: patches=%d gets=%d", rm.patches, rm.gets)
	}
}

func TestHotplugWithoutWaitDoesNotPoll(t *testing.T) {
	api := &hotplugAPI{
		before: hpBase + `"status":{"phase":"Running","attachedDisks":["data"]}}`,
		after:  hpBase + `"status":{"phase":"Running"}}`,
	}
	kc := api.start(t)
	cmdDisk(context.Background(), kc, []string{"detach", "web-1", "data"})
	if api.gets != 1 || api.patches != 1 {
		t.Fatalf("without --wait: one GET and one PATCH, got gets=%d patches=%d", api.gets, api.patches)
	}
}

func TestWaitHotplugTimesOutWithError(t *testing.T) {
	api := &hotplugAPI{before: hpBase + `"status":{"phase":"Stopped"}}`, after: hpBase + `"status":{"phase":"Stopped"}}`}
	kc := api.start(t)
	start := time.Now()
	err := waitHotplug(context.Background(), kc, "default", "web-1", "disk", "extra", "", "attach", true, 80*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "did not show it within") || !strings.Contains(err.Error(), "extra") {
		t.Fatalf("want a timeout error, got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("did not honour the timeout")
	}
}

func TestHotplugWaitFlagValidation(t *testing.T) {
	parse := func(args ...string) *flag.FlagSet {
		fs := flag.NewFlagSet("x", flag.ContinueOnError)
		fs.Bool("wait", false, "")
		fs.Duration("timeout", 2*time.Minute, "")
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		return fs
	}
	if err := hotplugWaitFlags(parse("--wait"), true, false, false); err != nil {
		t.Fatal(err)
	}
	if err := hotplugWaitFlags(parse(), false, false, false); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"wait+dry-run":    hotplugWaitFlags(parse("--wait"), true, true, false),
		"wait+list":       hotplugWaitFlags(parse("--wait"), true, false, true),
		"timeout-no-wait": hotplugWaitFlags(parse("--timeout", "1s"), false, false, false),
	} {
		if err == nil {
			t.Fatalf("%s must be rejected", name)
		}
	}
}

func TestHotplugTimeoutMustBePositive(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	fs.Bool("wait", false, "")
	fs.Duration("timeout", 2*time.Minute, "")
	if err := fs.Parse([]string{"--wait", "--timeout", "0s"}); err != nil {
		t.Fatal(err)
	}
	if err := hotplugWaitFlags(fs, true, false, false); err == nil || !strings.Contains(err.Error(), "greater than 0") {
		t.Fatalf("--wait --timeout 0s must be rejected, got %v", err)
	}
}

func TestDiskNICHelpListsFlags(t *testing.T) {
	root := NewRootCmd(&Options{Namespace: "default"})
	for verb, flags := range map[string][]string{
		"disk": {"--claim", "--wait", "--timeout", "--dry-run"},
		"nic":  {"--bridge", "--mac", "--wait", "--timeout", "--dry-run"},
	} {
		c, _, err := root.Find([]string{verb})
		if err != nil || c == nil {
			t.Fatalf("%s: %v", verb, err)
		}
		u := c.UsageString()
		for _, f := range flags {
			if !strings.Contains(u, f) {
				t.Errorf("%s --help does not list %s:\n%s", verb, f, u)
			}
		}
	}
}

func TestHotplugNameFlagGetsHint(t *testing.T) {
	_, _, err := hotplugNameArg("disk", "attach", []string{"--name", "d1"})
	if err == nil || !strings.Contains(err.Error(), "positional") || !strings.Contains(err.Error(), "--claim PVC") {
		t.Fatalf("hint missing: %v", err)
	}
	if n, rest, err := hotplugNameArg("nic", "add", []string{"n1", "--bridge", "br0"}); err != nil || n != "n1" || len(rest) != 2 {
		t.Fatalf("plain name broke: %q %v %v", n, rest, err)
	}
}

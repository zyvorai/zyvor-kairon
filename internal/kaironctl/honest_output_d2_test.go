// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"helm.sh/helm/v3/pkg/release"

	"github.com/zyvorai/kairon/internal/model"
)

// honestServer serves one Machine named web at GET .../machines/web and records
// every non-GET request as "METHOD path".
type honestServer struct {
	mu      sync.Mutex
	writes  []string
	machine string
	srv     *httptest.Server
}

func newHonestServer(t *testing.T, machine string) *honestServer {
	t.Helper()
	h := &honestServer{machine: machine}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			h.mu.Lock()
			h.writes = append(h.writes, r.Method+" "+r.URL.Path)
			h.mu.Unlock()
			_, _ = io.Copy(io.Discard, r.Body)
			_, _ = io.WriteString(w, h.machine)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/machines/web"):
			_, _ = io.WriteString(w, h.machine)
		case strings.HasSuffix(r.URL.Path, "/machinesnapshotschedules/nightly"):
			_, _ = io.WriteString(w, `{"metadata":{"name":"nightly"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(h.srv.Close)
	clearKubeEnv(t)
	t.Setenv("KAIRON_KUBE_URL", h.srv.URL)
	return h
}

func (h *honestServer) wrote() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.writes...)
}

const runningAgentMachine = `{"metadata":{"name":"web","namespace":"default","resourceVersion":"3"},"spec":{"powerState":"Running","guestAgent":{"enabled":true},"cdroms":[{"name":"install","imageRef":"iso"}]},"status":{"phase":"Running"}}`

func TestHotplugRequestedWording(t *testing.T) {
	got := hotplugRequested("disk", "web", "data", "attach")
	for _, want := range []string{"attach requested", "kaironctl disk list web"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "live") || strings.Contains(got, "attached (") {
		t.Errorf("%q still claims it is done", got)
	}
	if got := hotplugRequested("nic", "web", "eth1", "add"); !strings.Contains(got, "kaironctl nic list web") || !strings.Contains(got, "add requested") {
		t.Errorf("nic: %q", got)
	}
}

func TestCdromInsertURLNeedsSHA256UpFront(t *testing.T) {
	h := newHonestServer(t, runningAgentMachine)
	_, err := runRoot(t, "cdrom", "insert", "web", "x", "--url", "http://example.com/a.iso")
	if err == nil || !strings.Contains(err.Error(), "--sha256") {
		t.Fatalf("want --sha256 error, got %v", err)
	}
	if len(h.wrote()) != 0 {
		t.Fatalf("wrote before validating: %v", h.wrote())
	}
}

func TestCdromEjectSaysRequested(t *testing.T) {
	h := newHonestServer(t, runningAgentMachine)
	out := captureStdout(t, func() {
		if _, err := runRoot(t, "cdrom", "eject", "web", "install"); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "eject requested") || strings.Contains(out, " ejected") {
		t.Fatalf("output %q", out)
	}
	if len(h.wrote()) != 1 {
		t.Fatalf("writes %v", h.wrote())
	}
}

func TestTriggerSaysRequestedAndPointsAtStatus(t *testing.T) {
	newHonestServer(t, runningAgentMachine)
	out := captureStdout(t, func() {
		if _, err := runRoot(t, "trigger", "snapshotschedule", "nightly"); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "requested") || !strings.Contains(out, "kaironctl get snapshotschedule nightly") {
		t.Fatalf("output %q", out)
	}
}

func TestSoftRebootChecks(t *testing.T) {
	for name, tc := range map[string]struct {
		machine string
		want    string
	}{
		"stopped":  {`{"metadata":{"name":"web"},"spec":{"powerState":"Stopped","guestAgent":{"enabled":true}}}`, "needs Running"},
		"no agent": {`{"metadata":{"name":"web"},"spec":{"powerState":"Running"}}`, "guest agent"},
	} {
		t.Run(name, func(t *testing.T) {
			newHonestServer(t, tc.machine)
			ui := newUIPostCounter(t)
			_, err := runRootNS(t, "-n", "default", "soft-reboot", "web")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
			if ui.count() != 0 {
				t.Fatal("soft-reboot POSTed despite the pre-check failing")
			}
		})
	}
}

func TestSoftRebootDryRunAndRequested(t *testing.T) {
	newHonestServer(t, runningAgentMachine)
	ui := newUIPostCounter(t)
	out := captureStdout(t, func() {
		if _, err := runRootNS(t, "-n", "default", "soft-reboot", "web", "--dry-run"); err != nil {
			t.Error(err)
		}
	})
	if ui.count() != 0 || !strings.Contains(out, "would be requested") {
		t.Fatalf("dry-run: posts=%d out=%q", ui.count(), out)
	}
	out = captureStdout(t, func() {
		if _, err := runRootNS(t, "-n", "default", "soft-reboot", "web"); err != nil {
			t.Error(err)
		}
	})
	if ui.count() != 1 || !strings.Contains(out, "soft-reboot requested") || strings.Contains(out, "is rebooting") {
		t.Fatalf("posts=%d out=%q", ui.count(), out)
	}
}

type uiPostCounter struct {
	mu sync.Mutex
	n  int
}

func (c *uiPostCounter) count() int { c.mu.Lock(); defer c.mu.Unlock(); return c.n }

func newUIPostCounter(t *testing.T) *uiPostCounter {
	t.Helper()
	c := &uiPostCounter{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			c.mu.Lock()
			c.n++
			c.mu.Unlock()
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("KAIRON_UI_URL", srv.URL)
	t.Setenv("KAIRON_UI_TOKEN", "tok")
	return c
}

func TestHibernateRefusesStoppedMachine(t *testing.T) {
	for _, s := range []string{"Stopped", "Halted"} {
		err := hibernateCheck(model.Machine{Metadata: model.ObjectMeta{Name: "web"}, Spec: model.MachineSpec{PowerState: s}})
		if err == nil || !strings.Contains(err.Error(), "start it first") {
			t.Errorf("%s: %v", s, err)
		}
	}
	if err := hibernateCheck(model.Machine{Spec: model.MachineSpec{PowerState: "Running"}}); err != nil {
		t.Errorf("Running: %v", err)
	}
}

func TestUpgradeDryRunDoesNotClaimCompletion(t *testing.T) {
	old := sdkInstallFn
	defer func() { sdkInstallFn = old }()
	sdkInstallFn = func(h *helmInstallOpts, upgradeOnly bool) (*release.Release, error) {
		return &release.Release{Manifest: "kind: Namespace\n"}, nil
	}
	h := &helmInstallOpts{ReleaseName: "kairon", Namespace: "kairon-system", Chart: embeddedChartSentinel, DryRun: true}
	out := captureStdout(t, func() {
		if err := runHelmInstall(context.Background(), h, true); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "dry run: no changes applied") || strings.Contains(out, "complete") || strings.Contains(out, "selftest") {
		t.Fatalf("output %q", out)
	}
}

func TestRollbackRevisionAndDryRun(t *testing.T) {
	old := rollbackFn
	defer func() { rollbackFn = old }()
	var gotRev int
	rollbackFn = func(ref *releaseRef, revision int, wait bool, timeout time.Duration, dryRun bool) error {
		gotRev = revision
		return nil
	}
	for _, bad := range []string{"2abc", "0", "x"} {
		if _, err := runRoot(t, "rollback", bad); err == nil || !strings.Contains(err.Error(), "positive integer") {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
	out, err := runRoot(t, "rollback", "2", "--dry-run")
	if err != nil || gotRev != 2 {
		t.Fatalf("err=%v rev=%d", err, gotRev)
	}
	if !strings.Contains(out, "dry run: would roll back to revision 2 (nothing changed)") || strings.Contains(out, "Rolled") {
		t.Fatalf("output %q", out)
	}
}

func TestVNCChecks(t *testing.T) {
	if err := vncMachineCheck(model.Machine{Metadata: model.ObjectMeta{Name: "web"}, Status: model.MachineStatus{Phase: "Stopped"}}); err == nil || !strings.Contains(err.Error(), "kaironctl status") {
		t.Fatalf("stopped: %v", err)
	}
	if err := vncMachineCheck(model.Machine{Status: model.MachineStatus{Phase: "Running"}}); err != nil {
		t.Fatal(err)
	}
	for addr, warn := range map[string]bool{"127.0.0.1": false, "::1": false, "localhost": false, "0.0.0.0": true, "192.168.1.5": true, "myhost": true} {
		if got := vncAddressWarning(addr); (got != "") != warn {
			t.Errorf("%s: warning %q", addr, got)
		}
	}
}

func TestVNCAndUIFailFastWithHint(t *testing.T) {
	newHonestServer(t, runningAgentMachine)
	_, err := runRoot(t, "vnc", "missing", "--proxy-only")
	if err == nil || !strings.Contains(err.Error(), "kaironctl status") {
		t.Fatalf("vnc: %v", err)
	}
	_, err = runRoot(t, "ui", "--no-open")
	if err == nil || !strings.Contains(err.Error(), "kaironctl status") || !strings.Contains(err.Error(), "kairon-ui") {
		t.Fatalf("ui: %v", err)
	}
}

func TestFreezeNoWaitDoesNotClaimFrozen(t *testing.T) {
	h := newHonestServer(t, runningAgentMachine)
	out := captureStdout(t, func() {
		if _, err := runRootNS(t, "-n", "default", "freeze", "web", "--no-wait"); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "freeze requested; kairon-node will confirm") || strings.Contains(out, "frozen (") {
		t.Fatalf("freeze: %q", out)
	}
	frozen := strings.Replace(runningAgentMachine, `"resourceVersion":"3"`, `"resourceVersion":"3","annotations":{"kairon.zyvor.dev/fs-frozen-until":"2099-01-01T00:00:00Z"}`, 1)
	h.machine = frozen
	out = captureStdout(t, func() {
		if _, err := runRootNS(t, "-n", "default", "unfreeze", "web", "--no-wait"); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "unfreeze requested; kairon-node will confirm") || strings.Contains(out, "thawed") {
		t.Fatalf("unfreeze: %q", out)
	}
}

func TestNetworkStatusFailsWhenNotAttached(t *testing.T) {
	notAttached := `{"metadata":{"name":"web","namespace":"default"},"spec":{},"status":{"phase":"Running","network":{"dataplane":{"mode":"ebpf","attached":false}}}}`
	newHonestServer(t, notAttached)
	var err error
	out := captureStdout(t, func() { _, err = runRoot(t, "network", "status", "web", "-n", "default") })
	if err == nil || !strings.Contains(err.Error(), "not attached") || strings.Contains(out, "complete") {
		t.Fatalf("err=%v out=%q", err, out)
	}
	attached := strings.Replace(notAttached, `"attached":false`, `"attached":true`, 1)
	newHonestServer(t, attached)
	out = captureStdout(t, func() { _, err = runRoot(t, "network", "status", "web", "-n", "default") })
	if err != nil || strings.Contains(out, "complete") {
		t.Fatalf("attached: err=%v out=%q", err, out)
	}
}

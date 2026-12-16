// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// routeAPI serves canned bodies by URL path (exact match); any other path is a 404 Status.
func routeAPI(t *testing.T, routes map[string]string) *kube.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, ok := routes[r.URL.Path]; ok && r.Method == http.MethodGet {
			_, _ = w.Write([]byte(body))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"kind":"Status","status":"Failure","message":"not found","reason":"NotFound","code":404}`))
	}))
	t.Cleanup(srv.Close)
	return &kube.Client{BaseURL: srv.URL, HTTP: srv.Client()}
}

func TestHotplugCausePicksNewestMatchingWarning(t *testing.T) {
	m := model.Machine{Spec: model.MachineSpec{Disks: []model.MachineDisk{{Name: "extra", ClaimName: "extra-pvc"}}}}
	t0 := time.Now()
	evs := []model.Event{
		{Type: "Warning", Reason: "RuntimeConfigFailed", Message: `CSI driver "hostpath.csi.k8s.io" is neither Kairon's own nor on this node's third-party allowlist`, LastTimestamp: t0.Add(-time.Minute)},
		{Type: "Warning", Reason: "VolumeNotBound", Message: "PersistentVolumeClaim extra-pvc is not Bound yet", LastTimestamp: t0},
		{Type: "Normal", Reason: "Scheduled", Message: "extra", LastTimestamp: t0.Add(time.Hour)},
		{Type: "Warning", Reason: "Other", Message: "unrelated", LastTimestamp: t0.Add(time.Hour)},
	}
	got := hotplugCause(m, evs, "extra")
	if !strings.HasPrefix(got, "VolumeNotBound: ") || !strings.Contains(got, "not Bound yet") {
		t.Fatalf("want the newest matching warning, got %q", got)
	}
	if got := hotplugCause(m, evs[:1], "extra"); !strings.Contains(got, "RuntimeConfigFailed") || !strings.Contains(got, "third-party allowlist") {
		t.Fatalf("runtime-config failure not reported: %q", got)
	}
	m.Status.Conditions = []model.Condition{{Type: "Ready", Status: "False", Reason: "DiskPending", Message: "disk extra waits"}}
	if got := hotplugCause(m, nil, "extra"); got != "DiskPending: disk extra waits" {
		t.Fatalf("condition fallback: %q", got)
	}
	if got := hotplugCause(model.Machine{}, nil, "extra"); got != "" {
		t.Fatalf("no cause expected, got %q", got)
	}
}

func TestWaitHotplugTimeoutNamesTheMachinesReason(t *testing.T) {
	machine := `{"metadata":{"name":"web-1","namespace":"default"},"spec":{"disks":[{"name":"extra","claimName":"extra-pvc"}]},"status":{"phase":"Running"}}`
	events := `{"items":[{"type":"Warning","reason":"RuntimeConfigFailed","message":"CSI driver \"hostpath.csi.k8s.io\" is neither Kairon's own nor on this node's third-party allowlist","lastTimestamp":"2026-01-01T00:00:00Z"}]}`
	kc := routeAPI(t, map[string]string{
		"/apis/kairon.zyvor.dev/v1/namespaces/default/machines/web-1": machine,
		"/api/v1/namespaces/default/events":                           events,
	})
	old := hotplugPollInterval
	hotplugPollInterval = 5 * time.Millisecond
	defer func() { hotplugPollInterval = old }()
	err := waitHotplug(context.Background(), kc, "default", "web-1", "disk", "extra", "", "attach", true, 50*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "did not show it within") || !strings.Contains(err.Error(), "RuntimeConfigFailed") || !strings.Contains(err.Error(), "third-party allowlist") {
		t.Fatalf("timeout error must carry the machine's reason, got %v", err)
	}
}

func TestDetachOfADiskThatWasNeverAttachedSaysSo(t *testing.T) {
	api := &hotplugAPI{
		before: hpBase + `"status":{"phase":"Stopped"}}`,
		after:  hpBase + `"status":{"phase":"Stopped"}}`,
	}
	kc := api.start(t)
	out := captureStdout(t, func() {
		cmdDisk(context.Background(), kc, []string{"detach", "web-1", "data", "--wait"})
	})
	if !strings.Contains(out, "was not attached") || !strings.Contains(out, "nothing to detach") || strings.Contains(out, "detached\n") {
		t.Fatalf("detach of a never-attached disk: %q", out)
	}
	if api.patches != 1 || api.gets != 1 {
		t.Fatalf("spec is still cleaned up, without polling: patches=%d gets=%d", api.patches, api.gets)
	}
}

func TestRemoveOfANICThatWasNeverAttachedSaysSo(t *testing.T) {
	api := &hotplugAPI{
		before: hpBase + `"status":{"phase":"Stopped"}}`,
		after:  hpBase + `"status":{"phase":"Stopped"}}`,
	}
	kc := api.start(t)
	out := captureStdout(t, func() {
		cmdNIC(context.Background(), kc, []string{"remove", "web-1", "eth1"})
	})
	if !strings.Contains(out, "was not attached") || !strings.Contains(out, "nothing to detach") {
		t.Fatalf("nic remove of a never-attached interface: %q", out)
	}
}

func TestSnapshotRefusalNamesANextStep(t *testing.T) {
	why := snapshotRefusal(model.Machine{Metadata: model.ObjectMeta{Name: "db"}})
	for _, want := range []string{"no PVC-backed spec.volumes", "kaironctl volumes db", "kaironctl backup create db"} {
		if !strings.Contains(why, want) {
			t.Errorf("refusal %q lacks %q", why, want)
		}
	}
}

func TestRequireSnapshot(t *testing.T) {
	kc := routeAPI(t, map[string]string{
		"/apis/kairon.zyvor.dev/v1/namespaces/default/machinesnapshots/snap-1": `{"metadata":{"name":"snap-1"}}`,
	})
	if err := requireSnapshot(context.Background(), kc, "default", "snap-1"); err != nil {
		t.Fatalf("existing snapshot: %v", err)
	}
	err := requireSnapshot(context.Background(), kc, "default", "nope")
	if err == nil || !strings.Contains(err.Error(), "MachineSnapshot default/nope not found") || !strings.Contains(err.Error(), "kaironctl get snapshots") {
		t.Fatalf("missing snapshot: %v", err)
	}
	if err := requireSnapshot(context.Background(), nil, "default", "x"); err != nil {
		t.Fatalf("no client must skip the check: %v", err)
	}
}

func TestSnapshotAndRestoreHelp(t *testing.T) {
	root := NewRootCmd(nil)
	snap, _, _ := root.Find([]string{"snapshot"})
	rest, _, _ := root.Find([]string{"restore"})
	if !strings.Contains(rest.Use, "SNAPSHOT") {
		t.Errorf("restore usage lacks SNAPSHOT: %q", rest.Use)
	}
	for _, c := range []string{snap.Long, rest.Long} {
		if strings.Count(c, "\nFlags:") != 1 || !strings.Contains(c, "not cobra") {
			t.Errorf("legacy help must list flags once and explain why: %q", c)
		}
	}
	for _, want := range []string{"kaironctl get snapshots", "kaironctl delete snapshot NAME"} {
		if !strings.Contains(snap.Long, want) {
			t.Errorf("snapshot help lacks %q", want)
		}
	}
}

func TestNotFoundHintMatchesTheKind(t *testing.T) {
	cases := map[string]string{
		`machinesnapshots.kairon.zyvor.dev "x" not found`:      "kaironctl get machinesnapshots",
		`machinemigrations.kairon.zyvor.dev "x" not found`:     "kaironctl get machinemigrations",
		`machines.kairon.zyvor.dev "x" not found`:              "kaironctl get machines",
		`persistentvolumeclaims "x" not found`:                 "kaironctl get machines",
		`machinebackuprestores.kairon.zyvor.dev "x" not found`: "kaironctl get machinebackuprestores",
	}
	for msg, want := range cases {
		if got := apiErrorHint(404, msg); !strings.Contains(got, want+"`") {
			t.Errorf("%q: hint %q lacks %q", msg, got, want)
		}
	}
}

func TestRequireTargetNode(t *testing.T) {
	kc := routeAPI(t, map[string]string{
		"/api/v1/nodes": `{"items":[{"metadata":{"name":"w2"}},{"metadata":{"name":"w1"}}]}`,
	})
	ctx := context.Background()
	if err := requireTargetNode(ctx, kc, ""); err != nil {
		t.Fatalf("empty target: %v", err)
	}
	if err := requireTargetNode(ctx, kc, "w1"); err != nil {
		t.Fatalf("known node: %v", err)
	}
	err := requireTargetNode(ctx, kc, "ghost")
	if err == nil || !strings.Contains(err.Error(), `"ghost" is not a node`) || !strings.Contains(err.Error(), "nodes: w1, w2") {
		t.Fatalf("unknown node: %v", err)
	}
}

func TestMigrateRejectsUnknownTargetNodeEvenWithDryRun(t *testing.T) {
	kc, calls := recordingAPI(t, testMachineJSON) // the recorder answers /api/v1/nodes with a bare object: no nodes
	err := requireTargetNode(context.Background(), kc, "ghost")
	if err == nil {
		t.Fatal("want an error for a node the cluster does not have")
	}
	for _, c := range calls() {
		if c.method != http.MethodGet {
			t.Fatalf("the check must not mutate: %+v", c)
		}
	}
}

func TestMigrationColumns(t *testing.T) {
	m := model.MachineMigration{Spec: model.MachineMigrationSpec{MachineName: "web", Strategy: "live", TargetNode: "w2"}}
	if s, src, tgt := migrationColumns(m, "w1"); s != "live" || src != "w1" || tgt != "w2" {
		t.Errorf("pending migration: %q %q %q", s, src, tgt)
	}
	m.Status = model.MachineMigrationStatus{Phase: "Succeeded", EffectiveStrategy: "cold", SourceNode: "w1", TargetNode: "w3"}
	if s, src, tgt := migrationColumns(m, "w3"); s != "cold" || src != "w1" || tgt != "w3" {
		t.Errorf("status wins: %q %q %q", s, src, tgt)
	}
	m.Status.SourceNode = ""
	if _, src, _ := migrationColumns(m, "w3"); src != "" {
		t.Errorf("a finished migration must not claim the machine's new node as source: %q", src)
	}
}

func TestRenderMigrationIsReadable(t *testing.T) {
	m := model.MachineMigration{
		Metadata: model.ObjectMeta{Name: "mig-1", Namespace: "default"},
		Spec:     model.MachineMigrationSpec{MachineName: "web", Strategy: "auto"},
		Status:   model.MachineMigrationStatus{Phase: "Blocked", Message: "no migration target available: there is no node other than source node w1"},
	}
	out := renderMigration(m, "w1")
	for _, want := range []string{"Name:", "mig-1", "Machine:", "web", "Phase:", "Blocked", "Message:", "no migration target available", "Source node:", "w1", "Target request", "scheduler chooses", "kaironctl migrate web"} {
		if !strings.Contains(out, want) {
			t.Errorf("describe lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "{") || strings.Contains(out, `"spec"`) {
		t.Errorf("describe must not print raw JSON:\n%s", out)
	}
}

func TestWatchMigrationStartReportsBlocked(t *testing.T) {
	var mu sync.Mutex
	gets := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gets++
		n := gets
		mu.Unlock()
		if n < 2 {
			_, _ = w.Write([]byte(`{"metadata":{"name":"m1"},"status":{}}`))
			return
		}
		_, _ = w.Write([]byte(`{"metadata":{"name":"m1"},"status":{"phase":"Blocked","message":"migration needs a second Ready, schedulable node"}}`))
	}))
	defer srv.Close()
	kc := &kube.Client{BaseURL: srv.URL, HTTP: srv.Client()}
	oldW, oldI := migrateWatchWindow, migrateWatchInterval
	migrateWatchWindow, migrateWatchInterval = time.Second, 5*time.Millisecond
	defer func() { migrateWatchWindow, migrateWatchInterval = oldW, oldI }()
	got := watchMigrationStart(context.Background(), kc, "default", "m1")
	if !strings.Contains(got, "m1 is Blocked: migration needs a second Ready") {
		t.Fatalf("got %q", got)
	}
}

func TestWatchMigrationStartIsBoundedWhenNothingHappens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"metadata":{"name":"m1"},"status":{"phase":"Running"}}`))
	}))
	defer srv.Close()
	kc := &kube.Client{BaseURL: srv.URL, HTTP: srv.Client()}
	oldW, oldI := migrateWatchWindow, migrateWatchInterval
	migrateWatchWindow, migrateWatchInterval = 60*time.Millisecond, 10*time.Millisecond
	defer func() { migrateWatchWindow, migrateWatchInterval = oldW, oldI }()
	start := time.Now()
	if got := watchMigrationStart(context.Background(), kc, "default", "m1"); got != "" {
		t.Fatalf("a running migration has nothing to report, got %q", got)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("watch is not bounded")
	}
}

func TestActiveBackupRestoreAndFriendlyMessage(t *testing.T) {
	running := model.MachineBackupRestore{Metadata: model.ObjectMeta{Name: "r1"}, Spec: model.MachineBackupRestoreSpec{BackupName: "b1", MachineName: "web"}, Status: model.MachineBackupRestoreStatus{Phase: "Running"}}
	done := model.MachineBackupRestore{Metadata: model.ObjectMeta{Name: "r0"}, Spec: model.MachineBackupRestoreSpec{BackupName: "b1"}, Status: model.MachineBackupRestoreStatus{Phase: model.BackupSucceeded}}
	if got := activeBackupRestore([]model.MachineBackupRestore{done}, "b1", "web"); got != "" {
		t.Errorf("finished restore blocks: %q", got)
	}
	if got := activeBackupRestore([]model.MachineBackupRestore{done, running}, "b1", "web"); !strings.Contains(got, "machinebackuprestore/r1 is already restoring backup b1") {
		t.Errorf("same backup: %q", got)
	}
	if got := activeBackupRestore([]model.MachineBackupRestore{running}, "b2", "web"); got == "" {
		t.Error("another backup into the same machine must be refused")
	}
	if got := activeBackupRestore([]model.MachineBackupRestore{running}, "b2", "db"); got != "" {
		t.Errorf("unrelated restore blocks: %q", got)
	}
	raw := `fluxvm POST /v1/vms/x/restore-backup: HTTP 409: restore-backup of "b1" is still running on VM x; poll GET /v1/vms/x/operations`
	if got := friendlyRestoreMessage(raw); strings.Contains(got, "HTTP 409") || !strings.Contains(got, "kaironctl get backuprestores") {
		t.Errorf("409 not translated: %q", got)
	}
	if got := friendlyRestoreMessage("disk copy failed"); got != "disk copy failed" {
		t.Errorf("other messages must pass through: %q", got)
	}
}

func TestBackupRestorePreflight(t *testing.T) {
	backup := `{"metadata":{"name":"b1","namespace":"default"},"spec":{"machineName":"web"}}`
	machine := func(power string) string {
		return `{"metadata":{"name":"web","namespace":"default"},"spec":{"powerState":"` + power + `"},"status":{"phase":"Running"}}`
	}
	routes := func(power, restores string) map[string]string {
		return map[string]string{
			"/apis/kairon.zyvor.dev/v1/namespaces/default/machinebackups/b1":     backup,
			"/apis/kairon.zyvor.dev/v1/namespaces/default/machinebackuprestores": restores,
			"/apis/kairon.zyvor.dev/v1/namespaces/default/machines/web":          machine(power),
		}
	}
	note, err := backupRestorePreflight(context.Background(), routeAPI(t, routes("Running", `{"items":[]}`)), "default", "b1", "")
	if err != nil || !strings.Contains(note, "not halted") || !strings.Contains(note, "kaironctl halt web") {
		t.Fatalf("running machine: note %q err %v", note, err)
	}
	note, err = backupRestorePreflight(context.Background(), routeAPI(t, routes("Halted", `{"items":[]}`)), "default", "b1", "")
	if err != nil || note != "" {
		t.Fatalf("halted machine needs no note: %q %v", note, err)
	}
	busy := `{"items":[{"metadata":{"name":"r1"},"spec":{"backupName":"b1"},"status":{"phase":"Running"}}]}`
	if _, err = backupRestorePreflight(context.Background(), routeAPI(t, routes("Halted", busy)), "default", "b1", ""); err == nil || !strings.Contains(err.Error(), "already restoring") {
		t.Fatalf("second restore: %v", err)
	}
	if _, err = backupRestorePreflight(context.Background(), routeAPI(t, map[string]string{}), "default", "nope", ""); err == nil || !strings.Contains(err.Error(), "MachineBackup default/nope not found") {
		t.Fatalf("unknown backup: %v", err)
	}
}

func TestEventsAcceptsAMachineName(t *testing.T) {
	evs := []eventSummary{{Object: "Machine/nc-a", Reason: "a"}, {Object: "Machine/other", Reason: "b"}, {Object: "MachineMigration/nc-a", Reason: "c"}, {Object: "Machine/xnc-a", Reason: "d"}}
	got := filterEventsByName(evs, "nc-a")
	if len(got) != 2 || got[0].Reason != "a" || got[1].Reason != "c" {
		t.Fatalf("filter: %+v", got)
	}
	if len(filterEventsByName(evs, "")) != 4 {
		t.Fatal("empty name must keep everything")
	}
	cmd := newEventsCmd(&Options{Namespace: "default"})
	if err := cmd.Args(cmd, []string{"nc-a"}); err != nil {
		t.Fatalf("one name must be accepted: %v", err)
	}
	if err := cmd.Args(cmd, []string{"a", "b"}); err == nil {
		t.Fatal("two names must be refused")
	}
}

func TestFreezeExplainsAnUnsupportedBackend(t *testing.T) {
	m := model.Machine{Metadata: model.ObjectMeta{Name: "fx"}, Spec: model.MachineSpec{Runtime: model.RuntimeSpec{Backend: "flux-vm"}}}
	err := noGuestAgentError(m, "frozen")
	if err == nil || !strings.Contains(err.Error(), "flux-vm backend, which has no guest agent") || !strings.Contains(err.Error(), "qemu or cloud-hypervisor") {
		t.Fatalf("flux-vm: %v", err)
	}
	m.Spec.Runtime.Backend = "qemu"
	err = noGuestAgentError(m, "frozen")
	if err == nil || strings.Contains(err.Error(), "backend, which has no") || !strings.Contains(err.Error(), "--guest-agent") {
		t.Fatalf("qemu: %v", err)
	}
	m.Spec.Runtime.Backend, m.Status.Backend = "auto", "flux-vm"
	if err = noGuestAgentError(m, "frozen"); !strings.Contains(err.Error(), "flux-vm backend") {
		t.Fatalf("status backend must win: %v", err)
	}
}

func TestCreateRejectsGuestAgentOnBackendsWithoutOne(t *testing.T) {
	for _, b := range []string{"flux-vm", "firecracker"} {
		err := validateBackendGuestAgent(b, true)
		if err == nil || !strings.Contains(err.Error(), "--guest-agent") || !strings.Contains(err.Error(), b) {
			t.Errorf("%s: %v", b, err)
		}
		if err := validateBackendGuestAgent(b, false); err != nil {
			t.Errorf("%s without --guest-agent: %v", b, err)
		}
	}
	for _, b := range []string{"qemu", "cloud-hypervisor", "auto", ""} {
		if err := validateBackendGuestAgent(b, true); err != nil {
			t.Errorf("%s must allow --guest-agent: %v", b, err)
		}
	}
	err := validateBackendNetwork("flux-vm", "user")
	if err == nil || !strings.Contains(err.Error(), "--network tap") || !strings.Contains(err.Error(), "--netns") {
		t.Errorf("network message must name tap and --netns: %v", err)
	}
}

func TestProbePortForward(t *testing.T) {
	old := portForwardDial
	defer func() { portForwardDial = old }()

	portForwardDial = func(context.Context, string, string, int) (net.Conn, error) {
		c, _ := net.Pipe()
		return c, nil
	}
	if err := probePortForward(context.Background(), "default", "web", 80, time.Second); err != nil {
		t.Fatalf("reachable: %v", err)
	}

	portForwardDial = func(context.Context, string, string, int) (net.Conn, error) {
		return nil, errors.New("HTTP 502: relay down")
	}
	err := probePortForward(context.Background(), "default", "web", 80, time.Second)
	if err == nil || !strings.Contains(err.Error(), "could not connect to default/web:80") || !strings.Contains(err.Error(), "relay down") {
		t.Fatalf("refused: %v", err)
	}

	portForwardDial = func(ctx context.Context, _, _ string, _ int) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	start := time.Now()
	err = probePortForward(context.Background(), "default", "web", 80, 50*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "no connection through kairon-ui within") || time.Since(start) > 2*time.Second {
		t.Fatalf("hang: %v", err)
	}
}

var _ = bytes.NewBuffer

func TestForkContextOutlastsWait(t *testing.T) {
	if got := forkContextTimeout(nil); got <= forkDefaultWait {
		t.Errorf("default: %s must exceed the default wait %s", got, forkDefaultWait)
	}
	if got := forkContextTimeout([]string{"web", "--wait", "5m"}); got != 5*time.Minute+30*time.Second {
		t.Errorf("--wait 5m: %s", got)
	}
	if got := forkContextTimeout([]string{"web", "--wait=90s"}); got != 2*time.Minute {
		t.Errorf("--wait=90s: %s", got)
	}
	if got := forkContextTimeout([]string{"web", "--no-wait"}); got != 30*time.Second {
		t.Errorf("--no-wait: %s", got)
	}
	ctx, cancel := legacyContext("fork MACHINE", []string{"web", "--wait", "5m"})
	defer cancel()
	if dl, _ := ctx.Deadline(); time.Until(dl) < 4*time.Minute {
		t.Errorf("legacyContext still applies the 30s deadline to fork: %s", time.Until(dl))
	}
}

func TestWaitForRunningReportsTheChildsRealFailure(t *testing.T) {
	kc := routeAPI(t, map[string]string{
		"/apis/kairon.zyvor.dev/v1/namespaces/default/machines/web-fork-1": `{"metadata":{"name":"web-fork-1"},"status":{"phase":"Error","message":"fork: HTTP 400: hypervisor control request 'snapshot_save' timed out"}}`,
	})
	err := waitForRunning(context.Background(), kc, "default", []string{"web-fork-1"}, 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "snapshot_save") || !strings.Contains(err.Error(), "kaironctl delete machine web-fork-1") || strings.Contains(err.Error(), "deadline exceeded") {
		t.Fatalf("got %v", err)
	}
}

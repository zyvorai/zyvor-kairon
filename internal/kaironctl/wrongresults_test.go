// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// wrServer starts a fake API server running h and points kaironctl at it.
func wrServer(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	clearKubeEnv(t)
	t.Setenv("KAIRON_KUBE_URL", srv.URL)
}

func wrClient(t *testing.T) *kube.Client {
	t.Helper()
	kc, err := newKubeClient()
	if err != nil {
		t.Fatal(err)
	}
	return kc
}

func TestConnectivityNothingProbedIsNotHealthy(t *testing.T) {
	wrServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/pods") {
			_, _ = io.WriteString(w, `{"items":[]}`)
			return
		}
		http.NotFound(w, r)
	})
	out, err := runRoot(t, "connectivity", "test", "-o", "json")
	if err == nil || !strings.Contains(err.Error(), "nothing was probed") {
		t.Fatalf("zero probed pods must fail, got err=%v\n%s", err, out)
	}
	if !strings.Contains(out, `"healthy": false`) {
		t.Fatalf("report must say unhealthy:\n%s", out)
	}
}

func TestConnectivityMachineWithNoPodsStillHealthyWhenMachineRuns(t *testing.T) {
	c := &lifecycleCluster{phases: []string{"Running"}}
	c.start(t)
	out, err := runRoot(t, "connectivity", "test", "--machine", "--image", "/i", "--machine-timeout", "10s", "-o", "json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, `"healthy": true`) || strings.Contains(out, `"probed"`) {
		t.Fatalf("machine lifecycle with zero probes: %s", out)
	}
}

func TestEventsWarningsBeforeLimit(t *testing.T) {
	wrServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"items":[
{"type":"Warning","reason":"W1","message":"old","lastTimestamp":"2026-01-01T00:00:01Z","involvedObject":{"kind":"Machine","name":"a"}},
{"type":"Normal","reason":"N1","message":"n","lastTimestamp":"2026-01-01T00:00:02Z","involvedObject":{"kind":"Machine","name":"a"}},
{"type":"Normal","reason":"N2","message":"n","lastTimestamp":"2026-01-01T00:00:03Z","involvedObject":{"kind":"Machine","name":"a"}}]}`)
	})
	var buf bytes.Buffer
	err := runEvents(context.Background(), wrClient(t), &buf, &eventsOpts{Namespace: "default", Warnings: true, Limit: 2, Output: "json"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "W1") {
		t.Fatalf("--warnings --limit 2 must still show the warning:\n%s", buf.String())
	}
}

func TestEventsEmptyJSONIsArray(t *testing.T) {
	wrServer(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"items":[]}`) })
	var buf bytes.Buffer
	if err := runEvents(context.Background(), wrClient(t), &buf, &eventsOpts{Namespace: "default", Warnings: true, Output: "json"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(buf.String()); got != "[]" {
		t.Fatalf("empty -o json = %q, want []", got)
	}
}

func TestDoctorHealthyStrict(t *testing.T) {
	warn := doctorReport{Warn: 1}
	if !doctorHealthy(warn, false) || doctorHealthy(warn, true) {
		t.Fatal("a warning is healthy only without --strict")
	}
	if doctorHealthy(doctorReport{Fail: 1}, false) || !doctorHealthy(doctorReport{}, true) {
		t.Fatal("failures are unhealthy, a clean report is healthy")
	}
}

func TestClaimTTLAndLost(t *testing.T) {
	if err := validateClaimTTL(500 * time.Millisecond); err == nil {
		t.Fatal("--ttl 500ms must be rejected")
	}
	if validateClaimTTL(0) != nil || validateClaimTTL(time.Second) != nil {
		t.Fatal("0 and 1s are valid")
	}
	wrServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"metadata":{"name":"c"},"status":{"phase":"Lost","message":"pool deleted"}}`)
	})
	start := time.Now()
	_, err := waitForClaim(context.Background(), wrClient(t), "default", "c", time.Minute)
	if err == nil || !strings.Contains(err.Error(), "Lost") || !strings.Contains(err.Error(), "pool deleted") {
		t.Fatalf("want Lost error, got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("waitForClaim must exit early on Lost")
	}
}

func TestWaitMissingMachineStopsAfterFewMisses(t *testing.T) {
	wrServer(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	probe, err := waitProbeFor(waitCond{Kind: "phase", Phase: "Running"}, "default", "ghost")
	if err != nil {
		t.Fatal(err)
	}
	err = waitLoop(context.Background(), time.Minute, time.Millisecond, probe, nil)
	if err == nil || !strings.Contains(err.Error(), "machine/ghost not found") {
		t.Fatalf("want not found, got %v", err)
	}
	del, _ := waitProbeFor(waitCond{Kind: "delete"}, "default", "ghost")
	if err := waitLoop(context.Background(), time.Minute, time.Millisecond, del, nil); err != nil {
		t.Fatalf("--for delete on a missing machine succeeds: %v", err)
	}
}

func TestLogsReportsPodOpenFailureAndScannerError(t *testing.T) {
	wrServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pods"):
			_, _ = io.WriteString(w, podsJSON("kairon-node-1", "kairon-node-2", "kairon-node-3"))
		case strings.Contains(r.URL.Path, "kairon-node-1/log"):
			_, _ = io.WriteString(w, "fine\n")
		case strings.Contains(r.URL.Path, "kairon-node-2/log"):
			http.Error(w, `{"message":"container not found"}`, http.StatusBadRequest)
		case strings.Contains(r.URL.Path, "kairon-node-3/log"):
			_, _ = io.WriteString(w, strings.Repeat("x", 2<<20)+"\n")
		}
	})
	var buf bytes.Buffer
	err := runLogs(context.Background(), wrClient(t), &buf, "kairon-node", &logsOpts{Namespace: "kairon-system", Tail: 10})
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"kairon-node-2", "kairon-node-3", "ended early"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should mention %q: %v", want, err)
		}
	}
	if !strings.Contains(buf.String(), "fine") {
		t.Errorf("healthy pod output lost: %q", buf.String())
	}
}

func TestExportSpecDiff(t *testing.T) {
	have := model.MachineExportSpec{MachineName: "a", Format: "qcow2", TTL: "2h"}
	if d := exportSpecDiff(have, model.MachineExportSpec{MachineName: "a"}); d != "" {
		t.Fatalf("defaults match: %q", d)
	}
	if d := exportSpecDiff(have, model.MachineExportSpec{MachineName: "a", Format: "raw", TTL: "120m"}); !strings.Contains(d, "format") || strings.Contains(d, "ttl") {
		t.Fatalf("format differs, 2h == 120m: %q", d)
	}
	if d := exportSpecDiff(have, model.MachineExportSpec{MachineName: "a", TTL: "3h"}); !strings.Contains(d, "ttl") {
		t.Fatalf("ttl differs: %q", d)
	}
}

func TestExportCreateRefusesDifferentExistingSpec(t *testing.T) {
	wrServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"kind":"Status","reason":"AlreadyExists","code":409}`)
		case http.MethodGet:
			_, _ = io.WriteString(w, `{"metadata":{"name":"e1"},"spec":{"machineName":"web-1","format":"qcow2"}}`)
		}
	})
	_, err := runRoot(t, "export", "create", "web-1", "--name", "e1", "--format", "raw")
	if err == nil || !strings.Contains(err.Error(), "different spec") {
		t.Fatalf("want different-spec error, got %v", err)
	}
	if _, err := runRoot(t, "export", "create", "web-1", "--name", "e1", "--format", "qcow2"); err != nil {
		t.Fatalf("same spec is reused: %v", err)
	}
}

func TestExportMachineDeletesExportWhenDownloadFails(t *testing.T) {
	var mu sync.Mutex
	var deleted bool
	wrServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{}`)
		case http.MethodGet:
			_, _ = io.WriteString(w, `{"metadata":{"name":"e1"},"status":{"phase":"Failed","message":"disk gone"}}`)
		case http.MethodDelete:
			mu.Lock()
			deleted = true
			mu.Unlock()
			_, _ = io.WriteString(w, `{}`)
		}
	})
	t.Setenv("KAIRON_UI_URL", "http://127.0.0.1:1")
	_, err := runRoot(t, "export", "machine", "web-1", "-o", t.TempDir()+"/d.qcow2", "--name", "e1")
	if err == nil || !strings.Contains(err.Error(), "disk gone") {
		t.Fatalf("want failure, got %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !deleted {
		t.Fatal("a failed download must still delete the MachineExport")
	}
}

func TestAuditMissingCRDIsAnError(t *testing.T) {
	wrServer(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	var buf bytes.Buffer
	err := runAudit(context.Background(), wrClient(t), &buf, "", "", 0, 50, "table", time.Now())
	if err == nil || !strings.Contains(err.Error(), "CRD") {
		t.Fatalf("want CRD error, got %v\n%s", err, buf.String())
	}
	if strings.Contains(buf.String(), "no migrations") {
		t.Fatal("must not claim no migrations")
	}
}

func TestAgentFileRequiredNoStdinHang(t *testing.T) {
	var v struct{}
	err := readJSON("", &v)
	if err == nil || !strings.Contains(err.Error(), "--file") {
		t.Fatalf("want --file hint, got %v", err)
	}
	out, err := runRoot(t, "agent", "compile-policy", "--help")
	if err != nil || !strings.Contains(out, "allowFqdns") {
		t.Fatalf("help needs a sample: %v\n%s", err, out)
	}
}

func TestAgentDiagnoseHonoursGlobalNamespace(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	wrServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		http.NotFound(w, r)
	})
	_, _ = runRoot(t, "agent", "diagnose", "machine/m1", "-n", "prod", "--no-ai")
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, p := range paths {
		if strings.Contains(p, "/namespaces/prod/") {
			found = true
		}
		if strings.Contains(p, "/namespaces/default/") {
			t.Fatalf("queried default namespace despite -n prod: %v", paths)
		}
	}
	if !found {
		t.Fatalf("no request used namespace prod: %v", paths)
	}
}

func TestChangePlanRecoverRejectsOutput(t *testing.T) {
	wrServer(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	_, err := runRoot(t, "changeplan", "recover", "--file", "j.json", "--output", "o.json")
	if err == nil || !strings.Contains(err.Error(), "in place") {
		t.Fatalf("want --output rejected, got %v", err)
	}
}

func wrMachinesServer(t *testing.T) {
	wrServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"demo","namespace":"default"}}]}`)
	})
}

func TestUninstallConfirmAndDryRun(t *testing.T) {
	wrMachinesServer(t)
	old := sdkUninstallFn
	defer func() { sdkUninstallFn = old }()
	called := 0
	sdkUninstallFn = func(h *helmInstallOpts) error { called++; return nil }

	// Non-TTY without --yes refuses before touching Helm.
	withTTY(t, false, "")
	err := runHelmUninstall(context.Background(), &helmInstallOpts{ReleaseName: "kairon", Namespace: "kairon-system", Force: true})
	if err == nil || !strings.Contains(err.Error(), "--yes") || called != 0 {
		t.Fatalf("want refusal naming --yes (called=%d): %v", called, err)
	}
	// A TTY that answers n aborts.
	withTTY(t, true, "n\n")
	if err := runHelmUninstall(context.Background(), &helmInstallOpts{ReleaseName: "kairon", Namespace: "kairon-system", Force: true}); err == nil || called != 0 {
		t.Fatalf("n must abort: %v", err)
	}
	// --yes proceeds.
	withTTY(t, false, "")
	if err := runHelmUninstall(context.Background(), &helmInstallOpts{ReleaseName: "kairon", Namespace: "kairon-system", Force: true, Yes: true}); err != nil || called != 1 {
		t.Fatalf("--yes must proceed: %v called=%d", err, called)
	}
	// --dry-run lists Machines and warns, without confirmation or uninstall.
	withTTY(t, false, "")
	var derr error
	out := captureStdout(t, func() {
		derr = runHelmUninstall(context.Background(), &helmInstallOpts{ReleaseName: "kairon", Namespace: "kairon-system", DryRun: true, HelmCLI: true})
	})
	if derr != nil {
		t.Fatal(derr)
	}
	for _, want := range []string{"machine/default/demo", "would refuse without --force", "CRDs", "kairon-system"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output missing %q:\n%s", want, out)
		}
	}
	if called != 1 {
		t.Fatal("dry run must not uninstall")
	}
}

func TestMemoryDumpGuards(t *testing.T) {
	got, done := uiRecorder(t, `[]`)
	defer done()
	withTTY(t, false, "")
	var err error
	out := captureStdout(t, func() { _, err = runRoot(t, "memory-dump", "get", "db", "--dry-run") })
	if err != nil || !strings.Contains(out, "NOT redacted") || len(*got) != 0 {
		t.Fatalf("dry run: %v calls=%v\n%s", err, *got, out)
	}
	_, err = runRoot(t, "memory-dump", "get", "db")
	if err == nil || !strings.Contains(err.Error(), "--yes") || len(*got) != 0 {
		t.Fatalf("non-TTY without --yes must refuse before pausing: %v calls=%v", err, *got)
	}
	help, _ := runRoot(t, "memory-dump", "--help")
	if !strings.Contains(help, "NOT") || !strings.Contains(help, "raw ELF core") {
		t.Fatalf("help must say the core is not redacted:\n%s", help)
	}
	t.Setenv("KAIRON_UI_URL", "")
	if _, err := runRoot(t, "memory-dump", "remove", "db", "tok"); err == nil || !strings.Contains(err.Error(), "KAIRON_UI_URL") {
		t.Fatalf("remove needs KAIRON_UI_URL: %v", err)
	}
}

func TestExportCreateRefusesMissingMachine(t *testing.T) {
	var creates int
	wrServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			creates++
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{}`)
		case strings.Contains(r.URL.Path, "/machines/"):
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	_, err := runRoot(t, "export", "create", "nc-none")
	if err == nil || !strings.Contains(err.Error(), "machine/nc-none not found") {
		t.Fatalf("export create of a missing machine must fail, got %v", err)
	}
	if creates != 0 {
		t.Fatalf("no MachineExport may be created for a missing machine, got %d POSTs", creates)
	}
}

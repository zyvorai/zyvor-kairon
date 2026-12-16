// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// patchRecorder serves one MachineMigration and one MachineProtectionPlan
// from memory and records every non-GET request.
type patchRecorder struct {
	mu      sync.Mutex
	patches []string // "METHOD path?query body"
	deletes []string
}

func (r *patchRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.patches)
}

func fixbServer(t *testing.T, mig model.MachineMigration, plan model.MachineProtectionPlan, machines []model.Machine) (*kube.Client, *patchRecorder) {
	t.Helper()
	rec := &patchRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/machinemigrations/mig"):
			_ = json.NewEncoder(w).Encode(mig)
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/machineprotectionplans/shop"):
			_ = json.NewEncoder(w).Encode(plan)
		case req.Method == http.MethodGet && req.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: machines})
		case req.Method == http.MethodPatch:
			b, _ := io.ReadAll(req.Body)
			rec.mu.Lock()
			rec.patches = append(rec.patches, req.URL.Path+"?"+req.URL.RawQuery+" "+string(b))
			rec.mu.Unlock()
			_, _ = w.Write([]byte("{}"))
		case req.Method == http.MethodDelete:
			rec.mu.Lock()
			rec.deletes = append(rec.deletes, req.URL.Path)
			rec.mu.Unlock()
			_, _ = w.Write([]byte("{}"))
		default:
			http.Error(w, "unexpected "+req.Method+" "+req.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return &kube.Client{BaseURL: srv.URL, HTTP: srv.Client()}, rec
}

func needsRecovery() model.MachineMigration {
	m := model.MachineMigration{Metadata: model.ObjectMeta{Name: "mig", Namespace: "default"}}
	m.Status.Phase = "NeedsRecovery"
	return m
}

func TestValidateRecovery(t *testing.T) {
	for _, tc := range []struct {
		action, diag string
		ok           bool
	}{
		{"ConfirmDestinationCommitted", "DestinationCommitted", true},
		{"ConfirmDestinationNotCommitted", "DestinationNotCommitted", true},
		{"ForceAbort", "Unknown", true},
		{"ForceAbort", "DestinationCommitted", true},
		{"confirm-committed", "DestinationCommitted", false},
		{"ConfirmDestinationCommitted", "Unknown", false},
		{"ForceAbort", "bogus", false},
	} {
		if err := validateRecovery(tc.action, tc.diag); (err == nil) != tc.ok {
			t.Errorf("validateRecovery(%q,%q) = %v, want ok=%v", tc.action, tc.diag, err, tc.ok)
		}
	}
}

func TestRecoverBadActionFailsBeforeAnyRequest(t *testing.T) {
	kc, rec := fixbServer(t, needsRecovery(), model.MachineProtectionPlan{}, nil)
	var out bytes.Buffer
	err := runRecover(context.Background(), kc, &out, strings.NewReader(""), false,
		[]string{"mig", "--action", "confirm-committed", "--diagnosis", "Unknown", "--reason", "r"})
	if err == nil || !strings.Contains(err.Error(), "ConfirmDestinationCommitted | ConfirmDestinationNotCommitted | ForceAbort") {
		t.Fatalf("want an error naming the valid actions, got %v", err)
	}
	if out.Len() != 0 || rec.count() != 0 {
		t.Errorf("must fail up front, printed %q, patched %d", out.String(), rec.count())
	}
}

func TestRecoverConfirmPatchesAndSaysAccepted(t *testing.T) {
	kc, rec := fixbServer(t, needsRecovery(), model.MachineProtectionPlan{}, nil)
	var out bytes.Buffer
	err := runRecover(context.Background(), kc, &out, strings.NewReader(""), false,
		[]string{"mig", "--action", "ConfirmDestinationNotCommitted", "--diagnosis", "DestinationNotCommitted", "--reason", "r"})
	if err != nil {
		t.Fatal(err)
	}
	if rec.count() != 1 || strings.Contains(rec.patches[0], "dryRun") || !strings.Contains(rec.patches[0], "ConfirmDestinationNotCommitted") {
		t.Fatalf("patches = %v", rec.patches)
	}
	if !strings.Contains(out.String(), "accepted") || !strings.Contains(out.String(), "not yet applied") {
		t.Errorf("must say accepted, not completed: %s", out.String())
	}
}

func TestRecoverForceAbortNeedsYesWhenNotTTY(t *testing.T) {
	kc, rec := fixbServer(t, needsRecovery(), model.MachineProtectionPlan{}, nil)
	args := []string{"mig", "--action", "ForceAbort", "--diagnosis", "Unknown", "--reason", "r"}
	err := runRecover(context.Background(), kc, io.Discard, strings.NewReader("yes\n"), false, args)
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("want --yes error, got %v", err)
	}
	if rec.count() != 0 {
		t.Fatal("patched without confirmation")
	}
	// Interactive "no" aborts, "yes" proceeds.
	if err := runRecover(context.Background(), kc, io.Discard, strings.NewReader("n\n"), true, args); err == nil || rec.count() != 0 {
		t.Fatalf("n must abort: %v", err)
	}
	if err := runRecover(context.Background(), kc, io.Discard, strings.NewReader("yes\n"), true, args); err != nil || rec.count() != 1 {
		t.Fatalf("yes must proceed: %v (%d)", err, rec.count())
	}
	if err := runRecover(context.Background(), kc, io.Discard, strings.NewReader(""), false, []string{"mig", "--action", "ForceAbort", "--diagnosis", "Unknown", "--reason", "r", "--yes"}); err != nil || rec.count() != 2 {
		t.Fatalf("--yes must proceed: %v (%d)", err, rec.count())
	}
}

func TestRecoverDryRunIsServerSideAndSkipsConfirm(t *testing.T) {
	kc, rec := fixbServer(t, needsRecovery(), model.MachineProtectionPlan{}, nil)
	var out bytes.Buffer
	err := runRecover(context.Background(), kc, &out, strings.NewReader(""), false,
		[]string{"mig", "--action", "ForceAbort", "--diagnosis", "Unknown", "--reason", "r", "--dry-run"})
	if err != nil {
		t.Fatal(err)
	}
	if rec.count() != 1 || !strings.Contains(rec.patches[0], "dryRun=All") {
		t.Fatalf("want one dryRun=All patch, got %v", rec.patches)
	}
	if !strings.Contains(out.String(), "would be accepted") {
		t.Errorf("output: %s", out.String())
	}
}

func TestCancelStrategyFallsBackToSpec(t *testing.T) {
	var m model.MachineMigration
	m.Spec.Strategy = "live"
	if got := cancelStrategy(m); got != "live" {
		t.Errorf("empty effective strategy must fall back to spec, got %q", got)
	}
	m.Status.EffectiveStrategy = "cold"
	if got := cancelStrategy(m); got != "cold" {
		t.Errorf("effective strategy wins, got %q", got)
	}
}

func drPlan(role string, active bool) model.MachineProtectionPlan {
	p := model.MachineProtectionPlan{Metadata: model.ObjectMeta{Name: "shop", Namespace: "prod"}}
	p.Spec.Role = role
	p.Status.Active = active
	return p
}

func TestDRFailoverRefusesActiveOrPrimaryUnlessForce(t *testing.T) {
	for _, plan := range []model.MachineProtectionPlan{drPlan("Secondary", true), drPlan("Primary", false)} {
		kc, rec := fixbServer(t, model.MachineMigration{}, plan, nil)
		err := runDRAction(context.Background(), kc, io.Discard, strings.NewReader(""), false, "prod", "shop", "failover", false, false, true, false)
		if err == nil || !strings.Contains(err.Error(), "--force") || rec.count() != 0 {
			t.Fatalf("%s/active=%v: want refusal naming --force, got %v (patched %d)", plan.Spec.Role, plan.Status.Active, err, rec.count())
		}
		if err := runDRAction(context.Background(), kc, io.Discard, strings.NewReader(""), false, "prod", "shop", "failover", false, false, true, true); err != nil || rec.count() != 1 {
			t.Fatalf("--force must proceed: %v (%d)", err, rec.count())
		}
	}
}

func TestDRFailoverConfirmAndDryRun(t *testing.T) {
	kc, rec := fixbServer(t, model.MachineMigration{}, drPlan("Secondary", false), nil)
	ctx := context.Background()
	err := runDRAction(ctx, kc, io.Discard, strings.NewReader("yes\n"), false, "prod", "shop", "failover", false, false, false, false)
	if err == nil || !strings.Contains(err.Error(), "--yes") || rec.count() != 0 {
		t.Fatalf("non-TTY without --yes must refuse: %v", err)
	}
	if err := runDRAction(ctx, kc, io.Discard, strings.NewReader("no\n"), true, "prod", "shop", "failover", false, false, false, false); err == nil || rec.count() != 0 {
		t.Fatalf("interactive no must abort: %v", err)
	}
	var out bytes.Buffer
	if err := runDRAction(ctx, kc, &out, strings.NewReader(""), false, "prod", "shop", "failover", true, true, false, false); err != nil {
		t.Fatal(err)
	}
	if rec.count() != 1 || !strings.Contains(rec.patches[0], "dryRun=All") || !strings.Contains(out.String(), "would be requested") {
		t.Fatalf("dry-run: %v / %s", rec.patches, out.String())
	}
	if err := runDRAction(ctx, kc, io.Discard, strings.NewReader(""), false, "prod", "shop", "failover", false, false, true, false); err != nil || rec.count() != 2 {
		t.Fatalf("--yes must proceed: %v", err)
	}
	// test/test-end neither check the role nor ask.
	kc2, rec2 := fixbServer(t, model.MachineMigration{}, drPlan("Primary", true), nil)
	if err := runDRAction(ctx, kc2, io.Discard, strings.NewReader(""), false, "prod", "shop", "test", false, false, false, false); err != nil || rec2.count() != 1 {
		t.Fatalf("dr test: %v", err)
	}
	if err := runDRAction(ctx, kc2, io.Discard, strings.NewReader(""), false, "prod", "shop", "test", false, false, false, true); err == nil {
		t.Fatal("--force on test must be rejected")
	}
}

func TestDRFlagsBeforeName(t *testing.T) {
	kc, rec := fixbServer(t, model.MachineMigration{}, drPlan("Secondary", false), nil)
	t.Setenv("HOME", t.TempDir())
	cmdDR(context.Background(), kc, []string{"failover", "--planned", "--dry-run", "shop", "-n", "prod"})
	if rec.count() != 1 || !strings.Contains(rec.patches[0], `"planned":true`) || !strings.Contains(rec.patches[0], "dryRun=All") {
		t.Fatalf("flags before the name must apply: %v", rec.patches)
	}
}

func selftestMachines() []model.Machine {
	mk := func(ns, name string) model.Machine {
		return model.Machine{Metadata: model.ObjectMeta{Name: name, Namespace: ns}}
	}
	return []model.Machine{mk("default", "a"), mk("prod", "b")}
}

func TestSelftestCleanupListsAndNeedsYes(t *testing.T) {
	kc, rec := fixbServer(t, model.MachineMigration{}, model.MachineProtectionPlan{}, selftestMachines())
	ctx := context.Background()
	var out bytes.Buffer
	err := cleanupSelftest(ctx, kc, &out, strings.NewReader("yes\n"), false, "", false)
	if err == nil || !strings.Contains(err.Error(), "--yes") || len(rec.deletes) != 0 {
		t.Fatalf("non-TTY without --yes must refuse: %v (%v)", err, rec.deletes)
	}
	if !strings.Contains(out.String(), "default/a") || !strings.Contains(out.String(), "prod/b") {
		t.Errorf("must list what would be deleted: %s", out.String())
	}
	if err := cleanupSelftest(ctx, kc, io.Discard, strings.NewReader(""), false, "", true); err != nil || len(rec.deletes) != 2 {
		t.Fatalf("--yes deletes all: %v %v", err, rec.deletes)
	}
}

func TestSelftestCleanupTestNamespaceRestricts(t *testing.T) {
	kc, rec := fixbServer(t, model.MachineMigration{}, model.MachineProtectionPlan{}, selftestMachines())
	if err := cleanupSelftest(context.Background(), kc, io.Discard, strings.NewReader(""), false, "prod", false); err != nil {
		t.Fatal(err)
	}
	if len(rec.deletes) != 1 || !strings.HasSuffix(rec.deletes[0], "/namespaces/prod/machines/b") {
		t.Fatalf("only prod/b may be deleted: %v", rec.deletes)
	}
}

func TestRedactEventsAndExtendedKeys(t *testing.T) {
	raw := []byte(`{"items":[{"kind":"Event","message":"pull failed from https://user:hunter2@registry.example/v2 with Bearer abcdef1234567890xyz","note":"git+https://tok123@host/r.git"}],` +
		`"headers":{"Authorization":"Basic Zm9vOmJhcg==","sshKey":"ssh-rsa AAAA","X-Bearer":"b"},"name":"keepme"}`)
	out := string(redactJSON(raw))
	for _, leak := range []string{"hunter2", "abcdef1234567890xyz", "tok123", "Zm9vOmJhcg", "AAAA"} {
		if strings.Contains(out, leak) {
			t.Errorf("leaked %q: %s", leak, out)
		}
	}
	for _, keep := range []string{"registry.example", "keepme", "pull failed"} {
		if !strings.Contains(out, keep) {
			t.Errorf("lost %q: %s", keep, out)
		}
	}
}

func TestMissingSummary(t *testing.T) {
	if got := missingSummary(3); !strings.Contains(got, "3 section(s) missing") {
		t.Errorf("summary = %q", got)
	}
}

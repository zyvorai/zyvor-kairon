// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// ctlServer fakes the endpoints evacuate and fence touch.
type ctlServer struct {
	evacuateTestServer
	nodes    map[string]bool
	machine  *model.Machine // served for GET .../machines/NAME
	lease    *model.Lease
	patches  []string
	failFlip bool // PATCH machine fails
}

func (s *ctlServer) client(t *testing.T) *kube.Client {
	t.Helper()
	inner := s.evacuateTestServer.handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/api/v1/nodes/"):
			if !s.nodes[strings.TrimPrefix(p, "/api/v1/nodes/")] {
				http.Error(w, `{"kind":"Status","message":"not found"}`, http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"metadata":{"name":"n"}}`))
		case r.Method == http.MethodGet && strings.Contains(p, "/leases/"):
			if s.lease == nil {
				http.Error(w, `{"kind":"Status","message":"not found"}`, http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(s.lease)
		case r.Method == http.MethodGet && s.machine != nil && strings.HasSuffix(p, "/machines/"+s.machine.Metadata.Name):
			_ = json.NewEncoder(w).Encode(s.machine)
		case r.Method == http.MethodPatch:
			s.patches = append(s.patches, p)
			if s.failFlip {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			inner.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	kc, err := kube.New(srv.URL, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	kc.HTTP = srv.Client()
	return kc
}

func setConfirm(t *testing.T, tty bool, input string) {
	t.Helper()
	oldTTY, oldIn := confirmIsTTY, confirmStdin
	confirmIsTTY = func() bool { return tty }
	confirmStdin = strings.NewReader(input)
	t.Cleanup(func() { confirmIsTTY, confirmStdin = oldTTY, oldIn })
}

func TestEvacuateUnknownNodeIsAnError(t *testing.T) {
	s := &ctlServer{nodes: map[string]bool{"worker-1": true}}
	err := runEvacuate(context.Background(), s.client(t), []string{"wroker-1", "--yes"})
	if err == nil || !strings.Contains(err.Error(), `node "wroker-1" not found`) {
		t.Fatalf("err = %v", err)
	}
	if len(s.created) != 0 {
		t.Fatalf("created %d migrations", len(s.created))
	}
}

func TestEvacuateNonTTYWithoutYesRefuses(t *testing.T) {
	setConfirm(t, false, "")
	s := &ctlServer{nodes: map[string]bool{"worker-1": true}}
	s.machines = []model.Machine{evacuateMachine("vm-1")}
	err := runEvacuate(context.Background(), s.client(t), []string{"worker-1"})
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("err = %v", err)
	}
	if len(s.created) != 0 {
		t.Fatal("created a migration without confirmation")
	}
	// --dry-run needs no confirmation.
	if err := runEvacuate(context.Background(), s.client(t), []string{"worker-1", "--dry-run"}); err != nil {
		t.Fatal(err)
	}
}

func TestEvacuateConfirmOnTTY(t *testing.T) {
	s := &ctlServer{nodes: map[string]bool{"worker-1": true}}
	s.machines = []model.Machine{evacuateMachine("vm-1")}
	setConfirm(t, true, "n\n")
	if err := runEvacuate(context.Background(), s.client(t), []string{"worker-1"}); err == nil || len(s.created) != 0 {
		t.Fatalf("declined: err=%v created=%d", err, len(s.created))
	}
	setConfirm(t, true, "y\n")
	out := captureStdout(t, func() {
		if err := runEvacuate(context.Background(), s.client(t), []string{"worker-1"}); err != nil {
			t.Error(err)
		}
	})
	if len(s.created) != 1 || !strings.Contains(out, "evacuation queued: 1 machine(s)") {
		t.Fatalf("created=%d out=%q", len(s.created), out)
	}
}

func TestEvacuatePartialSaysPartiallyQueuedAndCountsInFlight(t *testing.T) {
	setConfirm(t, false, "")
	s := &ctlServer{nodes: map[string]bool{"worker-1": true}}
	s.machines = []model.Machine{evacuateMachine("vm-1"), evacuateMachine("vm-2")}
	s.migrations = []model.MachineMigration{
		{Metadata: model.ObjectMeta{Namespace: "default", Name: "m"}, Spec: model.MachineMigrationSpec{MachineName: "vm-2"}, Status: model.MachineMigrationStatus{Phase: "Running"}},
	}
	var err error
	out := captureStdout(t, func() {
		err = runEvacuate(context.Background(), s.client(t), []string{"worker-1", "--yes"})
	})
	if err == nil || !strings.Contains(err.Error(), "partially queued: 1 machine(s) queued from worker-1, 1 skipped") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(out, "evacuation queued") {
		t.Fatalf("printed success before failing: %q", out)
	}
}

func TestEvacuateNamespaceFlagForms(t *testing.T) {
	setConfirm(t, false, "")
	for _, in := range [][]string{
		{"-n", "x", "worker-1", "--yes"},
		{"worker-1", "-n", "x", "--yes"},
		{"--namespace=x", "worker-1", "--yes"},
	} {
		s := &ctlServer{nodes: map[string]bool{"worker-1": true}}
		s.machines = []model.Machine{evacuateMachine("vm-1")}
		args := moveLeadingNamespaceLast(withDefaultNamespace("", in))
		if err := checkLeadingPositional("evacuate NODE", args); err != nil {
			t.Fatalf("%v: %v", in, err)
		}
		if err := runEvacuate(context.Background(), s.client(t), args); err != nil || len(s.created) != 1 {
			t.Fatalf("%v: err=%v created=%d", in, err, len(s.created))
		}
	}
}

func TestLegacyContextTimeouts(t *testing.T) {
	remaining := func(use string, args ...string) time.Duration {
		ctx, cancel := legacyContext(use, args)
		defer cancel()
		d, ok := ctx.Deadline()
		if !ok {
			return -1
		}
		return time.Until(d)
	}
	if d := remaining("evacuate NODE", "n1", "--wait", "--timeout", "2h"); d < 2*time.Hour {
		t.Errorf("evacuate --wait --timeout 2h deadline %v", d)
	}
	if d := remaining("evacuate NODE", "n1", "--wait"); d < 15*time.Minute {
		t.Errorf("evacuate --wait default deadline %v", d)
	}
	if d := remaining("evacuate NODE", "n1", "--timeout=2h"); d > 31*time.Second {
		t.Errorf("evacuate without --wait deadline %v", d)
	}
	if d := remaining("import", "ova", "x.ova"); d != -1 {
		t.Errorf("import has a deadline %v", d)
	}
	if d := remaining("get"); d > 31*time.Second || d < 25*time.Second {
		t.Errorf("get deadline %v", d)
	}
}

func fenceMachine() *model.Machine {
	return &model.Machine{
		Metadata: model.ObjectMeta{Name: "vm-1", Namespace: "default"},
		Spec:     model.MachineSpec{NodeName: "worker-1"},
		Status: model.MachineStatus{Conditions: []model.Condition{
			{Type: model.ConditionNodeUnreachable, Status: "True", Message: "node NotReady"},
		}},
	}
}

func TestFenceNoSuccessLineWhenFenceFails(t *testing.T) {
	s := &ctlServer{machine: fenceMachine(), failFlip: true}
	var err error
	out := captureStdout(t, func() {
		err = runFence(context.Background(), s.client(t), []string{"vm-1", "--reason", "dead", "--yes"})
	})
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(out, "fenc") || strings.Contains(out, "cleared") {
		t.Fatalf("success printed despite failure: %q", out)
	}
}

func TestFenceSuccessAfterFence(t *testing.T) {
	s := &ctlServer{machine: fenceMachine()}
	out := captureStdout(t, func() {
		if err := runFence(context.Background(), s.client(t), []string{"vm-1", "--reason", "dead", "--yes"}); err != nil {
			t.Error(err)
		}
	})
	if len(s.patches) == 0 || !strings.Contains(out, "fenced off node") {
		t.Fatalf("patches=%v out=%q", s.patches, out)
	}
}

func TestFenceRequiresConfirmation(t *testing.T) {
	setConfirm(t, false, "")
	s := &ctlServer{machine: fenceMachine()}
	err := runFence(context.Background(), s.client(t), []string{"vm-1", "--reason", "dead"})
	if err == nil || !strings.Contains(err.Error(), "--yes") || len(s.patches) != 0 {
		t.Fatalf("err=%v patches=%v", err, s.patches)
	}
	setConfirm(t, true, "no\n")
	if err := runFence(context.Background(), s.client(t), []string{"vm-1", "--reason", "dead"}); err == nil || len(s.patches) != 0 {
		t.Fatalf("declined: err=%v patches=%v", err, s.patches)
	}
}

func TestFenceDryRun(t *testing.T) {
	setConfirm(t, false, "")
	s := &ctlServer{machine: fenceMachine()}
	var err error
	out := captureStdout(t, func() {
		err = runFence(context.Background(), s.client(t), []string{"vm-1", "--dry-run"})
	})
	if err != nil || len(s.patches) != 0 {
		t.Fatalf("err=%v patches=%v", err, s.patches)
	}
	for _, want := range []string{"default/vm-1", `"worker-1"`, "NodeUnreachable", "node NotReady", "liveness lease: not checked", "nothing was changed"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestFenceDryRunFreshLeaseWouldRefuse(t *testing.T) {
	now := model.MicroTime{Time: time.Now()}
	s := &ctlServer{machine: fenceMachine(), lease: &model.Lease{Spec: model.LeaseSpec{RenewTime: &now}}}
	var err error
	out := captureStdout(t, func() {
		err = runFence(context.Background(), s.client(t), []string{"vm-1", "--dry-run", "--liveness-lease-namespace", "kairon-system"})
	})
	if err == nil || !strings.Contains(out, "FRESH") || !strings.Contains(out, "would be refused") || len(s.patches) != 0 {
		t.Fatalf("err=%v patches=%v out=%q", err, s.patches, out)
	}
	// --force-ignore-liveness turns the verdict into a proceed.
	out = captureStdout(t, func() {
		err = runFence(context.Background(), s.client(t), []string{"vm-1", "--dry-run", "--liveness-lease-namespace", "kairon-system", "--force-ignore-liveness"})
	})
	if err != nil || !strings.Contains(out, "would proceed") {
		t.Fatalf("err=%v out=%q", err, out)
	}
}

func TestEvacuateAndFenceHelpListEveryFlag(t *testing.T) {
	for verb, flags := range map[string][]string{
		"evacuate": {"--strategy", "--dry-run", "--wait", "--timeout", "--poll-interval", "--yes", "DOWN"},
		"fence":    {"--reason", "--dry-run", "--liveness-lease-namespace", "--force-ignore-liveness", "--yes"},
	} {
		help := legacyFlagHelp[verb]
		for _, f := range flags {
			if !strings.Contains(help, f) {
				t.Errorf("%s help lacks %s", verb, f)
			}
		}
	}
}

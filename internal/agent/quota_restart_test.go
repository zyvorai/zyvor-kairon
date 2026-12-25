// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// The webhook is off by default, so kairon-node itself must not start a
// powered-off Machine that no longer fits its MachineQuota.
func TestRestartIsHeldByMachineQuota(t *testing.T) {
	for _, tc := range []struct {
		power, phase string
		max          int
		started      bool
	}{
		{"Running", "Stopped", 1, false},
		{"Running", "Halted", 1, false},
		{"Running", "Stopped", 2, true},
		{"Paused", "Stopped", 1, false},
	} {
		m := pausedMachine(tc.power)
		m.Status.Phase = tc.phase
		m.Status.Restart = &model.RestartStatus{Admitted: true}
		other := pausedMachine("Running")
		other.Metadata.Name, other.Status.Phase = "web", "Running"
		var gotStatus model.MachineStatus
		base := fakeKubeForMachine(t, &m, &gotStatus)
		ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/apis/kairon.zyvor.dev/v1/namespaces/prod/machinequotas":
				_ = json.NewEncoder(w).Encode(model.MachineQuotaList{Items: []model.MachineQuota{{
					Metadata: model.ObjectMeta{Name: "q", Namespace: "prod"},
					Spec:     model.MachineQuotaSpec{MaxMachines: &tc.max},
				}}})
			case "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines":
				_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{m, other}})
			default:
				base.Config.Handler.ServeHTTP(w, r)
			}
		}))
		var started bool
		fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			status := "Stopped"
			if r.Method == http.MethodPost && r.URL.Path == "/v1/vms/vm-1/start" {
				started, status = true, "Running"
			}
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Status: status})
		}))
		kc, _ := kube.New(ks.URL, "", "", false)
		kc.HTTP = ks.Client()
		fc := fluxvm.New(fs.URL, "")
		fc.HTTP = fs.Client()
		a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		if err := a.reconcileMachine(context.Background(), m); err != nil {
			t.Errorf("%+v: %v", tc, err)
		}
		if started != tc.started {
			t.Errorf("%+v: started=%v", tc, started)
		}
		if !tc.started {
			c, _ := model.FindCondition(gotStatus.Conditions, "Ready")
			if c.Reason != heldQuota || gotStatus.Phase != tc.phase {
				t.Errorf("%+v: reason=%q phase=%q", tc, c.Reason, gotStatus.Phase)
			}
		}
		ks.Close()
		base.Close()
		fs.Close()
	}
}

// Without kairon-controller's admission the node may be full: do not start.
// That goes for a Machine created with spec.nodeName already set, too.
func TestRestartWaitsForAdmission(t *testing.T) {
	for _, tc := range []struct {
		phase, runtimeID string
		restart          *model.RestartStatus
	}{
		{"Stopped", "vm-1", nil},
		{"Stopped", "vm-1", &model.RestartStatus{Message: "node worker-1: insufficient CPU"}},
		{"", "", nil},
	} {
		m := pausedMachine("Running")
		m.Status.Phase, m.Status.RuntimeID, m.Status.Restart = tc.phase, tc.runtimeID, tc.restart
		var gotStatus model.MachineStatus
		ks := fakeKubeForMachine(t, &m, &gotStatus)
		fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected FluxVM call %s %s", r.Method, r.URL.Path)
			}
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Status: "Stopped"})
		}))
		kc, _ := kube.New(ks.URL, "", "", false)
		kc.HTTP = ks.Client()
		fc := fluxvm.New(fs.URL, "")
		fc.HTTP = fs.Client()
		a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		if err := a.reconcileMachine(context.Background(), m); err != nil {
			t.Error(err)
		}
		if c, _ := model.FindCondition(gotStatus.Conditions, "Ready"); c.Reason != heldCapacity {
			t.Errorf("reason=%q", c.Reason)
		}
		ks.Close()
		fs.Close()
	}
}

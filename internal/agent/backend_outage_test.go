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
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

func TestKeepPhaseDuringBackendOutage(t *testing.T) {
	now := time.Now().UTC()
	outage := func(since time.Duration) []model.Condition {
		return []model.Condition{{Type: "Ready", Status: "False", Reason: "BackendUnavailable", LastTransitionTime: now.Add(-since)}}
	}
	cases := []struct {
		name string
		st   model.MachineStatus
		err  error
		want bool
	}{
		{"running, daemon refused", model.MachineStatus{Phase: "Running"}, syscall.ECONNREFUSED, true},
		{"first failure, no condition yet", model.MachineStatus{Phase: "Running"}, syscall.ECONNREFUSED, true},
		{"outage inside grace", model.MachineStatus{Phase: "Running", Conditions: outage(30 * time.Second)}, syscall.ECONNREFUSED, true},
		{"outage past grace", model.MachineStatus{Phase: "Running", Conditions: outage(3 * time.Minute)}, syscall.ECONNREFUSED, false},
		{"already Error", model.MachineStatus{Phase: "Error"}, syscall.ECONNREFUSED, false},
		{"never had a phase", model.MachineStatus{}, syscall.ECONNREFUSED, false},
		{"other error", model.MachineStatus{Phase: "Running"}, io.ErrUnexpectedEOF, false},
	}
	for _, tc := range cases {
		if got := keepPhaseDuringBackendOutage(tc.st, tc.err, now); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A daemon that refuses connections must not flip a Running machine to Error.
func TestReconcileKeepsRunningPhaseWhenFluxVMRefusesConnections(t *testing.T) {
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec:     model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/db.qcow2"}, Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, PowerState: "Running"},
		Status:   model.MachineStatus{Phase: "Running", RuntimeID: "vm-123"},
	}
	var mu sync.Mutex
	var got *model.MachineStatus
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
			var p struct {
				Status model.MachineStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			mu.Lock()
			got = &p.Status
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
		}
	}))
	defer ks.Close()
	// A listener that is closed straight away: connections to it are refused.
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()

	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(deadURL, "")
	a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	_ = a.Reconcile(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if got == nil {
		t.Fatal("expected a status patch")
	}
	if got.Phase != "Running" {
		t.Fatalf("phase = %q, want Running kept during the outage", got.Phase)
	}
	c, ok := model.FindCondition(got.Conditions, "Ready")
	if !ok || c.Status != "False" || c.Reason != "BackendUnavailable" {
		t.Fatalf("Ready condition = %+v, want False/BackendUnavailable", c)
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/fluxtoken"
	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// A FluxVM that wants a token must not turn running guests into Error
// machines: the Ready condition names the missing token and the phase stays.
func TestReconcileKeepsPhaseAndReportsFluxVMAuthRequired(t *testing.T) {
	const secret = "agent-test-token-not-real"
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
	var fluxHits atomic.Int64
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fluxHits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer fs.Close()

	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.TokenSource = fluxtoken.Static(secret)
	var logs bytes.Buffer
	a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, Log: slog.New(slog.NewJSONHandler(&logs, nil))}
	for i := 0; i < 5; i++ {
		_ = a.Reconcile(context.Background())
	}

	mu.Lock()
	defer mu.Unlock()
	if got == nil {
		t.Fatal("expected a status patch")
	}
	if got.Phase != "Running" {
		t.Fatalf("phase = %q, want Running kept", got.Phase)
	}
	c, ok := model.FindCondition(got.Conditions, "Ready")
	if !ok || c.Status != "False" || c.Reason != ReasonFluxVMAuthRequired {
		t.Fatalf("Ready condition = %+v, want False/%s", c, ReasonFluxVMAuthRequired)
	}
	if !strings.Contains(c.Message, "--fluxvm-token-file") {
		t.Fatalf("message is not actionable: %q", c.Message)
	}
	if n := fluxHits.Load(); n > 2 {
		t.Fatalf("FluxVM hit %d times over 5 passes; the 401 backoff should stop the loop", n)
	}
	if strings.Contains(logs.String(), secret) || strings.Contains(c.Message, secret) || strings.Contains(got.Message, secret) {
		t.Fatal("the token leaked into a log line or the machine status")
	}
}

func TestAuthErrorsKeepAnEstablishedPhaseOnly(t *testing.T) {
	err := &fluxvm.StatusError{Method: "GET", Path: "/v1/vms", StatusCode: http.StatusUnauthorized}
	now := time.Now()
	// Unlike a refused connection, there is no grace period: a missing token
	// does not mean the guest failed, however long it lasts.
	old := []model.Condition{{Type: "Ready", Status: "False", Reason: ReasonFluxVMAuthRequired, LastTransitionTime: now.Add(-time.Hour)}}
	if !keepPhaseDuringBackendOutage(model.MachineStatus{Phase: "Running", Conditions: old}, err, now) {
		t.Error("an hour of 401 must still keep the phase")
	}
	if keepPhaseDuringBackendOutage(model.MachineStatus{}, err, now) || keepPhaseDuringBackendOutage(model.MachineStatus{Phase: "Error"}, err, now) {
		t.Error("a machine with no established phase is not kept")
	}
}

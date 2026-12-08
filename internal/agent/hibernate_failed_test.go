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

// A refused hibernate is asked once; the running VM is then observed like
// any other, and the failure is cleared once something else is asked for.
func TestRefusedHibernateIsTerminalAndTheVMStaysObserved(t *testing.T) {
	m := pausedMachine(model.PowerStateHibernated)
	m.Metadata.Generation = 4
	m.Status.Phase = "Running"
	var got model.MachineStatus
	ks := fakeKubeForMachine(t, &m, &got)
	defer ks.Close()

	var hibernates, stats int
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1":
			rec := fluxvm.Record{UUID: "vm-1", Status: "Running", Labels: map[string]string{fluxvm.LabelHotplugged: "true"}}
			rec.Request.VCPUs, rec.Request.MemoryMiB = 2, 2048
			_ = json.NewEncoder(w).Encode(rec)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/vms/vm-1/hibernate":
			hibernates++
			http.Error(w, `{"error":"VM has hot-plugged CPUs, memory or NICs since it started; restart it before hibernating"}`, http.StatusBadRequest)
		case r.URL.Path == "/v1/vms/vm-1/stats":
			stats++
			_ = json.NewEncoder(w).Encode(map[string]any{"memory_usage_bytes": 512 << 20})
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer fs.Close()

	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	tick := func() {
		t.Helper()
		got = model.MachineStatus{}
		if err := a.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	tick()
	if c, _ := model.FindCondition(got.Conditions, "Hibernated"); c.Reason != model.ReasonHibernateFailed {
		t.Fatalf("status after refusal: %+v", got)
	}
	m.Status = got

	tick()
	if hibernates != 1 {
		t.Fatalf("hibernate was asked %d times, want once", hibernates)
	}
	if stats == 0 || got.Phase != "Running" || got.ResourceUsage == nil || got.ResourceUsage.MemoryBytes != 512<<20 {
		t.Fatalf("the running VM was not observed: stats=%d status=%+v", stats, got)
	}
	if c, _ := model.FindCondition(got.Conditions, "Hibernated"); c.Reason != model.ReasonHibernateFailed {
		t.Fatalf("failure no longer visible: %+v", got.Conditions)
	}
	if got.Message == "" {
		t.Fatal("failure message dropped")
	}
	if c, _ := model.FindCondition(got.Conditions, model.ConditionHibernationSupported); c.Status != "False" || c.Reason != model.ReasonHotPlugged {
		t.Fatalf("hot-plug not reported up front: %+v", got.Conditions)
	}
	m.Status = got

	// Cancel: back to Running.
	m.Spec.PowerState, m.Metadata.Generation = "Running", 5
	tick()
	if c, _ := model.FindCondition(got.Conditions, "Hibernated"); c.Reason != "NotRequested" {
		t.Fatalf("failure not cleared on cancel: %+v", got.Conditions)
	}
	if got.Message != "" {
		t.Fatalf("stale message %q", got.Message)
	}
	m.Status = got

	// A new request is a new attempt.
	m.Spec.PowerState, m.Metadata.Generation = model.PowerStateHibernated, 6
	tick()
	if hibernates != 2 {
		t.Fatalf("a new request must be tried: %d calls", hibernates)
	}
}

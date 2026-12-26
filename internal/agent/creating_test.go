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
	"sync/atomic"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// A create slower than the client's timeout is shown as Starting, never as
// Error, and is not asked for again once FluxVM lists the VM.
func TestSlowCreateIsReportedAsStartingAndNotRepeated(t *testing.T) {
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "box", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec: model.MachineSpec{
			NodeName:   "worker-1",
			Image:      model.ImageSpec{Path: "/images/box.raw"},
			Resources:  model.ResourceSpec{CPU: "1", Memory: "1Gi"},
			Runtime:    model.RuntimeSpec{Backend: "firecracker"},
			PowerState: "Running",
		},
		Status: model.MachineStatus{Restart: &model.RestartStatus{Admitted: true}},
	}
	var statuses []model.MachineStatus
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/box/status":
			var p struct {
				Status model.MachineStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			statuses = append(statuses, p.Status)
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer ks.Close()

	// What FluxVM answers: first no record and no reply in time, then a
	// repeat refused, then the record while the disk is prepared.
	var creates atomic.Int32
	var recorded atomic.Bool
	release := make(chan struct{})
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms":
			items := []fluxvm.Record{}
			if recorded.Load() {
				items = append(items, fluxvm.Record{UUID: "vm-1", Name: "kairon-prod-box", Status: "creating", Backend: "firecracker"})
			}
			_ = json.NewEncoder(w).Encode(items)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/vms":
			if r.URL.Query().Get("unique_name") != "true" {
				t.Error("create did not ask for a unique name")
			}
			if creates.Add(1) == 1 {
				<-release
				return
			}
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":"a create of VM \\"kairon-prod-box\\" is still in progress","code":"CONFLICT"}`)
		default:
			// Nothing else may be asked of a VM that is still being created.
			if recorded.Load() {
				t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			}
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer fs.Close()
	defer close(release)

	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = &http.Client{Timeout: 200 * time.Millisecond}
	a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	for pass := 1; pass <= 3; pass++ {
		recorded.Store(pass == 3)
		before := len(statuses)
		if err := a.reconcileMachine(context.Background(), machine); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		if len(statuses) == before {
			t.Fatalf("pass %d wrote no status", pass)
		}
		got := statuses[len(statuses)-1]
		if got.Phase != "Starting" || got.Message != creatingMessage {
			t.Fatalf("pass %d: phase=%q message=%q", pass, got.Phase, got.Message)
		}
	}
	if got := statuses[len(statuses)-1].RuntimeID; got != "vm-1" {
		t.Fatalf("runtimeID=%q", got)
	}
	if n := creates.Load(); n != 2 {
		t.Fatalf("creates=%d, want 2: none once the VM is listed", n)
	}
}

func TestUnreachableFluxVMIsNotAPendingCreate(t *testing.T) {
	c := fluxvm.New("http://127.0.0.1:1", "")
	_, err := c.Create(context.Background(), model.Machine{
		Metadata: model.ObjectMeta{Name: "box", Namespace: "prod"},
		Spec: model.MachineSpec{
			Image:     model.ImageSpec{Path: "/images/box.raw"},
			Resources: model.ResourceSpec{CPU: "1", Memory: "1Gi"},
		},
	}, "qemu")
	if err == nil || fluxvm.IsCreatePending(err) {
		t.Fatalf("err=%v", err)
	}
	if fluxvm.IsCreatePending(&fluxvm.StatusError{StatusCode: http.StatusConflict, Body: "disk is locked"}) {
		t.Fatal("any conflict counted as pending")
	}
}

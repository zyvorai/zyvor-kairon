// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// TestReconcileCreatesFromCatalogNameSkipsBootDiskResolution proves a
// spec.image.catalogName Machine never demands spec.image.path/
// spec.volumes at all -- the Machine below has neither, which would fail
// "spec.image.path or spec.volumes[0] is required" for any other Machine
// -- and that the catalog name flows straight through as FluxVM's own
// "image" field, unresolved and unfenced against --image-root.
func TestReconcileCreatesFromCatalogNameSkipsBootDiskResolution(t *testing.T) {
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec: model.MachineSpec{
			NodeName:   "worker-1",
			Image:      model.ImageSpec{CatalogName: "ubuntu-24.04"},
			Resources:  model.ResourceSpec{CPU: "2", Memory: "2Gi"},
			PowerState: "Running",
		},
		Status: model.MachineStatus{Restart: &model.RestartStatus{Admitted: true}},
	}
	var status model.MachineStatus
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
			var p struct {
				Status model.MachineStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			status = p.Status
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer ks.Close()

	var gotBody map[string]any
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms" && r.URL.Query().Get("name") == "kairon-prod-db":
			_ = json.NewEncoder(w).Encode([]fluxvm.Record{})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/vms":
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-123", Status: "Running"})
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
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotBody["image"] != "ubuntu-24.04" {
		t.Fatalf("expected the catalog name to be forwarded as FluxVM's own image field, got %+v", gotBody)
	}
	if status.RuntimeID != "vm-123" || status.Phase != "Running" {
		t.Fatalf("unexpected status: %+v", status)
	}
}

// A Machine written straight to the API, with no admission webhook in front,
// must not reach FluxVM with a path in catalogName: FluxVM would open it, and
// --image-root is not applied to that field.
func TestReconcileRefusesPathInCatalogName(t *testing.T) {
	for _, sandbox := range []*model.SandboxSpec{nil, {}} {
		machine := model.Machine{
			Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}},
			Spec: model.MachineSpec{
				NodeName:   "worker-1",
				Image:      model.ImageSpec{CatalogName: "/srv/outside-image-root/disk.img"},
				Resources:  model.ResourceSpec{CPU: "2", Memory: "2Gi"},
				PowerState: "Running",
				Sandbox:    sandbox,
			},
			Status: model.MachineStatus{Restart: &model.RestartStatus{Admitted: true}},
		}
		ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines" {
				_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		var created atomic.Bool
		fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				created.Store(true)
			}
			_ = json.NewEncoder(w).Encode([]fluxvm.Record{})
		}))
		kc, _ := kube.New(ks.URL, "", "", false)
		kc.HTTP = ks.Client()
		fc := fluxvm.New(fs.URL, "")
		fc.HTTP = fs.Client()
		var logs bytes.Buffer
		a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, ImageRoot: "/var/lib/fluxvm/images", DefaultBackend: "qemu", Log: slog.New(slog.NewTextHandler(&logs, nil))}
		err := a.Reconcile(context.Background())
		ks.Close()
		fs.Close()
		if created.Load() {
			t.Fatalf("sandbox=%v: FluxVM was asked to create the Machine", sandbox != nil)
		}
		if got := fmt.Sprint(err) + logs.String(); !strings.Contains(got, "spec.image.catalogName") {
			t.Fatalf("sandbox=%v: want a catalogName error, got %s", sandbox != nil, got)
		}
	}
}

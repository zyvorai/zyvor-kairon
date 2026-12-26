// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/migration"
	"github.com/zyvorai/kairon/internal/model"
)

func TestReconcileCreatesFluxVMAndUpdatesStatus(t *testing.T) {
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod"},
		Spec: model.MachineSpec{
			NodeName:   "worker-1",
			Image:      model.ImageSpec{Path: "/images/db.qcow2"},
			Resources:  model.ResourceSpec{CPU: "2", Memory: "2Gi"},
			Runtime:    model.RuntimeSpec{Backend: "qemu"},
			Network:    model.NetworkSpec{Mode: "tap", NetNS: true},
			PowerState: "Running",
		},
		Status: model.MachineStatus{Restart: &model.RestartStatus{Admitted: true}},
	}
	machine.Metadata.ResourceVersion = "77"
	var finalizerPatched, statusPatched bool
	var finalizerPatchBody string
	var status model.MachineStatus
	var phaseEvent model.Event
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
			finalizerPatched = true
			if finalizerPatchBody == "" {
				b, _ := io.ReadAll(r.Body)
				finalizerPatchBody = string(b)
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
			var p struct {
				Status model.MachineStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			status = p.Status
			statusPatched = true
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/namespaces/prod/events":
			_ = json.NewDecoder(r.Body).Decode(&phaseEvent)
			w.WriteHeader(http.StatusCreated)
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer ks.Close()

	var created bool
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms":
			_ = json.NewEncoder(w).Encode([]fluxvm.Record{})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/vms":
			created = true
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-123", Name: "kairon-prod-db", Status: "Running", GuestIP: "10.44.0.8"})
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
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
	if !finalizerPatched || !created || !statusPatched {
		t.Fatalf("finalizer=%v created=%v status=%v", finalizerPatched, created, statusPatched)
	}
	if !strings.Contains(finalizerPatchBody, `"resourceVersion":"77"`) {
		t.Fatalf("finalizer add must be guarded by resourceVersion, body=%s", finalizerPatchBody)
	}
	if status.RuntimeID != "vm-123" || status.Phase != "Running" || status.GuestIP != "10.44.0.8" {
		t.Fatalf("unexpected status: %+v", status)
	}
	if phaseEvent.Reason != "PhaseRunning" || phaseEvent.Type != "Normal" || phaseEvent.InvolvedObject.Name != "db" {
		t.Fatalf("expected a Normal PhaseRunning Event for db, got %+v", phaseEvent)
	}
}

func TestCleanupRefusesDeleteWhileMigrationInFlight(t *testing.T) {
	now := time.Now().UTC()
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}, DeletionTimestamp: &now},
		Spec:     model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/db.qcow2"}, Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, PowerState: "Running"},
		Status:   model.MachineStatus{RuntimeID: "vm-123"},
	}
	migrations := model.MachineMigrationList{Items: []model.MachineMigration{{
		Metadata: model.ObjectMeta{Name: "db-move", Namespace: "prod"},
		Spec:     model.MachineMigrationSpec{MachineName: "db", TargetNode: "worker-2"},
		Status:   model.MachineMigrationStatus{Phase: "Running"},
	}}}
	var deleteCalled bool
	var statusWasError bool
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machinemigrations":
			_ = json.NewEncoder(w).Encode(migrations)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
			var p struct {
				Status model.MachineStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			statusWasError = p.Status.Phase == "Error"
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer ks.Close()
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleteCalled = true
		}
		http.Error(w, "unexpected", http.StatusNotFound)
	}))
	defer fs.Close()

	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if deleteCalled {
		t.Fatal("cleanup must not delete the FluxVM runtime while a MachineMigration targeting it is still in flight")
	}
	if !statusWasError {
		t.Fatal("expected the blocked cleanup to be surfaced as a per-machine status Error, matching this codebase's per-item reconcile-error handling")
	}
}

func TestCleanupProceedsWhenNoMigrationInFlight(t *testing.T) {
	now := time.Now().UTC()
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}, DeletionTimestamp: &now},
		Spec:     model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/db.qcow2"}, Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, PowerState: "Running"},
		Status:   model.MachineStatus{RuntimeID: "vm-123"},
	}
	migrations := model.MachineMigrationList{Items: []model.MachineMigration{{
		Metadata: model.ObjectMeta{Name: "db-move", Namespace: "prod"},
		Spec:     model.MachineMigrationSpec{MachineName: "db", TargetNode: "worker-2"},
		Status:   model.MachineMigrationStatus{Phase: "Succeeded"},
	}}}
	var deleteCalled, finalizerCleared bool
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machinemigrations":
			_ = json.NewEncoder(w).Encode(migrations)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
			var p struct {
				Metadata model.ObjectMeta `json:"metadata"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			if len(p.Metadata.Finalizers) == 0 {
				finalizerCleared = true
			}
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer ks.Close()
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && r.URL.Path == "/v1/vms/vm-123" {
			deleteCalled = true
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Error(w, "unexpected", http.StatusNotFound)
	}))
	defer fs.Close()

	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !deleteCalled {
		t.Fatal("expected cleanup to delete the FluxVM runtime once no in-flight migration targets this machine")
	}
	if !finalizerCleared {
		t.Fatal("expected the finalizer to be removed after a successful cleanup")
	}
}

func TestImageRootRejectsTraversal(t *testing.T) {
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "bad", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec:     model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/etc/shadow"}, Resources: model.ResourceSpec{CPU: "1", Memory: "1Gi"}, PowerState: "Running"},
		Status:   model.MachineStatus{Restart: &model.RestartStatus{Admitted: true}},
	}
	statusWasError := false
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodGet && (strings.Contains(r.URL.Path, "networksecuritygroups") || strings.Contains(r.URL.Path, "machinenetworkpolicies") || strings.Contains(r.URL.Path, "machinemigrations")):
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/bad/status":
			var p struct {
				Status model.MachineStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			statusWasError = p.Status.Phase == "Error"
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer ks.Close()
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/agents/sessions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		t.Fatal("FluxVM should not be called for rejected image path")
	}))
	defer fs.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, ImageRoot: "/var/lib/fluxvm/images", DefaultBackend: "qemu", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !statusWasError {
		t.Fatal("expected Error status for image outside allowed root")
	}
}

func TestAdoptOnlyNeverCreatesDuplicateRuntime(t *testing.T) {
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}, Annotations: map[string]string{model.AnnotationAdoptOnly: "true"}},
		Spec:     model.MachineSpec{NodeName: "worker-2", Image: model.ImageSpec{Path: "/images/db.qcow2"}, Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, Runtime: model.RuntimeSpec{Backend: "qemu"}, PowerState: "Running"},
		Status:   model.MachineStatus{Restart: &model.RestartStatus{Admitted: true}},
	}
	blocked := false
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
			var p struct {
				Status model.MachineStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			blocked = p.Status.Phase == "Blocked" && strings.Contains(p.Status.Message, "refusing to create a duplicate")
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinemigrations":
			http.NotFound(w, r)
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer ks.Close()
	createCalled := false
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/vms" {
			createCalled = true
		}
		if r.Method == http.MethodGet && r.URL.Path == "/v1/vms" {
			_ = json.NewEncoder(w).Encode([]fluxvm.Record{})
			return
		}
		http.Error(w, "unexpected", http.StatusNotFound)
	}))
	defer fs.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{NodeName: "worker-2", Kube: kc, Flux: fc, DefaultBackend: "qemu", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if createCalled {
		t.Fatal("adopt-only reconciliation must never create a new FluxVM runtime")
	}
	if !blocked {
		t.Fatal("expected Machine to be visibly Blocked when incoming runtime is absent")
	}
}

func TestDRAClaimMapsToAllowedVFIOBDF(t *testing.T) {
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "gpu", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec:     model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/gpu.qcow2"}, Resources: model.ResourceSpec{CPU: "4", Memory: "8Gi"}, Runtime: model.RuntimeSpec{Backend: "qemu"}, PowerState: "Running", DeviceClaims: []model.DeviceClaimReference{{Name: "gpu0"}}},
		Status:   model.MachineStatus{Restart: &model.RestartStatus{Admitted: true}},
	}
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/resource.k8s.io/v1/namespaces/prod/resourceclaims/gpu0":
			_ = json.NewEncoder(w).Encode(model.ResourceClaim{Metadata: model.ObjectMeta{Name: "gpu0", Namespace: "prod", Annotations: map[string]string{model.AnnotationVFIOBDF: "65:00.0"}}, Status: model.ResourceClaimStatus{Allocation: &model.ResourceClaimAllocation{}}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/gpu/status":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinemigrations":
			http.NotFound(w, r)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer ks.Close()
	var got fluxvm.CreateRequest
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms":
			_ = json.NewEncoder(w).Encode([]fluxvm.Record{})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/vms":
			_ = json.NewDecoder(r.Body).Decode(&got)
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "gpu-vm", Name: machine.RuntimeName(), Status: "Running"})
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer fs.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	allow, err := ParseVFIOAllowlist("0000:65:00.0")
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu", VFIOAllowlist: allow, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(got.VFIODevices) != 1 || got.VFIODevices[0] != "0000:65:00.0" {
		t.Fatalf("vfio_devices=%v", got.VFIODevices)
	}
}

// TestMultipleDRAClaimsMapToMultipleAllowedVFIOBDFs is the SR-IOV
// regression guard: resolveVFIODevices already loops over every entry in
// spec.deviceClaims, not just the first -- proving a Machine can combine
// a GPU passthrough claim with an SR-IOV NIC VF claim (or any two BDFs)
// in one create, with FluxVM's own CreateVmRequest.vfio_devices carrying
// both, distinct devices with no per-device-type code anywhere in this
// path.
func TestMultipleDRAClaimsMapToMultipleAllowedVFIOBDFs(t *testing.T) {
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "gpu-and-nic", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec: model.MachineSpec{
			NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/gpu.qcow2"}, Resources: model.ResourceSpec{CPU: "4", Memory: "8Gi"}, Runtime: model.RuntimeSpec{Backend: "qemu"}, PowerState: "Running",
			DeviceClaims: []model.DeviceClaimReference{{Name: "gpu0"}, {Name: "nic-vf0"}},
		},
		Status: model.MachineStatus{Restart: &model.RestartStatus{Admitted: true}},
	}
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/resource.k8s.io/v1/namespaces/prod/resourceclaims/gpu0":
			_ = json.NewEncoder(w).Encode(model.ResourceClaim{Metadata: model.ObjectMeta{Name: "gpu0", Namespace: "prod", Annotations: map[string]string{model.AnnotationVFIOBDF: "65:00.0"}}, Status: model.ResourceClaimStatus{Allocation: &model.ResourceClaimAllocation{}}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/resource.k8s.io/v1/namespaces/prod/resourceclaims/nic-vf0":
			// A real SR-IOV VF, already bound to vfio-pci on the host out of
			// band (see docs/guides/machine-sriov.md) -- resolved here via the
			// exact same manual kairon.zyvor.dev/vfio-bdf annotation fallback
			// a DRA-driver-less ResourceClaim for a GPU already uses above.
			_ = json.NewEncoder(w).Encode(model.ResourceClaim{Metadata: model.ObjectMeta{Name: "nic-vf0", Namespace: "prod", Annotations: map[string]string{model.AnnotationVFIOBDF: "81:10.1"}}, Status: model.ResourceClaimStatus{Allocation: &model.ResourceClaimAllocation{}}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/gpu-and-nic/status":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinemigrations":
			http.NotFound(w, r)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer ks.Close()
	var got fluxvm.CreateRequest
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms":
			_ = json.NewEncoder(w).Encode([]fluxvm.Record{})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/vms":
			_ = json.NewDecoder(r.Body).Decode(&got)
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "gpu-and-nic-vm", Name: machine.RuntimeName(), Status: "Running"})
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer fs.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	allow, err := ParseVFIOAllowlist("0000:65:00.0,0000:81:10.1")
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu", VFIOAllowlist: allow, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(got.VFIODevices) != 2 {
		t.Fatalf("expected both BDFs to reach FluxVM's own vfio_devices, got %v", got.VFIODevices)
	}
	want := map[string]bool{"0000:65:00.0": true, "0000:81:10.1": true}
	for _, bdf := range got.VFIODevices {
		if !want[bdf] {
			t.Fatalf("unexpected BDF %q in vfio_devices=%v", bdf, got.VFIODevices)
		}
	}
}

func TestDRAClaimFailsClosedWithoutAllowlist(t *testing.T) {
	machine := model.Machine{Metadata: model.ObjectMeta{Name: "gpu", Namespace: "prod", Finalizers: []string{model.Finalizer}}, Spec: model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/gpu.qcow2"}, Resources: model.ResourceSpec{CPU: "2", Memory: "4Gi"}, DeviceClaims: []model.DeviceClaimReference{{Name: "gpu0"}}}, Status: model.MachineStatus{Restart: &model.RestartStatus{Admitted: true}}}
	statusError := false
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/machines/gpu/status"):
			var p struct {
				Status model.MachineStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			statusError = p.Status.Phase == "Error" && strings.Contains(p.Status.Message, "VFIO_ALLOWLIST")
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinemigrations":
			http.NotFound(w, r)
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer ks.Close()
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/vms" {
			_ = json.NewEncoder(w).Encode([]fluxvm.Record{})
			return
		}
		if r.Method == http.MethodPost {
			t.Fatal("runtime create must not be attempted without a VFIO allowlist")
		}
		http.Error(w, "unexpected", http.StatusNotFound)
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
	if !statusError {
		t.Fatal("expected fail-closed Error status")
	}
}

type fakeSourceMigrator struct {
	startStatus migration.TransferStatus
	startErr    error
	starts      int
	last        migration.SourceRequest
	aborts      int
	lastAbortID string
}

func (f *fakeSourceMigrator) Start(_ context.Context, req migration.SourceRequest) (migration.TransferStatus, error) {
	f.starts++
	f.last = req
	return f.startStatus, f.startErr
}
func (f *fakeSourceMigrator) Status(context.Context, migration.Session, string) (migration.TransferStatus, error) {
	return f.startStatus, nil
}
func (f *fakeSourceMigrator) Abort(_ context.Context, _ migration.Session, transferID string) error {
	f.aborts++
	f.lastAbortID = transferID
	return nil
}

type fakePeerDestination struct {
	result      migration.PrepareResult
	commitErr   error
	abortErr    error
	prepares    int
	commits     int
	aborts      int
	lastSession migration.Session

	// diagnosis, when non-nil, makes this fake implement migration.Diagnosable.
	diagnosis    *migration.DiagnosisResult
	diagnosisErr error
	// diagnosisAfterCommit, when non-nil, replaces diagnosis once Commit ran.
	diagnosisAfterCommit *migration.DiagnosisResult
}

func (f *fakePeerDestination) Prepare(_ context.Context, session migration.Session) (migration.PrepareResult, error) {
	f.prepares++
	f.lastSession = session
	return f.result, nil
}
func (f *fakePeerDestination) Commit(context.Context, migration.Session) error {
	f.commits++
	return f.commitErr
}
func (f *fakePeerDestination) Abort(context.Context, migration.Session) error {
	f.aborts++
	return f.abortErr
}
func (f *fakePeerDestination) Diagnose(_ context.Context, session migration.Session) (migration.DiagnosisResult, error) {
	if f.diagnosisAfterCommit != nil && f.commits > 0 {
		return *f.diagnosisAfterCommit, f.diagnosisErr
	}
	if f.diagnosis == nil {
		return migration.DiagnosisResult{SessionPhase: session.Phase}, f.diagnosisErr
	}
	return *f.diagnosis, f.diagnosisErr
}

func TestSourceAgentPreparesTargetThenCompletesTransfer(t *testing.T) {
	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: true, Endpoint: "opaque://incoming/session", Backend: "test-adapter"}}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
	defer peerServer.Close()
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "xfer-1", Phase: "completed", RAMTotal: 4096, RAMTransferred: 4096}}
	status := runLiveAgentReconcile(t, peerServer, destination, source)
	if destination.prepares != 1 || destination.commits != 1 || destination.aborts != 0 {
		t.Fatalf("destination prepares=%d commits=%d aborts=%d", destination.prepares, destination.commits, destination.aborts)
	}
	if source.starts != 1 || source.last.Endpoint != "opaque://incoming/session" || source.last.Options.BandwidthMbps != 800 {
		t.Fatalf("source starts=%d request=%+v", source.starts, source.last)
	}
	if status.Phase != "Cutover" || status.RuntimeID != "vm-1" || status.SessionID == "" || status.TransferID != "xfer-1" || status.TransferPhase != "completed" {
		t.Fatalf("status=%+v", status)
	}
}

func TestSourceAgentPopulatesMigrationNetworkFromSpec(t *testing.T) {
	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: true, Endpoint: "opaque://incoming/session", Backend: "test-adapter"}}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
	defer peerServer.Close()
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "xfer-1", Phase: "completed"}}
	runLiveAgentReconcileWithNetwork(t, peerServer, source, "migration-fast")
	if destination.lastSession.MigrationNetwork != "migration-fast" {
		t.Fatalf("expected MigrationNetwork %q to flow from spec, got %q", "migration-fast", destination.lastSession.MigrationNetwork)
	}
}

func TestUnsupportedTargetBlocksBeforeSourceTransfer(t *testing.T) {
	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: false, Reason: "adapter unavailable"}}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
	defer peerServer.Close()
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "must-not-run", Phase: "completed"}}
	status := runLiveAgentReconcile(t, peerServer, destination, source)
	if source.starts != 0 {
		t.Fatalf("source transfer started %d times", source.starts)
	}
	if status.Phase != "Blocked" || !strings.Contains(status.Message, "source runtime was left untouched") {
		t.Fatalf("status=%+v", status)
	}
}

// runLiveAgentReconcileTrackingResume mirrors runLiveAgentReconcileWithNetwork
// but reports whether the source's own network migration quiesce was ever
// resumed (POST /v1/vms/{id}/network/migration/resume), to prove
// resumeSourceNetworkQuiesce actually fires on the paths that call it.
func runLiveAgentReconcileTrackingResume(t *testing.T, peerServer *httptest.Server, source *fakeSourceMigrator) (status model.MachineMigrationStatus, resumed bool) {
	t.Helper()
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec:     model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/db.qcow2"}, Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, Runtime: model.RuntimeSpec{Backend: "qemu"}, PowerState: "Running"},
		Status:   model.MachineStatus{RuntimeID: "vm-1", Phase: "Running", NodeName: "worker-1"},
	}
	item := model.MachineMigration{
		Metadata: model.ObjectMeta{Name: "move-db", Namespace: "prod", UID: "migration-uid-1"},
		Spec:     model.MachineMigrationSpec{MachineName: "db", Strategy: "live", Mode: "pre-copy"},
		Status:   model.MachineMigrationStatus{Phase: "Starting", SourceNode: "worker-1", TargetNode: "worker-2", EffectiveStrategy: "live"},
	}
	var migrationStatus model.MachineMigrationStatus
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinemigrations":
			_ = json.NewEncoder(w).Encode(model.MachineMigrationList{Items: []model.MachineMigration{item}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
			_ = json.NewEncoder(w).Encode(machine)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machinemigrations/move-db/status":
			var p struct {
				Status model.MachineMigrationStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			migrationStatus = p.Status
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer ks.Close()
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1":
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: machine.RuntimeName(), Status: "Running"})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/vms/vm-1/network/migration/quiesce":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1/network/migration/export":
			_, _ = w.Write([]byte("{}"))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/vms/vm-1/network/migration/resume":
			resumed = true
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer fs.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{
		NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu",
		MigrationPeer: migration.NewClient(peerServer.Client()), SourceMigrator: source,
		MigrationPeerURL: func(context.Context, string) (string, error) { return peerServer.URL, nil },
		Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	return migrationStatus, resumed
}

// TestBlockedLiveMigrationResumesSourceNetworkQuiesce proves the fix for a
// real bug: the source Machine stays the real, running VM when a migration
// is blocked (the destination has no live migration backend), so its
// network -- already quiesced moments earlier in the very same reconcile
// pass -- must be resumed rather than left stranded indefinitely.
func TestBlockedLiveMigrationResumesSourceNetworkQuiesce(t *testing.T) {
	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: false, Reason: "adapter unavailable"}}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
	defer peerServer.Close()
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "must-not-run", Phase: "completed"}}
	status, resumed := runLiveAgentReconcileTrackingResume(t, peerServer, source)
	if status.Phase != "Blocked" {
		t.Fatalf("status=%+v", status)
	}
	if !resumed {
		t.Fatal("expected source network migration quiesce to be resumed once the migration was blocked, but it was not")
	}
}

// TestFailedSourceTransferResumesSourceNetworkQuiesce proves the same fix
// for the far more common real-world case: the transfer itself starts, then
// fails or is cancelled mid-flight (network blip, target-side error). The
// source Machine keeps running unmigrated and must have its network
// resumed, not left quiesced through every future reconcile tick.
func TestFailedSourceTransferResumesSourceNetworkQuiesce(t *testing.T) {
	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: true, Endpoint: "opaque://incoming/session", Backend: "test-adapter"}}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
	defer peerServer.Close()
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "xfer-1", Phase: "failed", Message: "link dropped"}}
	status, resumed := runLiveAgentReconcileTrackingResume(t, peerServer, source)
	if status.Phase != "Failed" {
		t.Fatalf("status=%+v", status)
	}
	if !resumed {
		t.Fatal("expected source network migration quiesce to be resumed once the transfer failed, but it was not")
	}
}

func TestSourceStartFailureAbortsPreparedTarget(t *testing.T) {
	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: true, Endpoint: "opaque://incoming/session"}}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
	defer peerServer.Close()
	source := &fakeSourceMigrator{startErr: fmt.Errorf("source adapter start failed")}
	status := runLiveAgentReconcile(t, peerServer, destination, source)
	if destination.aborts != 1 {
		t.Fatalf("target aborts=%d, want 1", destination.aborts)
	}
	if status.Phase != "Failed" || !strings.Contains(status.Message, "source adapter start failed") {
		t.Fatalf("status=%+v", status)
	}
}

func TestCommitFailureStopsAtNeedsRecovery(t *testing.T) {
	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: true, Endpoint: "opaque://incoming/session"}, commitErr: fmt.Errorf("commit failed")}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
	defer peerServer.Close()
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "xfer-1", Phase: "completed"}}
	status := runLiveAgentReconcile(t, peerServer, destination, source)
	if status.Phase != "NeedsRecovery" || !strings.Contains(status.Message, "avoid split brain") {
		t.Fatalf("status=%+v", status)
	}
}

// TestRunningPhaseMigrationSendsHeartbeatToTarget proves the fix for the
// destination-session-leak gap named in ROADMAP.md: a live migration
// already in its "Running" (per-tick polling) phase must renew its
// destination session's heartbeat once per reconcile tick, so the
// target's Server.ReapStaleSessions (when HeartbeatTTL is configured)
// doesn't mistake an actively-transferring migration for one whose source
// crashed or was fenced.
func TestRunningPhaseMigrationSendsHeartbeatToTarget(t *testing.T) {
	item := model.MachineMigration{
		Metadata: model.ObjectMeta{Name: "move-db", Namespace: "prod", UID: "migration-uid-1"},
		Spec:     model.MachineMigrationSpec{MachineName: "db", Strategy: "live"},
	}
	sessionID := migrationSessionID(item)
	item.Status = model.MachineMigrationStatus{
		Phase: "Running", SourceNode: "worker-1", TargetNode: "worker-2", EffectiveStrategy: "live",
		RuntimeID: "vm-1", SessionID: sessionID, TransferID: "xfer-1",
	}
	store := migration.NewFileStore(t.TempDir())
	if err := store.Put(migration.Session{ID: sessionID, Namespace: "prod", Machine: "db", SourceNode: "worker-1", TargetNode: "worker-2", Phase: "Prepared"}); err != nil {
		t.Fatal(err)
	}
	destination := &fakePeerDestination{}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: store, Driver: destination}).Handler())
	defer peerServer.Close()

	before, err := store.Get(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)

	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec:     model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/db.qcow2"}, Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, Runtime: model.RuntimeSpec{Backend: "qemu"}, PowerState: "Running"},
		Status:   model.MachineStatus{RuntimeID: "vm-1", Phase: "Running", NodeName: "worker-1"},
	}
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "xfer-1", Phase: "running", RAMTotal: 4096, RAMTransferred: 1024}}
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinemigrations":
			_ = json.NewEncoder(w).Encode(model.MachineMigrationList{Items: []model.MachineMigration{item}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
			_ = json.NewEncoder(w).Encode(machine)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machinemigrations/move-db/status":
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer ks.Close()
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1" {
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: machine.RuntimeName(), Status: "Running"})
			return
		}
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}))
	defer fs.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{
		NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu",
		MigrationPeer: migration.NewClient(peerServer.Client()), SourceMigrator: source,
		MigrationPeerURL: func(context.Context, string) (string, error) { return peerServer.URL, nil },
		Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	after, err := store.Get(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !after.UpdatedAt.After(before.UpdatedAt) {
		t.Fatalf("expected the Running-phase reconcile tick to heartbeat the destination session: before=%v after=%v", before.UpdatedAt, after.UpdatedAt)
	}
	if after.Phase != "Prepared" {
		t.Fatalf("an in-progress transfer's heartbeat must not itself change the session phase, got %q", after.Phase)
	}
}

// TestCancelRunningLiveMigrationAborts proves reconcileMigration honors an
// operator's spec.cancel request against a healthy in-flight live
// migration: it must abort both the source transfer and the destination's
// prepared session, resume the source's own network quiesce (the source
// runtime is the one guaranteed-live copy of the guest and must never be
// left with its network stranded), and land the migration Cancelled --
// never touching the source runtime itself.
func TestCancelRunningLiveMigrationAborts(t *testing.T) {
	item := model.MachineMigration{
		Metadata: model.ObjectMeta{Name: "move-db", Namespace: "prod", UID: "migration-uid-1"},
		Spec:     model.MachineMigrationSpec{MachineName: "db", Strategy: "live", Cancel: true},
	}
	sessionID := migrationSessionID(item)
	item.Status = model.MachineMigrationStatus{
		Phase: "Running", SourceNode: "worker-1", TargetNode: "worker-2", EffectiveStrategy: "live",
		RuntimeID: "vm-1", SessionID: sessionID, TransferID: "xfer-1",
	}
	store := migration.NewFileStore(t.TempDir())
	if err := store.Put(migration.Session{ID: sessionID, Namespace: "prod", Machine: "db", SourceNode: "worker-1", TargetNode: "worker-2", Phase: "Prepared"}); err != nil {
		t.Fatal(err)
	}
	destination := &fakePeerDestination{}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: store, Driver: destination}).Handler())
	defer peerServer.Close()

	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec:     model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/db.qcow2"}, Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, Runtime: model.RuntimeSpec{Backend: "qemu"}, PowerState: "Running"},
		Status:   model.MachineStatus{RuntimeID: "vm-1", Phase: "Running", NodeName: "worker-1"},
	}
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "xfer-1", Phase: "running", RAMTotal: 4096, RAMTransferred: 1024}}
	var migrationStatus model.MachineMigrationStatus
	networkResumed := false
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinemigrations":
			_ = json.NewEncoder(w).Encode(model.MachineMigrationList{Items: []model.MachineMigration{item}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
			_ = json.NewEncoder(w).Encode(machine)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machinemigrations/move-db/status":
			var p struct {
				Status model.MachineMigrationStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			migrationStatus = p.Status
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer ks.Close()
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1":
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: machine.RuntimeName(), Status: "Running"})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/vms/vm-1/network/migration/resume":
			networkResumed = true
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer fs.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{
		NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu",
		MigrationPeer: migration.NewClient(peerServer.Client()), SourceMigrator: source,
		MigrationPeerURL: func(context.Context, string) (string, error) { return peerServer.URL, nil },
		Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if source.aborts != 1 || source.lastAbortID != "xfer-1" {
		t.Fatalf("source aborts=%d lastAbortID=%q, want 1 abort of xfer-1", source.aborts, source.lastAbortID)
	}
	if destination.aborts != 1 {
		t.Fatalf("destination aborts=%d, want 1", destination.aborts)
	}
	if source.starts != 0 {
		t.Fatalf("cancel must never start a new transfer, but Start was called %d time(s)", source.starts)
	}
	if !networkResumed {
		t.Fatal("expected cancel to resume the source's own network migration quiesce")
	}
	if migrationStatus.Phase != "Cancelled" {
		t.Fatalf("status.phase = %q, want Cancelled", migrationStatus.Phase)
	}
	if !strings.Contains(migrationStatus.Message, "source runtime was left untouched") {
		t.Fatalf("status.message = %q, expected it to note the source runtime was left untouched", migrationStatus.Message)
	}
}

// TestCancelDuringStartingSkipsPrepareEntirely proves that an operator who
// requests cancel before the very first agent tick on a "Starting" live
// migration gets the fast, safe path: no destination Prepare, no source
// Start -- the migration is simply marked Cancelled without ever touching
// either side, since there was never a session or transfer to abort.
func TestCancelDuringStartingSkipsPrepareEntirely(t *testing.T) {
	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: true, Endpoint: "opaque://incoming/session"}}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
	defer peerServer.Close()
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "must-not-run", Phase: "completed"}}

	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec:     model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/db.qcow2"}, Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, Runtime: model.RuntimeSpec{Backend: "qemu"}, PowerState: "Running"},
		Status:   model.MachineStatus{RuntimeID: "vm-1", Phase: "Running", NodeName: "worker-1"},
	}
	item := model.MachineMigration{
		Metadata: model.ObjectMeta{Name: "move-db", Namespace: "prod", UID: "migration-uid-1"},
		Spec:     model.MachineMigrationSpec{MachineName: "db", Strategy: "live", Cancel: true},
		Status:   model.MachineMigrationStatus{Phase: "Starting", SourceNode: "worker-1", TargetNode: "worker-2", EffectiveStrategy: "live"},
	}
	var migrationStatus model.MachineMigrationStatus
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinemigrations":
			_ = json.NewEncoder(w).Encode(model.MachineMigrationList{Items: []model.MachineMigration{item}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
			_ = json.NewEncoder(w).Encode(machine)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machinemigrations/move-db/status":
			var p struct {
				Status model.MachineMigrationStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			migrationStatus = p.Status
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer ks.Close()
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1" {
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: machine.RuntimeName(), Status: "Running"})
			return
		}
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}))
	defer fs.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{
		NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu",
		MigrationPeer: migration.NewClient(peerServer.Client()), SourceMigrator: source,
		MigrationPeerURL: func(context.Context, string) (string, error) { return peerServer.URL, nil },
		Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if destination.prepares != 0 {
		t.Fatalf("cancel before Starting ever ran must skip Prepare entirely, got %d prepare(s)", destination.prepares)
	}
	if source.starts != 0 {
		t.Fatalf("cancel before Starting ever ran must skip Start entirely, got %d start(s)", source.starts)
	}
	if migrationStatus.Phase != "Cancelled" {
		t.Fatalf("status.phase = %q, want Cancelled", migrationStatus.Phase)
	}
}

// TestRunningPhaseMigrationToleratesHeartbeatFailure proves the heartbeat
// call is best-effort, matching resumeSourceNetworkQuiesce's own
// convention: a target that's unreachable or errors on the heartbeat route
// must never fail the whole reconcile over a missed liveness ping -- the
// transfer itself keeps progressing based on the source's own polled
// status regardless.
func TestRunningPhaseMigrationToleratesHeartbeatFailure(t *testing.T) {
	item := model.MachineMigration{
		Metadata: model.ObjectMeta{Name: "move-db", Namespace: "prod", UID: "migration-uid-1"},
		Spec:     model.MachineMigrationSpec{MachineName: "db", Strategy: "live"},
	}
	sessionID := migrationSessionID(item)
	item.Status = model.MachineMigrationStatus{
		Phase: "Running", SourceNode: "worker-1", TargetNode: "worker-2", EffectiveStrategy: "live",
		RuntimeID: "vm-1", SessionID: sessionID, TransferID: "xfer-1",
	}
	// A peer that 500s on every request -- the heartbeat call will fail,
	// but nothing else in the "Running" branch calls MigrationPeer.
	brokenPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "peer unavailable", http.StatusInternalServerError)
	}))
	defer brokenPeer.Close()

	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec:     model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/db.qcow2"}, Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, Runtime: model.RuntimeSpec{Backend: "qemu"}, PowerState: "Running"},
		Status:   model.MachineStatus{RuntimeID: "vm-1", Phase: "Running", NodeName: "worker-1"},
	}
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "xfer-1", Phase: "running", RAMTotal: 4096, RAMTransferred: 1024}}
	var migrationStatus model.MachineMigrationStatus
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinemigrations":
			_ = json.NewEncoder(w).Encode(model.MachineMigrationList{Items: []model.MachineMigration{item}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
			_ = json.NewEncoder(w).Encode(machine)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machinemigrations/move-db/status":
			var p struct {
				Status model.MachineMigrationStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			migrationStatus = p.Status
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer ks.Close()
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1" {
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: machine.RuntimeName(), Status: "Running"})
			return
		}
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}))
	defer fs.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{
		NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu",
		MigrationPeer: migration.NewClient(brokenPeer.Client()), SourceMigrator: source,
		MigrationPeerURL: func(context.Context, string) (string, error) { return brokenPeer.URL, nil },
		Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatalf("a missed heartbeat must not fail the reconcile: %v", err)
	}
	if migrationStatus.Phase != "Running" || migrationStatus.RAMTransferred != 1024 {
		t.Fatalf("expected the transfer to keep progressing despite the heartbeat failure, got %+v", migrationStatus)
	}
}

func TestRunningMigrationSurvivesATransientAPIError(t *testing.T) {
	item := model.MachineMigration{
		Metadata: model.ObjectMeta{Name: "move-db", Namespace: "prod", UID: "migration-uid-1"},
		Spec:     model.MachineMigrationSpec{MachineName: "db", Strategy: "live"},
		Status: model.MachineMigrationStatus{
			Phase: "Running", SourceNode: "worker-1", TargetNode: "worker-2", EffectiveStrategy: "live",
			RuntimeID: "vm-1", SessionID: "kmm-1", TransferID: "xfer-1",
		},
	}
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec:     model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/db.qcow2"}, Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, Runtime: model.RuntimeSpec{Backend: "qemu"}, PowerState: "Running"},
		Status:   model.MachineStatus{RuntimeID: "vm-1", Phase: "Running", NodeName: "worker-1"},
	}
	for _, code := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		var patched []model.MachineMigrationStatus
		ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
				_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
			case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
				w.WriteHeader(http.StatusOK)
			case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinemigrations":
				_ = json.NewEncoder(w).Encode(model.MachineMigrationList{Items: []model.MachineMigration{item}})
			case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
				http.Error(w, "etcdserver: request timed out", code)
			case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machinemigrations/move-db/status":
				var p struct {
					Status model.MachineMigrationStatus `json:"status"`
				}
				_ = json.NewDecoder(r.Body).Decode(&p)
				patched = append(patched, p.Status)
				w.WriteHeader(http.StatusOK)
			default:
				http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
			}
		}))
		fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1" {
				_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: machine.RuntimeName(), Status: "Running"})
				return
			}
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}))
		kc, _ := kube.New(ks.URL, "", "", false)
		kc.HTTP = ks.Client()
		fc := fluxvm.New(fs.URL, "")
		fc.HTTP = fs.Client()
		a := &Agent{
			NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu",
			MigrationPeer: migration.NewClient(http.DefaultClient), SourceMigrator: &fakeSourceMigrator{},
			MigrationPeerURL: func(context.Context, string) (string, error) { return "http://127.0.0.1:1", nil },
			Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
		}
		if err := a.Reconcile(context.Background()); err != nil {
			t.Fatalf("HTTP %d: reconcile: %v", code, err)
		}
		if len(patched) != 0 {
			t.Fatalf("HTTP %d: a transient API error must leave the migration alone, got patches %+v", code, patched)
		}
		ks.Close()
		fs.Close()
	}
}

// requireEncryptedForTest sets Agent.RequireEncryptedDataPlane for the live
// reconcile helpers below; tests that need it set it and restore via Cleanup.
var requireEncryptedForTest, fallbackToColdForTest bool

// onStopForTest is spec.image.onStop for the cold fallback tests.
var onStopForTest = model.DiskOnStopDiscard

// machinePatchForTest records the last PATCH body sent to Machine db.
var machinePatchForTest string

func runLiveAgentReconcile(t *testing.T, peerServer *httptest.Server, _ *fakePeerDestination, source *fakeSourceMigrator) model.MachineMigrationStatus {
	t.Helper()
	return runLiveAgentReconcileWithNetwork(t, peerServer, source, "")
}

func runLiveAgentReconcileWithNetwork(t *testing.T, peerServer *httptest.Server, source *fakeSourceMigrator, migrationNetwork string) model.MachineMigrationStatus {
	t.Helper()
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec:     model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/db.qcow2"}, Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, Runtime: model.RuntimeSpec{Backend: "qemu"}, PowerState: "Running"},
		Status:   model.MachineStatus{RuntimeID: "vm-1", Phase: "Running", NodeName: "worker-1"},
	}
	if fallbackToColdForTest {
		machine.Spec.Image.OnStop = onStopForTest
	}
	item := model.MachineMigration{
		Metadata: model.ObjectMeta{Name: "move-db", Namespace: "prod", UID: "migration-uid-1"},
		Spec:     model.MachineMigrationSpec{MachineName: "db", Strategy: "live", Mode: "pre-copy", BandwidthMbps: 800, MigrationNetwork: migrationNetwork, FallbackToCold: fallbackToColdForTest},
		Status:   model.MachineMigrationStatus{Phase: "Starting", SourceNode: "worker-1", TargetNode: "worker-2", EffectiveStrategy: "live"},
	}
	var migrationStatus model.MachineMigrationStatus
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinemigrations":
			_ = json.NewEncoder(w).Encode(model.MachineMigrationList{Items: []model.MachineMigration{item}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
			_ = json.NewEncoder(w).Encode(machine)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
			body, _ := io.ReadAll(r.Body)
			machinePatchForTest = string(body)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machinemigrations/move-db/status":
			var p struct {
				Status model.MachineMigrationStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			migrationStatus = p.Status
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer ks.Close()
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1" {
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: machine.RuntimeName(), Status: "Running"})
			return
		}
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}))
	defer fs.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{
		RequireEncryptedDataPlane: requireEncryptedForTest,
		NodeName:                  "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu",
		MigrationPeer: migration.NewClient(peerServer.Client()), SourceMigrator: source,
		MigrationPeerURL: func(context.Context, string) (string, error) { return peerServer.URL, nil },
		Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	return migrationStatus
}

// runNeedsRecoveryReconcile drives a single reconcile of a migration already
// parked in NeedsRecovery, with sourceNode/targetNode/sessionID/runtimeID
// pre-populated (as a real Starting-phase reconcile would have left them).
// storedSessionPhase seeds the peer server's own session store, mirroring
// what the destination's Commit sequence would have actually left behind.
func runNeedsRecoveryReconcile(t *testing.T, recovery *model.MachineMigrationRecoverySpec, destination *fakePeerDestination, storedSessionPhase string, fluxHandler http.HandlerFunc) model.MachineMigrationStatus {
	t.Helper()
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Finalizers: []string{model.Finalizer}},
		Spec:     model.MachineSpec{NodeName: "worker-1", Image: model.ImageSpec{Path: "/images/db.qcow2"}, Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, Runtime: model.RuntimeSpec{Backend: "qemu"}, PowerState: "Running"},
		Status:   model.MachineStatus{RuntimeID: "vm-1", Phase: "Running", NodeName: "worker-1"},
	}
	item := model.MachineMigration{
		Metadata: model.ObjectMeta{Name: "move-db", Namespace: "prod", UID: "migration-uid-1"},
		Spec:     model.MachineMigrationSpec{MachineName: "db", Strategy: "live", Recovery: recovery},
		Status: model.MachineMigrationStatus{
			Phase: "NeedsRecovery", SourceNode: "worker-1", TargetNode: "worker-2", EffectiveStrategy: "live",
			RuntimeID: "vm-1", SessionID: "sess-1",
		},
	}
	store := migration.NewFileStore(t.TempDir())
	if err := store.Put(migration.Session{ID: "sess-1", Namespace: "prod", Machine: "db", SourceNode: "worker-1", TargetNode: "worker-2", Phase: storedSessionPhase}); err != nil {
		t.Fatal(err)
	}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: store, Driver: destination}).Handler())
	defer peerServer.Close()

	var migrationStatus model.MachineMigrationStatus
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinemigrations":
			_ = json.NewEncoder(w).Encode(model.MachineMigrationList{Items: []model.MachineMigration{item}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machinemigrations/move-db/status":
			var p struct {
				Status model.MachineMigrationStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			migrationStatus = p.Status
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer ks.Close()
	fs := httptest.NewServer(fluxHandler)
	defer fs.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{
		NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu",
		MigrationPeer:    migration.NewClient(peerServer.Client()),
		MigrationPeerURL: func(context.Context, string) (string, error) { return peerServer.URL, nil },
		Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	return migrationStatus
}

func defaultNeedsRecoveryFluxHandler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1" {
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: "kairon-prod-db", Status: "Running"})
			return
		}
		if r.Method == http.MethodDelete && r.URL.Path == "/v1/vms/vm-1" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}
}

func TestNeedsRecoveryDiagnosisPopulatesStatus(t *testing.T) {
	destination := &fakePeerDestination{diagnosis: &migration.DiagnosisResult{SessionPhase: "Prepared", DestinationRuntimeFound: true, DestinationRuntimeStatus: "Running"}}
	status := runNeedsRecoveryReconcile(t, nil, destination, "Prepared", defaultNeedsRecoveryFluxHandler(t))
	if status.Phase != "NeedsRecovery" {
		t.Fatalf("expected phase to stay NeedsRecovery with no spec.recovery set, got %+v", status)
	}
	if status.Recovery == nil {
		t.Fatal("expected status.Recovery to be populated")
	}
	if status.Recovery.SourceRuntimeStatus != "Running" {
		t.Errorf("expected sourceRuntimeStatus=Running, got %q", status.Recovery.SourceRuntimeStatus)
	}
	if status.Recovery.DestinationSessionPhase != "Prepared" || !status.Recovery.DestinationRuntimeFound || status.Recovery.DestinationRuntimeStatus != "Running" {
		t.Errorf("unexpected recovery diagnosis: %+v", status.Recovery)
	}
	if status.Recovery.DiagnosedAt == nil {
		t.Error("expected DiagnosedAt to be set")
	}
}

func TestNeedsRecoveryRejectsMismatchedDiagnosis(t *testing.T) {
	destination := &fakePeerDestination{diagnosis: &migration.DiagnosisResult{DestinationRuntimeFound: false}}
	recovery := &model.MachineMigrationRecoverySpec{
		Action:                model.RecoveryActionConfirmDestinationCommitted,
		AcknowledgedDiagnosis: model.RecoveryDiagnosisDestinationNotCommitted,
		Reason:                "I saw the destination was not running",
	}
	status := runNeedsRecoveryReconcile(t, recovery, destination, "Prepared", defaultNeedsRecoveryFluxHandler(t))
	if status.Phase != "NeedsRecovery" {
		t.Fatalf("expected phase to stay NeedsRecovery on a mismatched diagnosis, got %+v", status)
	}
	if !strings.Contains(status.Message, "does not match") {
		t.Errorf("expected a mismatch rejection message, got %q", status.Message)
	}
	if destination.commits != 0 || destination.aborts != 0 {
		t.Errorf("expected no commit/abort to be attempted, got commits=%d aborts=%d", destination.commits, destination.aborts)
	}
}

func TestNeedsRecoveryConfirmCommittedTransitionsToCutover(t *testing.T) {
	destination := &fakePeerDestination{diagnosis: &migration.DiagnosisResult{DestinationRuntimeFound: true, DestinationRuntimeStatus: "Running"}}
	recovery := &model.MachineMigrationRecoverySpec{
		Action:                model.RecoveryActionConfirmDestinationCommitted,
		AcknowledgedDiagnosis: model.RecoveryDiagnosisDestinationCommitted,
		Reason:                "Confirmed the guest is running on the destination via console",
	}
	status := runNeedsRecoveryReconcile(t, recovery, destination, "Prepared", defaultNeedsRecoveryFluxHandler(t))
	if status.Phase != "Cutover" {
		t.Fatalf("expected phase Cutover, got %+v", status)
	}
	if destination.commits != 1 {
		t.Errorf("expected exactly one commit retry, got %d", destination.commits)
	}
	if status.Recovery == nil || status.Recovery.AppliedAction != model.RecoveryActionConfirmDestinationCommitted || status.Recovery.AppliedAt == nil {
		t.Errorf("expected an audit record of the applied action, got %+v", status.Recovery)
	}
}

func TestNeedsRecoveryConfirmNotCommittedRetriesThenFails(t *testing.T) {
	destination := &fakePeerDestination{commitErr: fmt.Errorf("destination rejects commit: unknown session")}
	recovery := &model.MachineMigrationRecoverySpec{
		Action:                model.RecoveryActionConfirmDestinationNotCommitted,
		AcknowledgedDiagnosis: model.RecoveryDiagnosisDestinationNotCommitted,
		Reason:                "Destination FluxVM has no record of this VM",
	}
	status := runNeedsRecoveryReconcile(t, recovery, destination, "Prepared", defaultNeedsRecoveryFluxHandler(t))
	if status.Phase != "Failed" {
		t.Fatalf("expected phase Failed after the retried commit also fails, got %+v", status)
	}
	if destination.commits != 1 {
		t.Errorf("expected exactly one retried commit attempt, got %d", destination.commits)
	}
	if destination.aborts != 1 {
		t.Errorf("expected an abort after the retried commit failed, got %d", destination.aborts)
	}
}

// failIfSourceDeleted is a flux handler that serves the source runtime and
// fails the test on any attempt to delete it.
func failIfSourceDeleted(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1":
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: "kairon-prod-db", Status: "Running"})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/vms/vm-1":
			t.Error("the source runtime must not be deleted while the destination runtime is failed")
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}
}

func TestNeedsRecoveryRefusesWhileDestinationRuntimeFailed(t *testing.T) {
	for _, action := range []struct{ action, ack string }{
		{model.RecoveryActionConfirmDestinationNotCommitted, model.RecoveryDiagnosisDestinationNotCommitted},
		{model.RecoveryActionConfirmDestinationCommitted, model.RecoveryDiagnosisDestinationCommitted},
	} {
		t.Run(action.action, func(t *testing.T) {
			destination := &fakePeerDestination{diagnosis: &migration.DiagnosisResult{SessionPhase: "Prepared", DestinationRuntimeFound: true, DestinationRuntimeStatus: "failed"}}
			recovery := &model.MachineMigrationRecoverySpec{Action: action.action, AcknowledgedDiagnosis: action.ack, Reason: "operator attestation"}
			status := runNeedsRecoveryReconcile(t, recovery, destination, "Prepared", failIfSourceDeleted(t))
			if status.Phase != "NeedsRecovery" {
				t.Fatalf("expected the migration to stay NeedsRecovery, got %+v", status)
			}
			if !strings.Contains(status.Message, "recovery refused") || !strings.Contains(status.Message, "failed") {
				t.Errorf("expected a refusal naming the failed destination runtime, got %q", status.Message)
			}
			if destination.commits != 0 || destination.aborts != 0 {
				t.Errorf("expected no commit or abort, got commits=%d aborts=%d", destination.commits, destination.aborts)
			}
			if status.Recovery != nil && status.Recovery.AppliedAction != "" {
				t.Errorf("a refused action must not be recorded as applied, got %+v", status.Recovery)
			}
		})
	}
}

func TestNeedsRecoveryNotCommittedKeepsSourceWhenCommitSucceedsButDestinationFailed(t *testing.T) {
	destination := &fakePeerDestination{
		diagnosis:            &migration.DiagnosisResult{SessionPhase: "Prepared", DestinationRuntimeFound: true, DestinationRuntimeStatus: "creating"},
		diagnosisAfterCommit: &migration.DiagnosisResult{SessionPhase: "Committed", DestinationRuntimeFound: true, DestinationRuntimeStatus: "failed"},
	}
	recovery := &model.MachineMigrationRecoverySpec{
		Action:                model.RecoveryActionConfirmDestinationNotCommitted,
		AcknowledgedDiagnosis: model.RecoveryDiagnosisDestinationNotCommitted,
		Reason:                "control-plane port was firewalled during Running",
	}
	status := runNeedsRecoveryReconcile(t, recovery, destination, "Prepared", failIfSourceDeleted(t))
	if status.Phase != "NeedsRecovery" {
		t.Fatalf("expected the migration to stay NeedsRecovery, got %+v", status)
	}
	if !strings.Contains(status.Message, "recovery paused") {
		t.Errorf("expected a paused-recovery message, got %q", status.Message)
	}
	if destination.commits != 1 {
		t.Errorf("expected the retried commit to have run once, got %d", destination.commits)
	}
}

func TestNeedsRecoveryForceAbortLeavesSourceRuntimeAlone(t *testing.T) {
	destination := &fakePeerDestination{}
	fluxCalls := map[string]int{}
	fluxHandler := func(w http.ResponseWriter, r *http.Request) {
		fluxCalls[r.Method+" "+r.URL.Path]++
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1":
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: "kairon-prod-db", Status: "Running"})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/vms/vm-1":
			t.Error("ForceAbort must never delete the source runtime")
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}
	recovery := &model.MachineMigrationRecoverySpec{
		Action:                model.RecoveryActionForceAbort,
		AcknowledgedDiagnosis: model.RecoveryDiagnosisUnknown,
		Reason:                "Cannot determine which side is authoritative; forcing abort as an escape hatch",
	}
	status := runNeedsRecoveryReconcile(t, recovery, destination, "Prepared", fluxHandler)
	if status.Phase != "Failed" {
		t.Fatalf("expected phase Failed, got %+v", status)
	}
	if destination.aborts != 1 {
		t.Errorf("expected exactly one abort, got %d", destination.aborts)
	}
	if fluxCalls["DELETE /v1/vms/vm-1"] != 0 {
		t.Errorf("expected the source runtime to never be deleted, got %d DELETE calls", fluxCalls["DELETE /v1/vms/vm-1"])
	}
}

func TestUnencryptedDataPlaneBlocksWhenRequired(t *testing.T) {
	requireEncryptedForTest = true
	t.Cleanup(func() { requireEncryptedForTest = false })
	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: true, Endpoint: "127.0.0.1:49152", DataPlaneEncrypted: false}}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
	defer peerServer.Close()
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "must-not-run", Phase: "completed"}}
	status := runLiveAgentReconcile(t, peerServer, destination, source)
	if source.starts != 0 {
		t.Fatalf("source transfer started %d times over an unencrypted data plane", source.starts)
	}
	if status.Phase != "Blocked" || !strings.Contains(status.Message, "not encrypted") {
		t.Fatalf("status=%+v", status)
	}
	if destination.aborts != 1 {
		t.Fatalf("prepared target aborted %d times, want 1", destination.aborts)
	}
}

func TestFallbackToColdWhenTargetHasNoLiveBackend(t *testing.T) {
	fallbackToColdForTest = true
	machinePatchForTest = ""
	t.Cleanup(func() { fallbackToColdForTest = false; machinePatchForTest = "" })
	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: false, Reason: "adapter unavailable"}}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
	defer peerServer.Close()
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "must-not-run", Phase: "completed"}}
	status := runLiveAgentReconcile(t, peerServer, destination, source)
	if source.starts != 0 {
		t.Fatalf("source transfer started %d times", source.starts)
	}
	if status.Phase != "Stopping" || status.EffectiveStrategy != "cold" || !strings.Contains(status.Message, "falling back to cold") {
		t.Fatalf("status=%+v", status)
	}
	if !strings.Contains(machinePatchForTest, `"powerState":"Stopped"`) {
		t.Fatalf("machine patch = %q, want powerState Stopped", machinePatchForTest)
	}
}

// flakyCommit wraps a migration peer handler so the first `drop` commit
// requests are cut off at the connection. With processFirst the real handler
// has already handled the request (the destination committed; only the
// response is lost).
func flakyCommit(next http.Handler, drop int, processFirst bool, seen *int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/commit") {
			next.ServeHTTP(w, r)
			return
		}
		*seen++
		if *seen > drop {
			next.ServeHTTP(w, r)
			return
		}
		if processFirst {
			next.ServeHTTP(httptest.NewRecorder(), r)
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "no hijack", http.StatusInternalServerError)
			return
		}
		conn, _, err := hj.Hijack()
		if err == nil {
			_ = conn.Close()
		}
	})
}

func TestCommitDroppedInTransitIsRepeatedAndSucceeds(t *testing.T) {
	old := commitRetryDelay
	commitRetryDelay = time.Millisecond
	defer func() { commitRetryDelay = old }()

	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: true, Endpoint: "opaque://incoming/session"}}
	var seen int
	handler := (&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler()
	peerServer := httptest.NewServer(flakyCommit(handler, 1, false, &seen))
	defer peerServer.Close()
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "xfer-1", Phase: "completed"}}

	status := runLiveAgentReconcile(t, peerServer, destination, source)
	if status.Phase == "NeedsRecovery" {
		t.Fatalf("a commit dropped once in transit must be repeated, not parked: %+v", status)
	}
	if seen != 2 || destination.commits != 1 {
		t.Fatalf("commit requests seen=%d driver commits=%d, want 2 requests and 1 driver commit", seen, destination.commits)
	}
}

func TestCommitResponseLostIsDetectedFromTheDestinationRecord(t *testing.T) {
	old := commitRetryDelay
	commitRetryDelay = time.Millisecond
	defer func() { commitRetryDelay = old }()

	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: true, Endpoint: "opaque://incoming/session"}}
	var seen int
	handler := (&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler()
	peerServer := httptest.NewServer(flakyCommit(handler, 5, true, &seen)) // every response is lost
	defer peerServer.Close()
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "xfer-1", Phase: "completed"}}

	status := runLiveAgentReconcile(t, peerServer, destination, source)
	if status.Phase == "NeedsRecovery" {
		t.Fatalf("the destination committed; losing the response must not park the migration: %+v", status)
	}
	if destination.commits != 1 {
		t.Fatalf("driver commits=%d, want exactly 1 (the repeat must not commit twice)", destination.commits)
	}
}

func TestCommitHTTPErrorIsNotRepeated(t *testing.T) {
	old := commitRetryDelay
	commitRetryDelay = time.Millisecond
	defer func() { commitRetryDelay = old }()

	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: true, Endpoint: "opaque://incoming/session"}, commitErr: fmt.Errorf("receiver failed")}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
	defer peerServer.Close()
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "xfer-1", Phase: "completed"}}

	status := runLiveAgentReconcile(t, peerServer, destination, source)
	if status.Phase != "NeedsRecovery" {
		t.Fatalf("a destination that answers with an error must still park the migration: %+v", status)
	}
	if destination.commits != 1 {
		t.Fatalf("driver commits=%d, want 1: an HTTP error answer is final", destination.commits)
	}
}

func forceAbortFlux(t *testing.T, resumes *int, resumeStatus int) func(http.ResponseWriter, *http.Request) {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1":
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: "kairon-prod-db", Status: "Running"})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/vms/vm-1/resume":
			*resumes++
			if resumeStatus != http.StatusOK {
				http.Error(w, "boom", resumeStatus)
				return
			}
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: "kairon-prod-db", Status: "Running"})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/vms/vm-1":
			t.Error("the source runtime must never be deleted by a recovery abort")
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}
}

func forceAbortRecovery() *model.MachineMigrationRecoverySpec {
	return &model.MachineMigrationRecoverySpec{
		Action:                model.RecoveryActionForceAbort,
		AcknowledgedDiagnosis: model.RecoveryDiagnosisDestinationNotCommitted,
		Reason:                "commit failed in transit; destination runtime failed; source still present",
	}
}

// A source whose transfer completed is paused (QEMU postmigrate) while every
// status still says Running, so an abort that left it alone froze the guest
// silently. After the destination abort succeeds the source must be resumed.
func TestForceAbortResumesTheSourceOnceTheDestinationIsAborted(t *testing.T) {
	var resumes int
	destination := &fakePeerDestination{}
	status := runNeedsRecoveryReconcile(t, forceAbortRecovery(), destination, "Prepared", forceAbortFlux(t, &resumes, http.StatusOK))
	if status.Phase != "Failed" || destination.aborts != 1 {
		t.Fatalf("phase=%q aborts=%d", status.Phase, destination.aborts)
	}
	if resumes != 1 {
		t.Fatalf("source resumes=%d, want 1", resumes)
	}
	if !strings.Contains(status.Message, "source runtime was resumed") {
		t.Fatalf("message = %q", status.Message)
	}
}

// If the destination may have committed (its abort is refused), the source is
// not the only copy and must stay as it is.
func TestForceAbortDoesNotResumeTheSourceWhenTheDestinationAbortFails(t *testing.T) {
	var resumes int
	destination := &fakePeerDestination{abortErr: fmt.Errorf("cannot abort a committed session")}
	status := runNeedsRecoveryReconcile(t, forceAbortRecovery(), destination, "Prepared", forceAbortFlux(t, &resumes, http.StatusOK))
	if status.Phase != "Failed" {
		t.Fatalf("phase=%q", status.Phase)
	}
	if resumes != 0 {
		t.Fatalf("source resumes=%d, want 0 when the destination abort failed", resumes)
	}
	if !strings.Contains(status.Message, "destination abort failed") {
		t.Fatalf("message = %q", status.Message)
	}
}

func TestForceAbortReportsWhenTheSourceCannotBeResumed(t *testing.T) {
	var resumes int
	destination := &fakePeerDestination{}
	status := runNeedsRecoveryReconcile(t, forceAbortRecovery(), destination, "Prepared", forceAbortFlux(t, &resumes, http.StatusInternalServerError))
	if status.Phase != "Failed" || resumes != 1 {
		t.Fatalf("phase=%q resumes=%d", status.Phase, resumes)
	}
	if !strings.Contains(status.Message, "could not be resumed") {
		t.Fatalf("message = %q", status.Message)
	}
}

func TestFailedDestinationBeforeCommitIsAbortedAndTheSourceKept(t *testing.T) {
	old := commitRetryDelay
	commitRetryDelay = time.Millisecond
	defer func() { commitRetryDelay = old }()

	destination := &fakePeerDestination{
		result:    migration.PrepareResult{TransferSupported: true, Endpoint: "opaque://incoming/session"},
		commitErr: fmt.Errorf("receiver failed"),
		diagnosis: &migration.DiagnosisResult{SessionPhase: "Prepared", DestinationRuntimeFound: true, DestinationRuntimeStatus: "failed"},
	}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
	defer peerServer.Close()
	source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "xfer-1", Phase: "completed"}}

	status := runLiveAgentReconcile(t, peerServer, destination, source)
	if status.Phase != "Failed" {
		t.Fatalf("a destination that failed before commit must end Failed, not park: %+v", status)
	}
	if destination.aborts != 1 {
		t.Fatalf("destination aborts=%d, want 1", destination.aborts)
	}
	if !strings.Contains(status.Message, "destination runtime failed before commit") {
		t.Fatalf("message = %q", status.Message)
	}
}

func TestUncertainDestinationStillParksInNeedsRecovery(t *testing.T) {
	for name, diag := range map[string]*migration.DiagnosisResult{
		"runtime still creating": {SessionPhase: "Prepared", DestinationRuntimeFound: true, DestinationRuntimeStatus: "creating"},
		"runtime missing":        {SessionPhase: "Prepared", DestinationRuntimeFound: false},
		"session committed":      {SessionPhase: "Committed", DestinationRuntimeFound: true, DestinationRuntimeStatus: "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			destination := &fakePeerDestination{
				result:    migration.PrepareResult{TransferSupported: true, Endpoint: "opaque://incoming/session"},
				commitErr: fmt.Errorf("commit failed"),
				diagnosis: diag,
			}
			peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
			defer peerServer.Close()
			source := &fakeSourceMigrator{startStatus: migration.TransferStatus{TransferID: "xfer-1", Phase: "completed"}}

			status := runLiveAgentReconcile(t, peerServer, destination, source)
			if status.Phase != "NeedsRecovery" {
				t.Fatalf("%s: phase=%q, want NeedsRecovery", name, status.Phase)
			}
			if destination.aborts != 0 {
				t.Fatalf("%s: the destination must not be aborted when its state is uncertain, aborts=%d", name, destination.aborts)
			}
		})
	}
}

// A finalizer list that went stale during teardown is re-read, not re-written.
func TestRemoveMachineFinalizerRetriesOnStaleList(t *testing.T) {
	current := model.Machine{Metadata: model.ObjectMeta{Name: "web", Namespace: "default", ResourceVersion: "2", Finalizers: []string{model.Finalizer}}}
	var patched []string
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(current)
			return
		}
		body, _ := io.ReadAll(r.Body)
		patched = append(patched, string(body))
		if len(patched) == 1 {
			http.Error(w, "no new finalizers can be added if the object is being deleted", http.StatusUnprocessableEntity)
		}
	}))
	defer ks.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	a := &Agent{Kube: kc}
	stale := current
	stale.Metadata.ResourceVersion = "1"
	stale.Metadata.Finalizers = []string{"foregroundDeletion", model.Finalizer}
	if err := a.removeMachineFinalizer(context.Background(), stale); err != nil {
		t.Fatal(err)
	}
	if len(patched) != 2 || strings.Contains(patched[1], "foregroundDeletion") || !strings.Contains(patched[1], `"resourceVersion":"2"`) {
		t.Fatalf("patches = %q", patched)
	}
}

func TestFallbackToColdKeepsAnImageBootedDisk(t *testing.T) {
	fallbackToColdForTest, onStopForTest, machinePatchForTest = true, "", ""
	t.Cleanup(func() {
		fallbackToColdForTest, onStopForTest, machinePatchForTest = false, model.DiskOnStopDiscard, ""
	})
	destination := &fakePeerDestination{result: migration.PrepareResult{TransferSupported: false, Reason: "adapter unavailable"}}
	peerServer := httptest.NewServer((&migration.Server{NodeName: "worker-2", Store: migration.NewFileStore(t.TempDir()), Driver: destination}).Handler())
	defer peerServer.Close()
	status := runLiveAgentReconcile(t, peerServer, destination, &fakeSourceMigrator{})
	if status.Phase != "Failed" || !strings.Contains(status.Message, "only on the source node") || machinePatchForTest != "" {
		t.Fatalf("status=%+v patch=%q", status, machinePatchForTest)
	}
}

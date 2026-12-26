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
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/csinode"
	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/migration"
	"github.com/zyvorai/kairon/internal/model"
)

func bootVolumeMachine(readOnly bool) model.Machine {
	return model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod"},
		Spec: model.MachineSpec{
			NodeName: "worker-1", PowerState: "Running",
			Resources: model.ResourceSpec{CPU: "1", Memory: "1Gi"},
			Runtime:   model.RuntimeSpec{Backend: "qemu"},
			Volumes:   []model.MachineVolume{{Name: "root", ClaimName: "root-pvc", ReadOnly: readOnly}},
		},
		Status: model.MachineStatus{Restart: &model.RestartStatus{Admitted: true}},
	}
}

// volumeKube serves the claim and volume of bootVolumeMachine, plus whatever
// extra handles.
func volumeKube(t *testing.T, pv model.PersistentVolume, extra http.HandlerFunc) *kube.Client {
	t.Helper()
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/prod/persistentvolumeclaims/root-pvc":
			_ = json.NewEncoder(w).Encode(model.PersistentVolumeClaim{
				Spec:   model.PersistentVolumeClaimSpec{VolumeName: "pv-root"},
				Status: model.PersistentVolumeClaimStatus{Phase: "Bound"},
			})
		case "/api/v1/persistentvolumes/pv-root":
			_ = json.NewEncoder(w).Encode(pv)
		default:
			if extra != nil {
				extra(w, r)
				return
			}
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(ks.Close)
	kc, err := kube.New(ks.URL, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	return kc
}

func hostPathPV(shared bool) model.PersistentVolume {
	pv := model.PersistentVolume{Spec: model.PersistentVolumeSpec{HostPath: &model.HostPathVolumeSource{Path: "/srv/vol"}}}
	if shared {
		pv.Metadata.Annotations = map[string]string{model.AnnotationSharedStorage: "true"}
	}
	return pv
}

// A guest's writes must reach spec.volumes[0]: FluxVM's default storage
// would keep them in an overlay that Stop deletes.
func TestReconcileBootsVolumeInPlace(t *testing.T) {
	for _, c := range []struct {
		name     string
		pv       model.PersistentVolume
		readOnly bool
		want     string
	}{
		{"node-local hostPath", hostPathPV(false), false, fluxvm.StorageShared},
		{"local PV", model.PersistentVolume{Spec: model.PersistentVolumeSpec{Local: &model.LocalVolumeSource{Path: "/srv/vol"}}}, false, fluxvm.StorageShared},
		{"block hostPath", model.PersistentVolume{Spec: model.PersistentVolumeSpec{VolumeMode: "Block", HostPath: &model.HostPathVolumeSource{Path: "/dev/sdb"}}}, false, fluxvm.StorageShared},
		{"readOnly keeps the volume unchanged", hostPathPV(false), true, ""},
		{"shared hostPath ignores readOnly", hostPathPV(true), true, fluxvm.StorageShared},
	} {
		t.Run(c.name, func(t *testing.T) {
			machine := bootVolumeMachine(c.readOnly)
			kc := volumeKube(t, c.pv, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
					_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
				case r.Method == http.MethodPatch:
				default:
					http.Error(w, "unexpected", http.StatusNotFound)
				}
			})
			var created *fluxvm.CreateRequest
			fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v1/vms":
					_ = json.NewEncoder(w).Encode([]fluxvm.Record{})
				case r.Method == http.MethodPost && r.URL.Path == "/v1/vms":
					created = &fluxvm.CreateRequest{}
					_ = json.NewDecoder(r.Body).Decode(created)
					_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Status: "Running"})
				default:
					http.Error(w, "unexpected", http.StatusNotFound)
				}
			}))
			defer fs.Close()
			a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fluxvm.New(fs.URL, ""), DefaultBackend: "qemu", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			if err := a.Reconcile(context.Background()); err != nil {
				t.Fatal(err)
			}
			if created == nil || created.Storage != c.want {
				t.Fatalf("create request %+v, want storage %q", created, c.want)
			}
		})
	}
}

func TestBootVolumeNodeLocal(t *testing.T) {
	csiPV := func(driver, mode string) model.PersistentVolume {
		return model.PersistentVolume{Spec: model.PersistentVolumeSpec{VolumeMode: mode, CSI: &model.CSIPersistentVolumeSource{Driver: driver, VolumeHandle: "h"}}}
	}
	annotatedBlock := hostPathPV(true)
	annotatedBlock.Spec.VolumeMode = "Block"
	for _, c := range []struct {
		name string
		pv   model.PersistentVolume
		want bool
	}{
		{"plain hostPath", hostPathPV(false), true},
		{"shared hostPath", hostPathPV(true), false},
		{"annotated block hostPath", annotatedBlock, true},
		{"own CSI block", csiPV(csinode.DriverName, "Block"), false},
		{"own CSI filesystem", csiPV(csinode.DriverName, "Filesystem"), true},
		{"third-party CSI block", csiPV("other.example.com", "Block"), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := &Agent{Kube: volumeKube(t, c.pv, nil)}
			got, err := a.bootVolumeNodeLocal(context.Background(), bootVolumeMachine(false))
			if err != nil || got != c.want {
				t.Fatalf("local=%v err=%v, want %v", got, err, c.want)
			}
		})
	}
	if got, err := (&Agent{}).bootVolumeNodeLocal(context.Background(), model.Machine{}); got || err != nil {
		t.Fatalf("no volumes: local=%v err=%v", got, err)
	}
}

func TestLiveMigrationRefusesNodeLocalBootVolume(t *testing.T) {
	machine := bootVolumeMachine(false)
	var status model.MachineMigrationStatus
	kc := volumeKube(t, hostPathPV(false), func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
			_ = json.NewEncoder(w).Encode(machine)
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/machinemigrations/move-db/status"):
			var p struct {
				Status model.MachineMigrationStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			status = p.Status
		default:
			// Nothing may stop the Machine, even with fallbackToCold.
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	})
	source := &fakeSourceMigrator{}
	a := &Agent{NodeName: "worker-1", Kube: kc, MigrationPeer: &migration.Client{}, SourceMigrator: source, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	err := a.reconcileMigration(context.Background(), model.MachineMigration{
		Metadata: model.ObjectMeta{Name: "move-db", Namespace: "prod"},
		Spec:     model.MachineMigrationSpec{MachineName: "db", Strategy: "live", FallbackToCold: true},
		Status:   model.MachineMigrationStatus{Phase: "Starting", SourceNode: "worker-1", TargetNode: "worker-2", EffectiveStrategy: "live"},
	})
	if err != nil || status.Phase != "Blocked" || !strings.Contains(status.Message, "shared storage") || source.starts != 0 {
		t.Fatalf("err=%v status=%+v starts=%d", err, status, source.starts)
	}
}

func TestBootVolumeCondition(t *testing.T) {
	record := func(storage string) *fluxvm.Record {
		r := &fluxvm.Record{}
		r.Request.Storage = storage
		return r
	}
	m := bootVolumeMachine(false)
	if got := bootVolumeCondition(nil, m, record(fluxvm.StorageShared)); len(got) != 0 {
		t.Fatalf("in place from the start needs no condition: %+v", got)
	}
	warned := bootVolumeCondition(nil, m, record("default"))
	if len(warned) != 1 || warned[0].Type != conditionBootVolume || warned[0].Status != "False" {
		t.Fatalf("an overlay runtime must be flagged: %+v", warned)
	}
	if got := bootVolumeCondition(warned, m, record(fluxvm.StorageShared)); len(got) != 1 || got[0].Status != "True" {
		t.Fatalf("a recreated runtime clears the warning: %+v", got)
	}
	if got := bootVolumeCondition(nil, bootVolumeMachine(true), record("default")); len(got) != 0 {
		t.Fatalf("readOnly asked for an overlay: %+v", got)
	}
	if got := bootVolumeCondition(nil, model.Machine{}, record("default")); len(got) != 0 {
		t.Fatalf("no volumes: %+v", got)
	}
}

func TestHibernatedNodeLocalVolumeIsNotSharedStorage(t *testing.T) {
	for _, shared := range []bool{false, true} {
		pv := hostPathPV(shared)
		fake := &hibernationFake{vms: []map[string]any{{"id": "rt-1", "name": "kairon-prod-vm-1", "status": "running"}}, volume: &pv, sharedManifest: true}
		a := newHibernationAgent(t, fake)
		m := machineVM1(model.PowerStateHibernated)
		m.Spec.Volumes = []model.MachineVolume{{Name: "root", ClaimName: "root-pvc"}}
		if _, err := a.ensureHibernated(context.Background(), m); err != nil {
			t.Fatal(err)
		}
		if fake.status == nil || fake.status.Hibernation == nil || fake.status.Hibernation.SharedStorage != shared {
			t.Fatalf("shared=%v: status %+v", shared, fake.status)
		}
	}
}

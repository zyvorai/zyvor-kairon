// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

func runningMachine() model.Machine {
	m := pausedMachine("Running")
	m.Status.Phase = "Running"
	m.Metadata.Finalizers = []string{model.Finalizer}
	return m
}

// The dashboard restore stops the VM and then starts it from the checkpoint. A
// reconcile between the two must not start it.
func TestReconcileDoesNotStartAVMBeingRestored(t *testing.T) {
	var mu sync.Mutex
	status, plainStarts := "running", 0
	loading, finish := make(chan struct{}), make(chan struct{})
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/vms/vm-1/start-from-snapshot" {
			close(loading)
			<-finish
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/v1/vms/vm-1/snapshots":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []fluxvm.SnapshotInfo{{Tag: "t"}}})
			return
		case "/v1/vms/vm-1/stop":
			status = "stopped"
		case "/v1/vms/vm-1/start":
			plainStarts++
			status = "running"
		case "/v1/vms/vm-1/start-from-snapshot":
			status = "running"
		case "/v1/vms/vm-1":
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Status: status})
	}))
	defer fs.Close()
	fc := fluxvm.New(fs.URL, "")
	patches := &statusPatches{}
	a := restartAgent(restartKube(t, runningMachine(), patches), fc)

	done := make(chan error, 1)
	go func() {
		_, err := fc.RestoreSnapshot(context.Background(), "vm-1", "t")
		done <- err
	}()
	<-loading
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := fc.RestoreSnapshot(context.Background(), "vm-1", "t"); !errors.Is(err, fluxvm.ErrRestoreInProgress) {
		t.Errorf("second restore: %v", err)
	}
	close(finish)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if plainStarts != 0 {
		t.Fatalf("reconcile started the VM %d times during the restore", plainStarts)
	}
	if owner := fc.RuntimeLockOwner("vm-1"); owner != "" {
		t.Fatalf("lock left with %q", owner)
	}
}

func holdAnnotation(expires time.Duration) map[string]string {
	return map[string]string{model.AnnotationRuntimeHold: model.RuntimeHold{Operation: model.RuntimeHoldRestore, ExpiresAt: time.Now().Add(expires)}.String()}
}

// heldKube lists listed but answers a fresh read with fresh, as happens when
// the hold is set while a tick is under way.
func heldKube(t *testing.T, listed, fresh model.Machine, restores []model.MachineBackupRestore) *kube.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{listed}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
			_ = json.NewEncoder(w).Encode(fresh)
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinebackuprestores":
			_ = json.NewEncoder(w).Encode(model.MachineBackupRestoreList{Items: restores})
		case r.Method == http.MethodPatch:
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	kc, _ := kube.New(srv.URL, "", "", false)
	return kc
}

func TestReconcileHonoursRuntimeHolds(t *testing.T) {
	plain := runningMachine()
	held, expired, absurd := runningMachine(), runningMachine(), runningMachine()
	held.Metadata.Annotations = holdAnnotation(time.Minute)
	expired.Metadata.Annotations = holdAnnotation(-time.Minute)
	absurd.Metadata.Annotations = holdAnnotation(24 * time.Hour)
	restore := model.MachineBackupRestore{
		Metadata: model.ObjectMeta{Name: "r1", Namespace: "prod"},
		Status:   model.MachineBackupRestoreStatus{NodeName: "worker-1", MachineName: "db", Disk: &model.DiskBackupStatus{Phase: model.BackupRunning}},
	}
	for _, tc := range []struct {
		name          string
		listed, fresh model.Machine
		restores      []model.MachineBackupRestore
		flux          string
		wantStart     bool
	}{
		{"no hold", plain, plain, nil, "stopped", true},
		{"held", held, held, nil, "stopped", false},
		{"held, failed runtime", held, held, nil, "failed", false},
		{"held since the list", plain, held, nil, "stopped", false},
		{"held since the list, failed runtime", plain, held, nil, "failed", false},
		{"expired hold", expired, expired, nil, "stopped", true},
		{"hold too far ahead", absurd, absurd, nil, "stopped", true},
		{"backup restore writing the disks", plain, plain, []model.MachineBackupRestore{restore}, "stopped", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ff := &fakeFlux{status: tc.flux}
			a := restartAgent(heldKube(t, tc.listed, tc.fresh, tc.restores), ff.client(t))
			if err := a.reconcileMachine(context.Background(), tc.listed); err != nil {
				t.Fatal(err)
			}
			if got := ff.called("POST /v1/vms/vm-1/start"); got != tc.wantStart {
				t.Fatalf("start called = %v, want %v", got, tc.wantStart)
			}
		})
	}
}

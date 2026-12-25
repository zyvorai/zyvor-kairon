// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

func reconcileRootDisk(t *testing.T, m model.Machine, ff *fakeFlux) *statusPatches {
	t.Helper()
	var patches statusPatches
	if err := restartAgent(restartKube(t, m, &patches), ff.client(t)).Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &patches
}

func keptMachine(powerState string) model.Machine {
	m := pausedMachine(powerState)
	m.Status.Phase = "Running"
	m.Status.RootDisk = &model.RootDiskStatus{NodeName: "worker-1", Image: model.RootImageKey(m.Spec.Image)}
	return m
}

func TestStopKeepsTheRootDisk(t *testing.T) {
	m := pausedMachine("Stopped")
	m.Status.Phase = "Running" // ran before status.rootDisk existed
	ff := &fakeFlux{status: "running"}
	st := reconcileRootDisk(t, m, ff).last(t)
	if !ff.called("POST /v1/vms/vm-1/stop") || ff.called("DELETE /v1/vms/vm-1") {
		t.Fatalf("calls %v: want a power off and no delete", ff.calls)
	}
	if st["phase"] != "Stopped" || st["runtimeID"] != "vm-1" || st["rootDisk"] == nil {
		t.Fatalf("status %v", st)
	}
}

func TestStartAfterStopBootsTheSameRuntime(t *testing.T) {
	m := keptMachine("Running")
	m.Status.Phase = "Stopped"
	m.Status.Restart = &model.RestartStatus{Admitted: true}
	ff := &fakeFlux{status: "stopped"}
	st := reconcileRootDisk(t, m, ff).last(t)
	if !ff.called("POST /v1/vms/vm-1/start") || ff.called("POST /v1/vms") || st["phase"] != "Running" {
		t.Fatalf("calls %v status %v", ff.calls, st)
	}
}

func TestStopWithDiscardDeletesTheRootDisk(t *testing.T) {
	m := keptMachine("Stopped")
	m.Spec.Image.OnStop = model.DiskOnStopDiscard
	ff := &fakeFlux{status: "stopped"}
	patches := reconcileRootDisk(t, m, ff)
	if !ff.called("DELETE /v1/vms/vm-1") {
		t.Fatalf("calls %v", ff.calls)
	}
	if v, ok := patches.any("rootDisk"); !ok || v != nil {
		t.Fatalf("rootDisk not cleared: %v %v", v, ok)
	}
}

func TestKeptDiskIsNeverReplacedSilently(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		change     func(*model.Machine)
	}{
		{"image changed", "spec.image changed", func(m *model.Machine) { m.Spec.Image.Path = "/images/other.qcow2" }},
		{"moved node", "is on node worker-9", func(m *model.Machine) {
			m.Status.RootDisk.NodeName, m.Status.RuntimeID = "worker-9", "vm-gone"
		}},
		{"runtime gone", "is gone from this node", func(m *model.Machine) { m.Status.RuntimeID = "vm-gone" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := keptMachine("Running")
			m.Status.Phase = "Stopped"
			m.Status.Restart = &model.RestartStatus{Admitted: true}
			tc.change(&m)
			ff := &fakeFlux{status: "stopped"}
			if m.Status.RuntimeID == "vm-gone" {
				ff.gone = true
			}
			st := reconcileRootDisk(t, m, ff).last(t)
			msg, _ := st["message"].(string)
			if st["phase"] != "Blocked" || !strings.Contains(msg, tc.want) {
				t.Fatalf("status %v", st)
			}
			for _, c := range ff.calls {
				if c == "POST /v1/vms" || strings.HasSuffix(c, "/start") {
					t.Fatalf("must not create or start: %v", ff.calls)
				}
			}
		})
	}
}

func TestSweepDeletesOnlyDisksOfMovedMachinesBeingRemoved(t *testing.T) {
	gone := new(time.Time)
	moved := func(name string, edit func(*model.Machine)) model.Machine {
		m := model.Machine{
			Metadata: model.ObjectMeta{Name: name, Namespace: "prod"},
			Spec:     model.MachineSpec{NodeName: "worker-2"},
			Status:   model.MachineStatus{RootDisk: &model.RootDiskStatus{NodeName: "worker-1"}},
		}
		edit(&m)
		return m
	}
	machines := []model.Machine{
		moved("deleting", func(m *model.Machine) { m.Metadata.DeletionTimestamp = gone }),
		moved("discard", func(m *model.Machine) { m.Spec.Image.OnStop = model.DiskOnStopDiscard }),
		moved("kept", func(*model.Machine) {}),
	}
	var deleted, cleared []string
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/v1/vms/"))
			return
		}
		if r.URL.Query().Get("name") != "" {
			_, _ = w.Write([]byte("[]"))
			return
		}
		var recs []fluxvm.Record
		for _, n := range []string{"deleting", "discard", "kept", "orphan"} {
			recs = append(recs, fluxvm.Record{UUID: n, Name: "kairon-prod-" + n, Status: "stopped"})
		}
		_ = json.NewEncoder(w).Encode(recs)
	}))
	defer fs.Close()
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			cleared = append(cleared, r.URL.Path)
			return
		}
		_ = json.NewEncoder(w).Encode(model.MachineList{Items: machines})
	}))
	defer ks.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, rootDiskSweptAt: time.Now().Add(-time.Hour)}
	a.sweepRootDisks(context.Background())
	if !slices.Equal(deleted, []string{"deleting", "discard"}) || len(cleared) < 2 {
		t.Fatalf("deleted %v cleared %v", deleted, cleared)
	}
}

func TestDeleteWaitsForTheNodeHoldingTheDisk(t *testing.T) {
	status := http.StatusOK
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer ks.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	a := &Agent{NodeName: "worker-2", Kube: kc}
	m := model.Machine{Status: model.MachineStatus{RootDisk: &model.RootDiskStatus{NodeName: "worker-1"}}}
	if err := a.awaitForeignDisk(context.Background(), m); err == nil {
		t.Fatal("want to wait for worker-1")
	}
	status = http.StatusNotFound
	if err := a.awaitForeignDisk(context.Background(), m); err != nil {
		t.Fatalf("node gone: %v", err)
	}
}

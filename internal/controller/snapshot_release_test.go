// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

type releaseServer struct {
	volumeSnapshots map[string]model.VolumeSnapshot
	restores        []model.MachineSnapshotRestore
	claims          []model.PersistentVolumeClaim
	noSnapshotAPI   bool
	deleteCode      int

	deleted    []string
	finalizers [][]string
	messages   []string
	phases     []string
}

const vsPath = "/apis/snapshot.storage.k8s.io/v1/namespaces/prod/volumesnapshots"

func newReleaseController(t *testing.T, f *releaseServer) *Controller {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, vsPath) && f.noSnapshotAPI:
			http.Error(w, "404 page not found", http.StatusNotFound)
		case r.Method == http.MethodGet && p == vsPath:
			want := strings.TrimPrefix(r.URL.Query().Get("labelSelector"), model.LabelSnapshot+"=")
			var items []model.VolumeSnapshot
			for _, vs := range f.volumeSnapshots {
				if vs.Metadata.Labels[model.LabelSnapshot] == want {
					items = append(items, vs)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		case strings.HasPrefix(p, vsPath+"/"):
			name := path.Base(p)
			vs, ok := f.volumeSnapshots[name]
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			if r.Method == http.MethodDelete {
				if f.deleteCode != 0 {
					http.Error(w, "refused", f.deleteCode)
					return
				}
				delete(f.volumeSnapshots, name)
				f.deleted = append(f.deleted, name)
				return
			}
			_ = json.NewEncoder(w).Encode(vs)
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/machinesnapshotrestores"):
			_ = json.NewEncoder(w).Encode(model.MachineSnapshotRestoreList{Items: f.restores})
		case r.Method == http.MethodGet && p == "/api/v1/namespaces/prod/persistentvolumeclaims":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": f.claims})
		case r.Method == http.MethodPatch && strings.HasSuffix(p, "/machinesnapshots/snap/status"):
			var body struct {
				Status model.MachineSnapshotStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.messages = append(f.messages, body.Status.Message)
			f.phases = append(f.phases, body.Status.Phase)
		case r.Method == http.MethodPatch && strings.HasSuffix(p, "/machinesnapshots/snap"):
			var body struct {
				Metadata struct {
					Finalizers []string `json:"finalizers"`
				} `json:"metadata"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.finalizers = append(f.finalizers, body.Metadata.Finalizers)
		default:
			t.Errorf("unexpected %s %s", r.Method, p)
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)
	kc, err := kube.New(srv.URL, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	kc.HTTP = srv.Client()
	return &Controller{Kube: kc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

var snapCreated = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func kaironVS(name, uid string) model.VolumeSnapshot {
	vs := model.VolumeSnapshot{Metadata: model.ObjectMeta{
		Name: name, Namespace: "prod", CreationTimestamp: snapCreated.Add(time.Second),
		Labels: map[string]string{model.LabelSnapshot: "snap", model.LabelSnapshotMachine: "vm-1"},
	}}
	if uid != "" {
		vs.Metadata.Annotations = map[string]string{model.AnnotationSnapshotUID: uid}
	}
	return vs
}

func vsMap(items ...model.VolumeSnapshot) map[string]model.VolumeSnapshot {
	out := map[string]model.VolumeSnapshot{}
	for _, vs := range items {
		out[vs.Metadata.Name] = vs
	}
	return out
}

func deletingSnapshot(refs ...string) model.MachineSnapshot {
	deleted := snapCreated.Add(time.Hour)
	s := model.MachineSnapshot{
		Metadata: model.ObjectMeta{Name: "snap", Namespace: "prod", UID: "uid-1", CreationTimestamp: snapCreated, DeletionTimestamp: &deleted, Finalizers: []string{model.FinalizerVolumeSnapshots}},
		Spec:     model.MachineSnapshotSpec{MachineName: "vm-1"},
		Status:   model.MachineSnapshotStatus{Phase: "Succeeded", ReadyToUse: true},
	}
	for _, name := range refs {
		s.Status.VolumeSnapshots = append(s.Status.VolumeSnapshots, model.VolumeSnapshotReference{VolumeName: name, VolumeSnapshotName: name, ReadyToUse: true})
	}
	return s
}

func release(t *testing.T, c *Controller, s model.MachineSnapshot) {
	t.Helper()
	if err := c.reconcileSnapshot(context.Background(), s, nil); err != nil {
		t.Fatalf("reconcileSnapshot: %v", err)
	}
}

func wantReleased(t *testing.T, f *releaseServer, names ...string) {
	t.Helper()
	slices.Sort(f.deleted)
	if !slices.Equal(f.deleted, names) {
		t.Fatalf("deleted = %v, want %v", f.deleted, names)
	}
	if len(f.finalizers) != 1 || len(f.finalizers[0]) != 0 {
		t.Fatalf("finalizer not removed: %v", f.finalizers)
	}
}

func wantHeld(t *testing.T, f *releaseServer, reason string) {
	t.Helper()
	if len(f.deleted) != 0 || len(f.finalizers) != 0 {
		t.Fatalf("must hold: deleted=%v finalizers=%v", f.deleted, f.finalizers)
	}
	if len(f.messages) != 1 || !strings.Contains(f.messages[0], reason) {
		t.Fatalf("messages = %q, want one naming %q", f.messages, reason)
	}
	if f.phases[0] != "Succeeded" {
		t.Fatalf("phase = %q, a held deletion must not change it", f.phases[0])
	}
}

// One listed in status, one only findable by label (a failed snapshot), and
// one of each flavour of ownership proof.
func TestDeletingSnapshotReleasesItsVolumeSnapshots(t *testing.T) {
	f := &releaseServer{volumeSnapshots: vsMap(kaironVS("snap-root", "uid-1"), kaironVS("snap-data", ""))}
	c := newReleaseController(t, f)
	release(t, c, deletingSnapshot("snap-root"))
	wantReleased(t, f, "snap-data", "snap-root")
}

func TestDeletingSnapshotKeepsVolumeSnapshotsKaironDidNotCreate(t *testing.T) {
	unlabelled := model.VolumeSnapshot{Metadata: model.ObjectMeta{Name: "snap-root", CreationTimestamp: snapCreated.Add(time.Second)}}
	otherUID := kaironVS("snap-retained", "uid-0")
	older := kaironVS("snap-older", "")
	older.Metadata.CreationTimestamp = snapCreated.Add(-time.Hour)
	otherMachine := kaironVS("snap-other", "")
	otherMachine.Metadata.Labels[model.LabelSnapshotMachine] = "vm-2"
	f := &releaseServer{volumeSnapshots: vsMap(unlabelled, otherUID, older, otherMachine)}
	c := newReleaseController(t, f)
	release(t, c, deletingSnapshot("snap-root", "snap-retained", "snap-older", "snap-other"))
	wantReleased(t, f)
}

func TestDeletingSnapshotIsIdempotentWhenAlreadyGone(t *testing.T) {
	f := &releaseServer{volumeSnapshots: vsMap()}
	c := newReleaseController(t, f)
	release(t, c, deletingSnapshot("snap-root"))
	wantReleased(t, f)
}

func TestDeletingSnapshotWithoutVolumeSnapshotAPI(t *testing.T) {
	f := &releaseServer{noSnapshotAPI: true}
	c := newReleaseController(t, f)
	release(t, c, deletingSnapshot("snap-root"))
	wantReleased(t, f)
}

func TestDeletingSnapshotRetains(t *testing.T) {
	for name, set := range map[string]func(*Controller, *model.MachineSnapshot){
		"annotation": func(_ *Controller, s *model.MachineSnapshot) {
			s.Metadata.Annotations = map[string]string{model.AnnotationVolumeSnapshotPolicy: "Retain"}
		},
		"misspelled": func(_ *Controller, s *model.MachineSnapshot) {
			s.Metadata.Annotations = map[string]string{model.AnnotationVolumeSnapshotPolicy: "retian"}
		},
		"cluster-wide": func(c *Controller, _ *model.MachineSnapshot) { c.RetainVolumeSnapshots = true },
	} {
		t.Run(name, func(t *testing.T) {
			f := &releaseServer{volumeSnapshots: vsMap(kaironVS("snap-root", "uid-1"))}
			c := newReleaseController(t, f)
			s := deletingSnapshot("snap-root")
			set(c, &s)
			release(t, c, s)
			wantReleased(t, f)
		})
	}
}

func TestDeletingSnapshotWaitsForUnfinishedRestore(t *testing.T) {
	f := &releaseServer{
		volumeSnapshots: vsMap(kaironVS("snap-root", "uid-1")),
		restores: []model.MachineSnapshotRestore{{
			Metadata: model.ObjectMeta{Name: "r1", CreationTimestamp: snapCreated.Add(time.Minute)},
			Spec:     model.MachineSnapshotRestoreSpec{SnapshotName: "snap"},
			Status:   model.MachineSnapshotRestoreStatus{Phase: "Pending"},
		}},
	}
	c := newReleaseController(t, f)
	release(t, c, deletingSnapshot("snap-root"))
	wantHeld(t, f, "MachineSnapshotRestore r1")

	f.restores[0].Status.Phase = "Succeeded"
	release(t, c, deletingSnapshot("snap-root"))
	wantReleased(t, f, "snap-root")
}

func TestRestoreRequestedAfterDeletionDoesNotHoldIt(t *testing.T) {
	f := &releaseServer{
		volumeSnapshots: vsMap(kaironVS("snap-root", "uid-1")),
		restores: []model.MachineSnapshotRestore{{
			Metadata: model.ObjectMeta{Name: "late", CreationTimestamp: snapCreated.Add(2 * time.Hour)},
			Spec:     model.MachineSnapshotRestoreSpec{SnapshotName: "snap"},
		}},
	}
	c := newReleaseController(t, f)
	release(t, c, deletingSnapshot("snap-root"))
	wantReleased(t, f, "snap-root")
}

func TestDeletingSnapshotWaitsForClaimStillProvisioning(t *testing.T) {
	src := &model.TypedLocalObjectReference{APIGroup: "snapshot.storage.k8s.io", Kind: "VolumeSnapshot", Name: "snap-root"}
	for name, spec := range map[string]model.PersistentVolumeClaimSpec{
		"dataSource":    {DataSource: src},
		"dataSourceRef": {DataSourceRef: src},
	} {
		t.Run(name, func(t *testing.T) {
			f := &releaseServer{
				volumeSnapshots: vsMap(kaironVS("snap-root", "uid-1")),
				claims:          []model.PersistentVolumeClaim{{Metadata: model.ObjectMeta{Name: "clone"}, Spec: spec, Status: model.PersistentVolumeClaimStatus{Phase: "Pending"}}},
			}
			c := newReleaseController(t, f)
			release(t, c, deletingSnapshot("snap-root"))
			wantHeld(t, f, "PersistentVolumeClaim clone")

			f.claims[0].Status.Phase = "Bound"
			release(t, c, deletingSnapshot("snap-root"))
			wantReleased(t, f, "snap-root")
		})
	}
}

// A refused delete (e.g. the chart's new RBAC not applied) keeps the
// finalizer and does not turn the snapshot Failed.
func TestDeletingSnapshotKeepsFinalizerWhenDeleteFails(t *testing.T) {
	f := &releaseServer{volumeSnapshots: vsMap(kaironVS("snap-root", "uid-1")), deleteCode: http.StatusForbidden}
	c := newReleaseController(t, f)
	release(t, c, deletingSnapshot("snap-root"))
	wantHeld(t, f, "deletion is retrying")
}

func TestExistingSnapshotGetsVolumeSnapshotFinalizer(t *testing.T) {
	f := &releaseServer{}
	c := newReleaseController(t, f)
	s := deletingSnapshot("snap-root")
	s.Metadata.DeletionTimestamp, s.Metadata.Finalizers = nil, nil
	release(t, c, s)
	if len(f.finalizers) != 1 || !slices.Equal(f.finalizers[0], []string{model.FinalizerVolumeSnapshots}) {
		t.Fatalf("finalizers = %v", f.finalizers)
	}
}

func TestRestoreOfSnapshotBeingDeletedIsRefusedOnlyWhenNew(t *testing.T) {
	s := deletingSnapshot("snap-root")
	old := model.MachineSnapshotRestore{Metadata: model.ObjectMeta{CreationTimestamp: snapCreated}}
	late := model.MachineSnapshotRestore{Metadata: model.ObjectMeta{CreationTimestamp: snapCreated.Add(2 * time.Hour)}}
	if restoreRequestedAfterDeletion(old, s) || !restoreRequestedAfterDeletion(late, s) {
		t.Fatal("only a restore created after the deletion is refused")
	}
}

func TestScheduleSkipsMachinesWithoutPVCVolumes(t *testing.T) {
	var created, events []string
	var status map[string]any
	last := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinesnapshotschedules":
			s := snapshotSchedule("hourly", time.Time{}, 3600)
			s.Metadata.Annotations = map[string]string{model.AnnotationVolumeSnapshotPolicy: "Retain"}
			s.Status.LastRunError = last
			_ = json.NewEncoder(w).Encode(model.MachineSnapshotScheduleList{Items: []model.MachineSnapshotSchedule{s}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/machinesnapshots"):
			var s model.MachineSnapshot
			_ = json.NewDecoder(r.Body).Decode(&s)
			if !model.RetainsVolumeSnapshots(s.Metadata.Annotations) {
				t.Errorf("schedule's retain annotation not passed on: %v", s.Metadata.Annotations)
			}
			created = append(created, s.Spec.MachineName)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/namespaces/prod/events":
			var e model.Event
			_ = json.NewDecoder(r.Body).Decode(&e)
			events = append(events, e.Message)
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/status"):
			var body map[string]map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			status = body["status"]
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	kc, _ := kube.New(srv.URL, "", "", false)
	kc.HTTP = srv.Client()
	ctl := &Controller{Kube: kc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	bare := webMachine("web-2", "node-a", "Running")
	bare.Spec.Volumes = nil

	if err := ctl.reconcileMachineSnapshotSchedules(context.Background(), []model.Machine{webMachine("web-1", "node-a", "Running"), bare}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(created, []string{"web-1"}) {
		t.Fatalf("created = %v", created)
	}
	message, _ := status["lastRunError"].(string)
	if !strings.Contains(message, "web-2 has no PVC-backed spec.volumes") {
		t.Fatalf("lastRunError = %q", message)
	}
	cond := status["conditions"].([]any)[0].(map[string]any)
	if cond["type"] != model.ConditionMachinesSkipped || cond["status"] != "True" {
		t.Fatalf("condition = %v", cond)
	}
	if len(events) != 1 {
		t.Fatalf("events = %v", events)
	}

	// The same skip next run records no second Event.
	last = message
	if err := ctl.reconcileMachineSnapshotSchedules(context.Background(), []model.Machine{bare}); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || status["lastRunSnapshotCount"] != float64(0) {
		t.Fatalf("events=%v status=%v", events, status)
	}

	// A clean run clears the message: both fields must be sent, or the
	// merge patch keeps the old values.
	if err := ctl.reconcileMachineSnapshotSchedules(context.Background(), []model.Machine{webMachine("web-1", "node-a", "Running")}); err != nil {
		t.Fatal(err)
	}
	if v, ok := status["lastRunError"]; !ok || v != "" {
		t.Fatalf("lastRunError not cleared: %v", status)
	}
}

func TestPruneWithRetainAnnotatesBeforeDeleting(t *testing.T) {
	var calls []string
	snap := func(name string, age time.Duration) model.MachineSnapshot {
		return model.MachineSnapshot{
			Metadata: model.ObjectMeta{Name: name, Namespace: "prod", CreationTimestamp: time.Now().Add(-age), Labels: map[string]string{model.SnapshotScheduleLabel: "hourly"}},
			Spec:     model.MachineSnapshotSpec{MachineName: "web-1"},
			Status:   model.MachineSnapshotStatus{ReadyToUse: true},
		}
	}
	terminating := snap("going", time.Second)
	now := time.Now()
	terminating.Metadata.DeletionTimestamp = &now
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(model.MachineSnapshotList{Items: []model.MachineSnapshot{terminating, snap("new", time.Minute), snap("old", time.Hour)}})
			return
		}
		calls = append(calls, r.Method+" "+path.Base(r.URL.Path))
	}))
	defer srv.Close()
	kc, _ := kube.New(srv.URL, "", "", false)
	kc.HTTP = srv.Client()
	ctl := &Controller{Kube: kc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctl.pruneScheduledSnapshots(context.Background(), "prod", "hourly", "web-1", 1, 0, true, time.Now())
	// The terminating one neither counts as the newest nor is deleted again.
	if !slices.Equal(calls, []string{"PATCH old", "DELETE old"}) {
		t.Fatalf("calls = %v", calls)
	}
}

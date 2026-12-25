// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package blastradius

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// api answers a GET with the object registered for its path: an int is an
// error status, a missing path is an empty list.
func api(t *testing.T, objects map[string]any) *kube.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("a preview wrote: %s %s", r.Method, r.URL.Path)
		}
		name := r.URL.Path[strings.LastIndex(r.URL.Path, "/namespaces/default/")+1:]
		if !strings.Contains(r.URL.Path, "/namespaces/default/") {
			name = "cluster" + r.URL.Path[strings.LastIndex(r.URL.Path, "/"):]
		} else {
			name = strings.TrimPrefix(name, "namespaces/default/")
		}
		switch v := objects[name].(type) {
		case nil:
			_, _ = w.Write([]byte(`{"items":[]}`))
		case int:
			w.WriteHeader(v)
			_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "code": v})
		case string:
			_, _ = w.Write([]byte(v))
		default:
			_ = json.NewEncoder(w).Encode(v)
		}
	}))
	t.Cleanup(srv.Close)
	kc, err := kube.New(srv.URL, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	return kc
}

func machine(labels map[string]string, claims ...string) model.Machine {
	m := model.Machine{
		Metadata: model.ObjectMeta{Name: "web", Namespace: "default", UID: "u1", Labels: labels},
		Spec:     model.MachineSpec{NodeName: "n1"},
		Status:   model.MachineStatus{Phase: "Running", RuntimeID: "r1"},
	}
	for _, c := range claims {
		m.Spec.Volumes = append(m.Spec.Volumes, model.MachineVolume{Name: c, ClaimName: c})
	}
	return m
}

func effects(r *Report) []string {
	out := make([]string, 0, len(r.Items))
	for _, i := range r.Items {
		out = append(out, i.Effect+" "+i.Kind+"/"+i.Name)
	}
	return out
}

func wantEffects(t *testing.T, r *Report, want ...string) {
	t.Helper()
	got := effects(r)
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("missing %q in %q", w, got)
		}
	}
}

func TestDeletePreview(t *testing.T) {
	m := machine(map[string]string{model.LabelMachineSet: "fleet", model.LabelMachineClaim: "lease", "app": "web"}, "data", "scratch")
	m.Spec.Network.Forwards = []model.PortForward{{HostPort: 2222, GuestPort: 22}}
	kc := api(t, map[string]any{
		"persistentvolumeclaims/data":    `{"metadata":{"name":"data"}}`,
		"persistentvolumeclaims/scratch": `{"metadata":{"name":"scratch","ownerReferences":[{"kind":"Machine","name":"web","uid":"u1"}]}}`,
		"services": `{"items":[{"metadata":{"name":"ssh","labels":{"kairon.zyvor.dev/expose-machine":"web"},"ownerReferences":[{"kind":"Machine","name":"web","uid":"u1"}]}},
			{"metadata":{"name":"other","labels":{"kairon.zyvor.dev/expose-machine":"db"}}}]}`,
		"pods":                `{"items":[{"metadata":{"name":"backup"},"spec":{"volumes":[{"persistentVolumeClaim":{"claimName":"data"}}]}}]}`,
		"machinesets/fleet":   model.MachineSet{Metadata: model.ObjectMeta{Name: "fleet"}, Spec: model.MachineSetSpec{Replicas: 2}},
		"machineclaims/lease": model.MachineClaim{Metadata: model.ObjectMeta{Name: "lease"}, Status: model.MachineClaimStatus{MachineName: "web"}},
		"cluster/machinedisruptionbudgets": model.MachineDisruptionBudgetList{Items: []model.MachineDisruptionBudget{{
			Metadata: model.ObjectMeta{Name: "keep", Namespace: "secret"},
			Spec:     model.MachineDisruptionBudgetSpec{Selector: map[string]string{"app": "web"}, MinAvailable: "1"},
		}}},
	})
	r := Machine(context.Background(), kc, m, Delete, Options{Visible: func(ns string) bool { return ns == "default" }})
	wantEffects(t, r,
		"deleted Machine/web",
		"kept PersistentVolumeClaim/data",
		"deleted PersistentVolumeClaim/scratch",
		"note Pod/backup",
		"deleted PortForwards/",
		"deleted Service/ssh",
		"recreated MachineSet/fleet",
		"changes MachineClaim/lease",
		"note MachineDisruptionBudget/(in another namespace)",
	)
	if len(r.Unchecked) != 0 {
		t.Errorf("unchecked = %v", r.Unchecked)
	}
	if got := effects(r); slices.Contains(got, "deleted Service/other") || slices.Contains(got, "interrupted Service/other") {
		t.Errorf("another Machine's Service is listed: %q", got)
	}
}

// A refused read is reported, never taken to mean that nothing is affected.
func TestRefusedReadsAreNotSilence(t *testing.T) {
	m := machine(map[string]string{model.LabelMachineSet: "fleet"}, "data")
	kc := api(t, map[string]any{
		"persistentvolumeclaims/data":      403,
		"services":                         403,
		"machinesets/fleet":                403,
		"cluster/machinedisruptionbudgets": 403,
		"machinedisruptionbudgets":         403,
		"machinesnapshots":                 500,
	})
	r := Machine(context.Background(), kc, m, Delete, Options{})
	wantEffects(t, r, "unknown PersistentVolumeClaim/data")
	what := make([]string, 0, len(r.Unchecked))
	for _, u := range r.Unchecked {
		what = append(what, u.What)
	}
	for _, w := range []string{"PersistentVolumeClaim data", "Services", "MachineSet fleet", "disruption budgets", "disruption budgets in other namespaces", "snapshots"} {
		if !slices.Contains(what, w) {
			t.Errorf("%q is not in unchecked %q", w, what)
		}
		if slices.Contains(r.Checked, w) {
			t.Errorf("%q is in checked", w)
		}
	}
	var out strings.Builder
	r.Write(&out)
	if !strings.Contains(out.String(), "COULD NOT CHECK Services: forbidden") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestRootDiskByAction(t *testing.T) {
	for _, tc := range []struct {
		action  Action
		discard bool
		want    string
	}{
		{Stop, false, "kept RootDisk/"},
		{Stop, true, "lost RootDisk/"},
		{Halt, true, "kept RootDisk/"},
		{Restart, true, "kept RootDisk/"},
		{Delete, false, "lost RootDisk/"},
	} {
		m := machine(nil)
		if tc.discard {
			m.Spec.Image.OnStop = model.DiskOnStopDiscard
		}
		wantEffects(t, Machine(context.Background(), api(t, nil), m, tc.action, Options{}), tc.want)
	}
}

func TestSnapshotPreview(t *testing.T) {
	snap := model.MachineSnapshot{
		Metadata: model.ObjectMeta{Name: "s1", Namespace: "default", UID: "u", Finalizers: []string{model.FinalizerVolumeSnapshots}},
		Spec:     model.MachineSnapshotSpec{MachineName: "web"},
	}
	snap.Status.ReadyToUse = true
	objects := map[string]any{
		"volumesnapshots": map[string]any{"items": []model.VolumeSnapshot{{Metadata: model.ObjectMeta{
			Name: "s1-root", Namespace: "default",
			Labels: map[string]string{model.LabelSnapshot: "s1", model.LabelSnapshotMachine: "web"},
		}}}},
		"machinesnapshotrestores": model.MachineSnapshotRestoreList{Items: []model.MachineSnapshotRestore{{
			Metadata: model.ObjectMeta{Name: "r1", Namespace: "default"},
			Spec:     model.MachineSnapshotRestoreSpec{SnapshotName: "s1"},
		}}},
	}
	wantEffects(t, Snapshot(context.Background(), api(t, objects), snap), "deleted VolumeSnapshot/s1-root", "note MachineSnapshotRestore/r1")

	snap.Metadata.Annotations = map[string]string{"kairon.zyvor.dev/volume-snapshot-policy": "Retain"}
	wantEffects(t, Snapshot(context.Background(), api(t, objects), snap), "kept VolumeSnapshot/s1-root")

	objects["volumesnapshots"] = 403
	r := Snapshot(context.Background(), api(t, objects), snap)
	if len(r.Unchecked) != 1 || r.Unchecked[0].What != "VolumeSnapshots" {
		t.Errorf("unchecked = %v", r.Unchecked)
	}
}

func TestEvacuationPreview(t *testing.T) {
	kept, moved := machine(nil), machine(nil, "data")
	kept.Metadata.Name, moved.Metadata.Name = "local", "shared"
	objects := map[string]any{"cluster/machines": model.MachineList{Items: []model.Machine{kept, moved}}}
	r, ok := PreviewEvacuation(context.Background(), api(t, objects), "n1", Options{})
	if !ok {
		t.Fatal("refused")
	}
	wantEffects(t, r, "held Machine/default/local", "interrupted Machine/default/shared")

	if _, ok := PreviewEvacuation(context.Background(), api(t, objects), "n1", Options{Visible: func(string) bool { return false }}); ok {
		t.Error("named Machines the caller may not see")
	}
	objects["cluster/machinedisruptionbudgets"] = 403
	r, _ = PreviewEvacuation(context.Background(), api(t, objects), "n1", Options{})
	if len(r.Items) != 0 || len(r.Checked) != 0 || len(r.Unchecked) != 1 {
		t.Errorf("got %+v", r)
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

func runningMachine(name string) model.Machine {
	m := model.Machine{
		Metadata: model.ObjectMeta{Name: name, Namespace: "default", ResourceVersion: "7"},
		Spec:     model.MachineSpec{NodeName: "worker-1"},
		Status:   model.MachineStatus{Phase: "Running"},
	}
	m.Spec.Resources.CPU = "2"
	m.Spec.Resources.Memory = "2Gi"
	return m
}

func TestForkMachineCreatesPinnedChildren(t *testing.T) {
	fk := newFakeKube()
	fk.machines["web"] = runningMachine("web")
	h := newTestServer(t, fk, "").Handler()

	rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/web/fork", "", forkRequest{Count: 2, Prefix: "kid"})
	if rr.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
	}
	for _, n := range []string{"kid-1", "kid-2"} {
		c, ok := fk.machines[n]
		if !ok {
			t.Fatalf("child %s not created", n)
		}
		if c.Metadata.Annotations[model.AnnotationForkFrom] != "web" || c.Metadata.Labels[model.AssignedNodeLabel] != "worker-1" {
			t.Errorf("child %s missing fork metadata: %+v", n, c.Metadata)
		}
		if c.Spec.PowerState != "Running" {
			t.Errorf("child %s power state %q", n, c.Spec.PowerState)
		}
	}
}

func TestForkRefusesNonRunningAndBadCount(t *testing.T) {
	fk := newFakeKube()
	stopped := runningMachine("db")
	stopped.Status.Phase = "Stopped"
	fk.machines["db"] = stopped
	h := newTestServer(t, fk, "").Handler()

	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/db/fork", "", forkRequest{}); rr.Code != http.StatusConflict {
		t.Errorf("stopped machine: status %d", rr.Code)
	}
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/db/fork", "", forkRequest{Count: 99}); rr.Code != http.StatusBadRequest {
		t.Errorf("count 99: status %d", rr.Code)
	}
}

func TestForkRefusesBackendThatCannotFork(t *testing.T) {
	fk := newFakeKube()
	m := runningMachine("web")
	m.Status.Backend = "qemu"
	fk.machines["web"] = m
	h := newTestServer(t, fk, "").Handler()

	rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/web/fork", "", forkRequest{Count: 1, Prefix: "kid"})
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "flux-vm") {
		t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
	}
	if _, created := fk.machines["kid-1"]; created {
		t.Fatal("a child was created")
	}
}

func claim(phase string) model.PersistentVolumeClaim {
	return model.PersistentVolumeClaim{Status: model.PersistentVolumeClaimStatus{Phase: phase}}
}

func TestHotplugDiskChecksClaim(t *testing.T) {
	deleting := claim("Bound")
	now := time.Now()
	deleting.Metadata.DeletionTimestamp = &now
	for _, tc := range []struct {
		name, claim string
		readStatus  int
		want        int
		message     string
	}{
		{name: "missing", claim: "nope", want: http.StatusUnprocessableEntity, message: "does not exist"},
		{name: "lost", claim: "lost", want: http.StatusUnprocessableEntity, message: "Lost"},
		{name: "being deleted", claim: "going", want: http.StatusUnprocessableEntity, message: "being deleted"},
		{name: "not a name", claim: "..", want: http.StatusBadRequest, message: "not a PersistentVolumeClaim name"},
		{name: "pending is accepted", claim: "waiting", want: http.StatusNoContent},
		{name: "bound", claim: "ready", want: http.StatusNoContent},
		{name: "unreadable by RBAC", claim: "nope", readStatus: http.StatusForbidden, want: http.StatusNoContent},
		{name: "API server trouble", claim: "nope", readStatus: http.StatusInternalServerError, want: http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fk := newFakeKube()
			fk.machines["web"] = runningMachine("web")
			fk.claims = map[string]model.PersistentVolumeClaim{"lost": claim("Lost"), "going": deleting, "waiting": claim("Pending"), "ready": claim("Bound")}
			fk.claimStatus = tc.readStatus
			h := newTestServer(t, fk, "").Handler()

			rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/web/disks", "", hotplugRequest{Action: "attach", Name: "data", Claim: tc.claim})
			if rr.Code != tc.want || !strings.Contains(rr.Body.String(), tc.message) {
				t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
			}
			if patched := len(fk.patches) > 0; patched != (tc.want == http.StatusNoContent) {
				t.Errorf("patched = %v", patched)
			}
		})
	}
}

func TestHotplugDiskDetachNeedsNoClaim(t *testing.T) {
	fk := newFakeKube()
	m := runningMachine("web")
	m.Spec.Disks = []model.MachineDisk{{Name: "data", ClaimName: "gone"}}
	fk.machines["web"] = m
	h := newTestServer(t, fk, "").Handler()

	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/web/disks", "", hotplugRequest{Action: "detach", Name: "data"}); rr.Code != http.StatusNoContent {
		t.Fatalf("detach: %d %s", rr.Code, rr.Body.String())
	}
}

func TestHotplugDiskAttachDetach(t *testing.T) {
	fk := newFakeKube()
	fk.machines["web"] = runningMachine("web")
	fk.claims = map[string]model.PersistentVolumeClaim{"pvc-1": claim("Bound")}
	h := newTestServer(t, fk, "").Handler()

	rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/web/disks", "", hotplugRequest{Action: "attach", Name: "data", Claim: "pvc-1"})
	if rr.Code != http.StatusNoContent {
		t.Fatalf("attach: %d %s", rr.Code, rr.Body.String())
	}
	patch := strings.Join(fk.patches["/apis/kairon.zyvor.dev/v1/namespaces/default/machines/web"], "")
	for _, want := range []string{`"resourceVersion":"7"`, `"name":"data"`, `"claimName":"pvc-1"`} {
		if !strings.Contains(patch, want) {
			t.Errorf("patch %s missing %s", patch, want)
		}
	}
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/web/disks", "", hotplugRequest{Action: "detach", Name: "nope"}); rr.Code != http.StatusConflict {
		t.Errorf("detach unknown: %d", rr.Code)
	}
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/web/disks", "", hotplugRequest{Action: "attach", Name: "x"}); rr.Code != http.StatusBadRequest {
		t.Errorf("attach without claim: %d", rr.Code)
	}
}

func TestHotplugNICAddRequiresBridge(t *testing.T) {
	fk := newFakeKube()
	tap := runningMachine("web")
	tap.Spec.Network.Mode = "tap"
	fk.machines["web"] = tap
	user := runningMachine("slirp")
	user.Spec.Network.Mode = "user"
	fk.machines["slirp"] = user
	h := newTestServer(t, fk, "").Handler()

	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/slirp/nics", "", hotplugRequest{Action: "add", Name: "eth1", Bridge: "br0"}); rr.Code != http.StatusBadRequest {
		t.Errorf("add on non-tap machine: %d", rr.Code)
	}
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/web/nics", "", hotplugRequest{Action: "add", Name: "eth1"}); rr.Code != http.StatusBadRequest {
		t.Errorf("add without bridge: %d", rr.Code)
	}
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/web/nics", "", hotplugRequest{Action: "remove", Name: "eth9"}); rr.Code != http.StatusConflict {
		t.Errorf("remove unknown: %d", rr.Code)
	}
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/web/nics", "", hotplugRequest{Action: "add", Name: "eth1", Bridge: "br0"}); rr.Code != http.StatusNoContent {
		t.Errorf("add: %d", rr.Code)
	}
}

func TestTriggerSnapshotScheduleSetsAnnotation(t *testing.T) {
	fk := newFakeKube()
	fk.snapshotSchedules["nightly"] = model.MachineSnapshotSchedule{Metadata: model.ObjectMeta{Name: "nightly", Namespace: "default"}}
	h := newTestServer(t, fk, "").Handler()

	rr := doJSON(t, h, http.MethodPost, "/api/v1/snapshot-schedules/default/nightly/trigger", "", nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
	}
	patch := strings.Join(fk.patches["/apis/kairon.zyvor.dev/v1/namespaces/default/machinesnapshotschedules/nightly"], "")
	if !strings.Contains(patch, model.AnnotationSnapshotScheduleTriggerNow) {
		t.Errorf("patch %s missing trigger annotation", patch)
	}
}

func TestForkIdentityAnnotationAndValidation(t *testing.T) {
	fk := newFakeKube()
	fk.machines["web"] = runningMachine("web")
	h := newTestServer(t, fk, "").Handler()

	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/web/fork", "", forkRequest{Count: 1, Prefix: "bad", Identity: "nope"}); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad identity: status %d", rr.Code)
	}
	if _, created := fk.machines["bad-1"]; created {
		t.Fatal("a bad identity must create nothing")
	}
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/web/fork", "", forkRequest{Count: 1, Prefix: "pre", Identity: "preserve"}); rr.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
	}
	if got := fk.machines["pre-1"].Metadata.Annotations[model.AnnotationForkIdentity]; got != "preserve" {
		t.Fatalf("identity annotation = %q", got)
	}
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/web/fork", "", forkRequest{Count: 1, Prefix: "dflt"}); rr.Code != http.StatusCreated {
		t.Fatalf("status %d", rr.Code)
	}
	if _, has := fk.machines["dflt-1"].Metadata.Annotations[model.AnnotationForkIdentity]; has {
		t.Fatal("default fork must not set the identity annotation")
	}
}

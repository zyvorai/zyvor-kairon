// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

func TestHandleDiscardHibernation(t *testing.T) {
	fk := newFakeKube()
	fk.machines["vm1"] = model.Machine{Metadata: model.ObjectMeta{Name: "vm1", Namespace: "default"}}
	s, token := newAdminServer(t, fk)
	path := "/api/v1/machines/default/vm1/discard-hibernation"
	if rr := doJSON(t, s.Handler(), http.MethodPost, path, token, map[string]any{}); rr.Code != http.StatusConflict {
		t.Fatalf("no saved state: got %d: %s", rr.Code, rr.Body.String())
	}
	m := fk.machines["vm1"]
	m.Status.Hibernation = &model.HibernationStatus{RuntimeID: "r1"}
	fk.machines["vm1"] = m
	if rr := doJSON(t, s.Handler(), http.MethodPost, path, token, map[string]any{}); rr.Code != http.StatusNoContent {
		t.Fatalf("got %d: %s", rr.Code, rr.Body.String())
	}
	patches := fk.patches["/apis/kairon.zyvor.dev/v1/namespaces/default/machines/vm1"]
	if len(patches) != 1 || !strings.Contains(patches[0], model.AnnotationDiscardHibernation) {
		t.Fatalf("patches %v", patches)
	}
}

func TestHandleRearmHealthRestarts(t *testing.T) {
	fk := newFakeKube()
	fk.machines["vm1"] = model.Machine{Metadata: model.ObjectMeta{Name: "vm1", Namespace: "default"}}
	s, token := newAdminServer(t, fk)
	path := "/api/v1/machines/default/vm1/rearm-health-restarts"
	if rr := doJSON(t, s.Handler(), http.MethodPost, path, token, map[string]any{}); rr.Code != http.StatusConflict {
		t.Fatalf("not exhausted: got %d: %s", rr.Code, rr.Body.String())
	}
	m := fk.machines["vm1"]
	m.Metadata.Annotations = map[string]string{model.AnnotationHealthExhausted: "true"}
	fk.machines["vm1"] = m
	if rr := doJSON(t, s.Handler(), http.MethodPost, path, token, map[string]any{}); rr.Code != http.StatusNoContent {
		t.Fatalf("got %d: %s", rr.Code, rr.Body.String())
	}
	patches := fk.patches["/apis/kairon.zyvor.dev/v1/namespaces/default/machines/vm1"]
	if len(patches) != 1 || !strings.Contains(patches[0], `"`+model.AnnotationHealthExhausted+`":null`) {
		t.Fatalf("patches %v", patches)
	}
}

func TestHandleDeleteBackupRestoreOnlyWhenFinished(t *testing.T) {
	phase := "Running"
	deleted := 0
	kubeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/kairon.zyvor.dev/v1/namespaces/default/machinebackuprestores/r1" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodDelete {
			deleted++
			return
		}
		_ = json.NewEncoder(w).Encode(model.MachineBackupRestore{Status: model.MachineBackupRestoreStatus{Phase: phase}})
	}))
	defer kubeSrv.Close()
	s := &Server{Kube: mustKubeClientAt(t, kubeSrv.URL)}
	path := "/api/v1/machinebackuprestores/default/r1"
	if rr := doJSON(t, s.Handler(), http.MethodDelete, path, "", nil); rr.Code != http.StatusConflict || deleted != 0 {
		t.Fatalf("running: got %d, deleted %d: %s", rr.Code, deleted, rr.Body.String())
	}
	phase = "Failed"
	if rr := doJSON(t, s.Handler(), http.MethodDelete, path, "", nil); rr.Code != http.StatusNoContent || deleted != 1 {
		t.Fatalf("failed: got %d, deleted %d: %s", rr.Code, deleted, rr.Body.String())
	}
}

func TestRemedyRoutesRespectNamespaceScopingAndViewers(t *testing.T) {
	fk := newFakeKube()
	kubeSrv := httptest.NewServer(fk.handler())
	defer kubeSrv.Close()
	s := &Server{
		Kube: mustKubeClientAt(t, kubeSrv.URL),
		Users: []User{
			{Username: "tenant", PasswordHash: hashFor(t, "correct-horse"), Namespaces: []string{"mine"}},
			{Username: "viewer", PasswordHash: hashFor(t, "correct-horse"), Role: "viewer", Namespaces: []string{"default"}},
		},
		SessionSecret:           []byte("test-session-secret"),
		NamespaceScopingEnabled: true,
	}
	h := s.Handler()
	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/machines/default/vm1/discard-hibernation", map[string]any{}},
		{http.MethodPost, "/api/v1/machines/default/vm1/rearm-health-restarts", map[string]any{}},
		{http.MethodDelete, "/api/v1/machinebackuprestores/default/r1", nil},
		{http.MethodPatch, "/api/v1/machinesets/default/web/pause", map[string]any{"paused": true}},
	}
	for _, user := range []string{"tenant", "viewer"} {
		token := loginToken(t, h, user, "correct-horse")
		for _, r := range routes {
			if rr := doJSON(t, h, r.method, r.path, token, r.body); rr.Code != http.StatusForbidden {
				t.Errorf("%s %s %s: got %d: %s", user, r.method, r.path, rr.Code, rr.Body.String())
			}
		}
	}
	if len(fk.patches) != 0 {
		t.Fatalf("patches %v", fk.patches)
	}
}

func TestInsightsFlagUncontrollableAndUnreachableMachines(t *testing.T) {
	m := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod"},
		Status: model.MachineStatus{Phase: "Running", Conditions: []model.Condition{
			{Type: model.ConditionRuntimeControllable, Status: "False", Reason: model.ReasonControlSocketMissing},
			{Type: model.ConditionNodeUnreachable, Status: "True"},
		}},
	}
	got := computeInsights(insightInput{Machines: []model.Machine{m}}, time.Now())
	if len(got) != 2 || got[0].ID != "node-unreachable/prod/db" || got[1].ID != "runtime-control/prod/db" || !strings.Contains(got[1].Title, "power-cycled") {
		t.Fatalf("insights %+v", got)
	}
	m.Status.Phase = "Halted"
	if got := computeInsights(insightInput{Machines: []model.Machine{m}}, time.Now()); len(got) != 0 {
		t.Fatalf("a halted machine is not flagged: %+v", got)
	}
}

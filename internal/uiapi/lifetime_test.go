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

// lifetimeAPI serves one Machine, refusing the first `conflicts` patches.
type lifetimeAPI struct {
	machine   model.Machine
	conflicts int
	patches   []map[string]any
	created   *model.Machine
}

func (a *lifetimeAPI) server(t *testing.T) *Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/machines/db"):
			_ = json.NewEncoder(w).Encode(a.machine)
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/machines/db"):
			var p map[string]any
			_ = json.NewDecoder(r.Body).Decode(&p)
			a.patches = append(a.patches, p)
			if a.conflicts > 0 {
				a.conflicts--
				http.Error(w, `{"reason":"Conflict"}`, http.StatusConflict)
				return
			}
			_ = json.NewEncoder(w).Encode(a.machine)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/machines"):
			var m model.Machine
			_ = json.NewDecoder(r.Body).Decode(&m)
			a.created = &m
			_ = json.NewEncoder(w).Encode(m)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return newTestServerFor(t, srv.URL, "tok")
}

func TestMachineLifetimeExtendAndClear(t *testing.T) {
	api := &lifetimeAPI{conflicts: 1, machine: model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "default", ResourceVersion: "7", CreationTimestamp: time.Now().Add(-time.Hour).UTC()},
		Spec:     model.MachineSpec{Lifecycle: &model.LifecycleSpec{MaxLifetimeSeconds: 7200, IdleTimeoutSeconds: 600}},
	}}
	h := api.server(t).Handler()
	const path = "/api/v1/machines/default/db/lifetime"

	rr := doJSON(t, h, http.MethodPost, path, "tok", map[string]any{"extendSeconds": 3600})
	if rr.Code != http.StatusNoContent {
		t.Fatalf("extend: %d %s", rr.Code, rr.Body)
	}
	if len(api.patches) != 2 {
		t.Fatalf("want a retry after the conflict, got %d patches", len(api.patches))
	}
	got, _ := json.Marshal(api.patches[1])
	want := `{"metadata":{"resourceVersion":"7"},"spec":{"lifecycle":{"maxLifetimeSeconds":10800}}}`
	if string(got) != want {
		t.Fatalf("patch %s, want %s", got, want)
	}

	rr = doJSON(t, h, http.MethodPost, path, "tok", map[string]any{"keepForever": true})
	if rr.Code != http.StatusNoContent {
		t.Fatalf("keep forever: %d %s", rr.Code, rr.Body)
	}
	got, _ = json.Marshal(api.patches[2]["spec"])
	if string(got) != `{"lifecycle":{"maxLifetimeSeconds":null}}` {
		t.Fatalf("clear patch %s", got)
	}

	for _, body := range []map[string]any{{}, {"extendSeconds": -60}, {"extendSeconds": 60, "keepForever": true}, {"extendSeconds": int64(1) << 60}} {
		if rr = doJSON(t, h, http.MethodPost, path, "tok", body); rr.Code != http.StatusBadRequest {
			t.Errorf("%v: %d", body, rr.Code)
		}
	}
	api.machine.Spec.Lifecycle = nil
	if rr = doJSON(t, h, http.MethodPost, path, "tok", map[string]any{"extendSeconds": 60}); rr.Code != http.StatusConflict {
		t.Fatalf("extend without expiry: %d %s", rr.Code, rr.Body)
	}
	if len(api.patches) != 3 {
		t.Fatalf("refused requests must not patch: %d", len(api.patches))
	}
}

func TestCreateMachineLifetime(t *testing.T) {
	api := &lifetimeAPI{}
	h := api.server(t).Handler()
	body := map[string]any{"name": "db", "image": "/img.qcow2", "maxLifetimeSeconds": 7200}
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines", "tok", body); rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rr.Code, rr.Body)
	}
	if l := api.created.Spec.Lifecycle; l == nil || l.MaxLifetimeSeconds != 7200 {
		t.Fatalf("lifecycle %+v", l)
	}
	delete(body, "maxLifetimeSeconds")
	doJSON(t, h, http.MethodPost, "/api/v1/machines", "tok", body)
	if api.created.Spec.Lifecycle != nil {
		t.Fatalf("no expiry by default, got %+v", api.created.Spec.Lifecycle)
	}
	body["maxLifetimeSeconds"] = -1
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines", "tok", body); rr.Code != http.StatusBadRequest {
		t.Fatalf("negative lifetime: %d", rr.Code)
	}
}

func TestOverviewNodesUnknownToScopedOperator(t *testing.T) {
	fk := newFakeKube()
	s := newNamespaceScopingTestServer(t, fk, []User{
		{Username: "bob", PasswordHash: hashFor(t, "bob-pw"), Namespaces: []string{"default"}},
	}, nil, true)
	h := s.Handler()
	token := loginToken(t, h, "bob", "bob-pw")
	rr := doJSON(t, h, http.MethodGet, "/api/v1/overview", token, nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"nodes":null`) {
		t.Fatalf("nodes must be null, not 0: %d %s", rr.Code, rr.Body)
	}
	rr = doJSON(t, h, http.MethodPost, "/api/v1/machines/other/db/lifetime", token, map[string]any{"keepForever": true})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("lifetime outside the operator's namespaces: %d %s", rr.Code, rr.Body)
	}
}

func TestInsightsSayWhatCouldNotBeChecked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/machinequotas") || strings.HasSuffix(r.URL.Path, "/nodes") {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer srv.Close()
	rr := doJSON(t, newTestServerFor(t, srv.URL, "tok").Handler(), http.MethodGet, "/api/v1/insights", "tok", nil)
	for _, want := range []string{"Quotas could not be checked", "Nodes could not be checked"} {
		if !strings.Contains(rr.Body.String(), want) {
			t.Errorf("missing %q in %d %s", want, rr.Code, rr.Body)
		}
	}
}

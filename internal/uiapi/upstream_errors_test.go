// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// refusingServer answers every write to the fake API server with code, as a
// real metav1.Status body. Reads of a Machine succeed.
func refusingServer(t *testing.T, code int) (http.Handler, *[]string) {
	t.Helper()
	writes := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			m := model.Machine{Metadata: model.ObjectMeta{Name: "db", Namespace: "default"}, Spec: model.MachineSpec{Volumes: []model.MachineVolume{{Name: "root", ClaimName: "c"}}}}
			if strings.HasSuffix(r.URL.Path, "/machines") {
				m.Spec.NodeName = "n1"
				_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{m}})
				return
			}
			_ = json.NewEncoder(w).Encode(m)
			return
		}
		*writes = append(*writes, r.Method+" "+r.URL.Path)
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "code": code, "message": "refused by the API server"})
	}))
	t.Cleanup(srv.Close)
	kc, err := kube.New(srv.URL, "", "", false)
	if err != nil {
		t.Fatalf("kube.New: %v", err)
	}
	return (&Server{Kube: kc}).Handler(), writes
}

func TestMutationsPassThroughAPIServerRefusals(t *testing.T) {
	calls := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/machines", createMachineRequest{Name: "Bad Name!", Image: "/i.qcow2"}},
		{http.MethodDelete, "/api/v1/machines/default/db", nil},
		{http.MethodPost, "/api/v1/machines/default/db/stop", nil},
		{http.MethodPost, "/api/v1/machines/default/db/priority", setPriorityRequest{Priority: 1}},
		{http.MethodPost, "/api/v1/snapshots", createSnapshotRequest{Machine: "db"}},
		{http.MethodDelete, "/api/v1/snapshots/default/s1", nil},
		{http.MethodPost, "/api/v1/migrations/evacuate", map[string]any{"node": "n1"}},
	}
	for _, code := range []int{400, 403, 404, 409, 422} {
		h, _ := refusingServer(t, code)
		for _, c := range calls {
			rr := doJSON(t, h, c.method, c.path, "", c.body)
			var out struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(rr.Body.Bytes(), &out)
			if rr.Code != code || !strings.HasSuffix(out.Error, "refused by the API server") || strings.Contains(out.Error, "HTTP ") {
				t.Errorf("%s %s with upstream %d: got %d %q", c.method, c.path, code, rr.Code, out.Error)
			}
		}
	}
}

func TestUpstreamFailuresStayBadGateway(t *testing.T) {
	// 401 is kairon-ui's own credential; passing it on would sign the operator out.
	for _, code := range []int{401, 500, 503} {
		h, _ := refusingServer(t, code)
		rr := doJSON(t, h, http.MethodDelete, "/api/v1/machines/default/db", "", nil)
		if rr.Code != http.StatusBadGateway {
			t.Errorf("upstream %d: got %d, want 502", code, rr.Code)
		}
	}
}

func TestDeleteSnapshot(t *testing.T) {
	h, writes := refusingServer(t, http.StatusOK)
	rr := doJSON(t, h, http.MethodDelete, "/api/v1/snapshots/default/s1", "", nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", rr.Code, rr.Body.String())
	}
	want := "DELETE /apis/kairon.zyvor.dev/v1/namespaces/default/machinesnapshots/s1"
	if len(*writes) != 1 || (*writes)[0] != want {
		t.Fatalf("writes = %v, want %q", *writes, want)
	}
}

func TestCreateSnapshotRefusesMachineWithoutVolumes(t *testing.T) {
	fk := newFakeKube()
	fk.machines["db"] = model.Machine{Metadata: model.ObjectMeta{Name: "db", Namespace: "default"}}
	h := newTestServer(t, fk, "").Handler()
	rr := doJSON(t, h, http.MethodPost, "/api/v1/snapshots", "", createSnapshotRequest{Machine: "db"})
	if rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), "PVC-backed") {
		t.Fatalf("got %d: %s", rr.Code, rr.Body.String())
	}
	if len(fk.snapshots) != 0 {
		t.Fatalf("a snapshot was created: %v", fk.snapshots)
	}
}

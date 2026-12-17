// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

// The reason FluxVM refuses a capture reaches the dashboard through both hops.
func TestNetworkCaptureRefusalKeepsReasonAndStatus(t *testing.T) {
	status := http.StatusBadRequest
	h, done := incidentServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":"VM is not attached to the eBPF dataplane"}`))
	}, []User{{Username: "root", PasswordHash: hashFor(t, "correct-horse"), IsAdmin: true}})
	defer done()
	token := loginToken(t, h, "root", "correct-horse")

	const base = "/api/v1/machines/default/vm1/network-capture"
	// 401 goes last: after one the node's FluxVM client backs off, and answers
	// every later call itself without asking FluxVM.
	for _, tc := range []struct{ upstream, want int }{
		{http.StatusBadRequest, http.StatusBadRequest}, {http.StatusNotFound, http.StatusNotFound},
		{http.StatusConflict, http.StatusConflict}, {http.StatusInternalServerError, http.StatusBadGateway},
		{http.StatusUnauthorized, http.StatusBadGateway},
	} {
		upstream, want := tc.upstream, tc.want
		status = upstream
		wantText := "not attached to the eBPF dataplane"
		if upstream == http.StatusUnauthorized {
			// FluxVM rejecting the node's own token says how to fix it.
			wantText = "--fluxvm-token-file"
		}
		for _, call := range []struct{ method, path string }{
			{http.MethodPost, base}, {http.MethodGet, base}, {http.MethodGet, base + "/tok"},
		} {
			rr := doJSON(t, h, call.method, call.path, token, map[string]any{"token": "tok", "seconds": 5})
			if rr.Code != want || !strings.Contains(rr.Body.String(), wantText) {
				t.Errorf("%s %s with FluxVM %d: %d %s", call.method, call.path, upstream, rr.Code, rr.Body.String())
			}
		}
	}
}

func TestCreateMigrationRefusesUnplacedMachine(t *testing.T) {
	fk := newFakeKube()
	fk.machines["db"] = model.Machine{Metadata: model.ObjectMeta{Name: "db", Namespace: "default"}, Spec: model.MachineSpec{PowerState: "Stopped"}}
	h := newTestServer(t, fk, "").Handler()
	rr := doJSON(t, h, http.MethodPost, "/api/v1/migrations", "", createMigrationRequest{Machine: "db"})
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "not been placed") {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
}

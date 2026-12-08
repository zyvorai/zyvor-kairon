// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/consoleproxy"
	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/model"
)

// restoreRig is kairon-ui over a real node relay over the given FluxVM.
func restoreRig(t *testing.T, flux http.HandlerFunc) (*fakeKube, func(method, path string, body any) *httptest.ResponseRecorder) {
	t.Helper()
	fluxSrv := httptest.NewServer(flux)
	t.Cleanup(fluxSrv.Close)
	nodeSrv := httptest.NewServer((&consoleproxy.Server{Flux: fluxvm.New(fluxSrv.URL, ""), Token: "relay"}).Handler())
	t.Cleanup(nodeSrv.Close)
	host, port, err := net.SplitHostPort(strings.TrimPrefix(nodeSrv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	fk := newFakeKube()
	fk.machines["vm1"] = model.Machine{
		Metadata: model.ObjectMeta{Name: "vm1", Namespace: "default"},
		Status:   model.MachineStatus{Phase: "Running", NodeName: "worker-1", RuntimeID: "runtime-1"},
	}
	fk.nodes = []model.Node{{
		Metadata: model.ObjectMeta{Name: "worker-1"},
		Status:   model.NodeStatus{Addresses: []model.NodeAddress{{Type: "InternalIP", Address: host}}},
	}}
	s, token := newAdminServer(t, fk)
	s.ConsoleToken, s.ConsolePort = "relay", port
	h := s.Handler()
	return fk, func(method, path string, body any) *httptest.ResponseRecorder {
		return doJSON(t, h, method, "/api/v1/machines/default/vm1/"+path, token, body)
	}
}

func TestRestoreHoldsTheRuntimeOnlyWhileItRuns(t *testing.T) {
	for _, tc := range []struct {
		name     string
		loadFail int
		wantHeld bool
	}{
		{"succeeds", 0, false},
		// A definite failure releases the hold, so the node starts the VM again.
		{"FluxVM refuses", http.StatusBadRequest, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fk *fakeKube
			var heldAtStop bool
			fk, call := restoreRig(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/vms/runtime-1/stop":
					_, heldAtStop = model.ActiveRuntimeHold(fk.machines["vm1"].Metadata, time.Now())
				case "/v1/vms/runtime-1/start-from-snapshot":
					if tc.loadFail != 0 {
						http.Error(w, "boom", tc.loadFail)
						return
					}
				default:
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "runtime-1", Status: "Running"})
			})
			rr := call(http.MethodPost, "vm-restore-snapshot", vmSnapshotRequest{Tag: "t"})
			if (rr.Code == http.StatusOK) != (tc.loadFail == 0) {
				t.Fatalf("restore: %d %s", rr.Code, rr.Body.String())
			}
			if !heldAtStop {
				t.Fatal("the Machine was not held when FluxVM was told to stop it")
			}
			if _, held := fk.machines["vm1"].Metadata.Annotations[model.AnnotationRuntimeHold]; held != tc.wantHeld {
				t.Fatalf("hold left = %v, want %v", held, tc.wantHeld)
			}
		})
	}
}

// Without an answer the restore may still be running.
func TestRestoreKeepsTheHoldWhenTheNodeDoesNotAnswer(t *testing.T) {
	fk, call := restoreRig(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	fk.nodes[0].Status.Addresses[0].Address = "127.0.0.2"
	if rr := call(http.MethodPost, "vm-restore-snapshot", vmSnapshotRequest{Tag: "t"}); rr.Code == http.StatusOK {
		t.Fatalf("restore: %d", rr.Code)
	}
	if _, ok := model.ActiveRuntimeHold(fk.machines["vm1"].Metadata, time.Now()); !ok {
		t.Fatal("hold released although the node never answered")
	}
}

func TestCheckpointActionsRefusedDuringARestore(t *testing.T) {
	fk, call := restoreRig(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("FluxVM reached: %s %s", r.Method, r.URL.Path)
	})
	m := fk.machines["vm1"]
	m.Metadata.Annotations = map[string]string{model.AnnotationRuntimeHold: model.RuntimeHold{Operation: "restore", ExpiresAt: time.Now().Add(time.Minute)}.String()}
	fk.machines["vm1"] = m
	for _, rr := range []*httptest.ResponseRecorder{
		call(http.MethodPost, "vm-restore-snapshot", vmSnapshotRequest{Tag: "t"}),
		call(http.MethodPost, "vm-snapshot", vmSnapshotRequest{Tag: "t"}),
		call(http.MethodDelete, "vm-snapshots/t", nil),
	} {
		if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "in progress") {
			t.Fatalf("expected 409, got %d: %s", rr.Code, rr.Body.String())
		}
	}
}

func TestFluxVMSafetySnapshotsAreHidden(t *testing.T) {
	_, call := restoreRig(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []fluxvm.SnapshotInfo{{Tag: "mine"}, {Tag: "fluxvm-before-restore-123"}}})
	})
	rr := call(http.MethodGet, "vm-snapshots", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "mine") || strings.Contains(rr.Body.String(), "fluxvm-before-restore") {
		t.Fatalf("list: %d %s", rr.Code, rr.Body.String())
	}
	if rr := call(http.MethodPost, "vm-snapshot", vmSnapshotRequest{Tag: "fluxvm-before-restore-x"}); rr.Code != http.StatusBadRequest {
		t.Fatalf("reserved tag: %d", rr.Code)
	}
}

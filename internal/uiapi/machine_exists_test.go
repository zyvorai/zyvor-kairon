// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func TestCreatesRefuseUnknownMachine(t *testing.T) {
	fk := newFakeKube()
	h := newTestServer(t, fk, "").Handler()
	for _, c := range []struct {
		path string
		body any
	}{
		{"/api/v1/migrations", createMigrationRequest{Machine: "qa-nope"}},
		{"/api/v1/snapshots", createSnapshotRequest{Machine: "qa-nope"}},
		{"/api/v1/exports", createExportRequest{MachineName: "qa-nope"}},
	} {
		rr := doJSON(t, h, http.MethodPost, c.path, "", c.body)
		if rr.Code != http.StatusNotFound || !strings.Contains(rr.Body.String(), "machine qa-nope does not exist in namespace default; nothing was created") {
			t.Errorf("%s: %d %s", c.path, rr.Code, rr.Body.String())
		}
	}
	fk.mu.Lock()
	defer fk.mu.Unlock()
	if len(fk.migrations) != 0 || len(fk.snapshots) != 0 || len(fk.exports) != 0 {
		t.Errorf("something was created: %v %v %v", fk.migrations, fk.snapshots, fk.exports)
	}
}

func TestRestoreRefusesExistingMachineName(t *testing.T) {
	fk := newFakeKube()
	fk.machines["db"] = model.Machine{Metadata: model.ObjectMeta{Name: "db", Namespace: "default"}}
	h := newTestServer(t, fk, "").Handler()
	rr := doJSON(t, h, http.MethodPost, "/api/v1/restores", "", createRestoreRequest{SnapshotName: "s1", TargetClaimName: "c1", Machine: &model.RestoreMachineSpec{Name: "db"}})
	if rr.Code != http.StatusConflict || len(fk.restores) != 0 {
		t.Fatalf("%d %s %v", rr.Code, rr.Body.String(), fk.restores)
	}
}

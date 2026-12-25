// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"net/http"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/scheduler"
)

func TestNodeMaintenanceParksAKeptDiskInsteadOfMovingItCold(t *testing.T) {
	ctl, fake := newRecordingController(t, nil)
	nodes := []model.Node{maintNode("a", map[string]string{model.AnnotationMaintenance: "true", model.AnnotationMaintenanceFallback: "stop", model.AnnotationMaintenanceStrategy: "cold"}), maintNode("b", nil)}
	m := maintMachine("vm1", "a")
	m.Status.RootDisk = &model.RootDiskStatus{NodeName: "a"}
	machines := []model.Machine{m}

	ctl.reconcileNodeMaintenance(context.Background(), machines, nodes, nil, scheduler.BuildNodeLoad(machines, nil))

	if got := fake.find(http.MethodPost, "/machinemigrations"); len(got) != 0 {
		t.Fatalf("migrations=%+v, want none", got)
	}
	got := fake.find(http.MethodPatch, "/machines/vm1")
	if len(got) != 1 || dig(got[0].body, "spec", "powerState") != "Stopped" {
		t.Fatalf("patches=%+v, want parked in place", got)
	}
}

func TestColdMigrationOfAKeptDiskIsBlocked(t *testing.T) {
	ctl, fake := newRecordingController(t, nil)
	m := maintMachine("vm1", "a")
	m.Status.RootDisk = &model.RootDiskStatus{NodeName: "a"}
	mig := model.MachineMigration{
		Metadata: model.ObjectMeta{Name: "move", Namespace: "prod"},
		Spec:     model.MachineMigrationSpec{MachineName: "vm1", Strategy: "cold"},
	}
	err := ctl.reconcileMigration(context.Background(), mig, map[string]model.Machine{"prod/vm1": m}, []model.Machine{m},
		[]model.Node{maintNode("a", nil), maintNode("b", nil)}, map[string]scheduler.NodeLoad{}, &migrationLoad{byNode: map[string]int{}, byMachine: map[string]string{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := fake.find(http.MethodPatch, "/machines/vm1"); len(got) != 0 {
		t.Fatalf("machine must not be stopped: %+v", got)
	}
	got := fake.find(http.MethodPatch, "/machinemigrations/move/status")
	if len(got) != 1 || dig(got[0].body, "status", "phase") != "Blocked" {
		t.Fatalf("patches=%+v", got)
	}
}

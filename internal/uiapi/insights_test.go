// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

func findInsight(list []insight, id string) (insight, bool) {
	for _, i := range list {
		if i.ID == id {
			return i, true
		}
	}
	return insight{}, false
}

func TestComputeInsightsRules(t *testing.T) {
	now := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)

	failed := model.Machine{Metadata: model.ObjectMeta{Name: "db", Namespace: "prod"}, Status: model.MachineStatus{Phase: "Failed", Message: "boom"}}
	stuck := model.Machine{
		Metadata: model.ObjectMeta{Name: "web", Namespace: "prod"},
		Status: model.MachineStatus{Conditions: []model.Condition{
			{Type: "Scheduled", Status: "False", Reason: "Unschedulable", Message: "no node fits", LastTransitionTime: now.Add(-10 * time.Minute)},
		}},
	}
	fresh := model.Machine{
		Metadata: model.ObjectMeta{Name: "new", Namespace: "prod"},
		Status: model.MachineStatus{Conditions: []model.Condition{
			{Type: "Scheduled", Status: "False", Reason: "Unschedulable", LastTransitionTime: now.Add(-time.Minute)},
		}},
	}
	packed := model.Machine{Metadata: model.ObjectMeta{Name: "big", Namespace: "prod"}, Spec: model.MachineSpec{NodeName: "n1", PowerState: "Running"}, Status: model.MachineStatus{Phase: "Running"}}
	packed.Spec.Resources.CPU = "15"
	packed.Spec.Resources.Memory = "1Gi"

	max := 10
	in := insightInput{
		Machines: []model.Machine{failed, stuck, fresh, packed},
		Migrations: []model.MachineMigration{
			{Metadata: model.ObjectMeta{Name: "m1", Namespace: "prod"}, Status: model.MachineMigrationStatus{Phase: "NeedsRecovery", Message: "operator action"}},
			{Metadata: model.ObjectMeta{Name: "m2", Namespace: "prod", CreationTimestamp: now.Add(-time.Hour)}, Status: model.MachineMigrationStatus{Phase: "Transferring"}},
			{Metadata: model.ObjectMeta{Name: "m3", Namespace: "prod", CreationTimestamp: now.Add(-time.Hour)}, Status: model.MachineMigrationStatus{Phase: "Succeeded"}},
		},
		Nodes: []model.Node{
			{Metadata: model.ObjectMeta{Name: "n1"}, Status: model.NodeStatus{
				Conditions: []model.NodeCondition{{Type: "Ready", Status: "True"}}, Allocatable: map[string]string{"cpu": "16", "memory": "64Gi"}}},
			{Metadata: model.ObjectMeta{Name: "n2"}, Status: model.NodeStatus{Conditions: []model.NodeCondition{{Type: "Ready", Status: "False"}}}},
		},
		Quotas: []model.MachineQuota{{
			Metadata: model.ObjectMeta{Name: "q", Namespace: "prod"},
			Spec:     model.MachineQuotaSpec{MaxMachines: &max},
			Status:   model.MachineQuotaStatus{UsedMachines: 9},
		}},
	}
	got := computeInsights(in, now)

	for _, id := range []string{
		"machine-failed/prod/db", "unschedulable/prod/web", "migration-recovery/prod/m1",
		"migration-stuck/prod/m2", "node-packed/n1", "quota-near/prod/q",
	} {
		if _, ok := findInsight(got, id); !ok {
			t.Errorf("missing insight %s; got %+v", id, got)
		}
	}
	for _, id := range []string{"unschedulable/prod/new", "migration-stuck/prod/m3", "node-not-ready/n2"} {
		if _, ok := findInsight(got, id); ok {
			t.Errorf("unexpected insight %s", id)
		}
	}
	if len(got) == 0 || got[0].Severity != sevCritical {
		t.Errorf("criticals should sort first: %+v", got)
	}
}

func TestNodeNotReadyOnlyWithMachines(t *testing.T) {
	now := time.Now()
	m := model.Machine{Metadata: model.ObjectMeta{Name: "a", Namespace: "d"}, Spec: model.MachineSpec{NodeName: "n2", PowerState: "Running"}, Status: model.MachineStatus{Phase: "Running"}}
	n := model.Node{Metadata: model.ObjectMeta{Name: "n2"}, Status: model.NodeStatus{Conditions: []model.NodeCondition{{Type: "Ready", Status: "False"}}}}
	if _, ok := findInsight(computeInsights(insightInput{Machines: []model.Machine{m}, Nodes: []model.Node{n}}, now), "node-not-ready/n2"); !ok {
		t.Error("node with machines and not Ready should be flagged")
	}
}

func TestInsightsEndpointReturnsEmptyArray(t *testing.T) {
	h := newTestServer(t, newFakeKube(), "").Handler()
	rr := doJSON(t, h, http.MethodGet, "/api/v1/insights", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
	}
	var got []insight
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil || got == nil {
		t.Fatalf("want empty JSON array, got %q (%v)", rr.Body.String(), err)
	}
}

func TestComputeInsightsMigrationOfDeletedMachine(t *testing.T) {
	now := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)
	mig := func(name, machine, phase string) model.MachineMigration {
		return model.MachineMigration{
			Metadata: model.ObjectMeta{Name: name, Namespace: "prod", CreationTimestamp: now.Add(-time.Hour)},
			Spec:     model.MachineMigrationSpec{MachineName: machine},
			Status:   model.MachineMigrationStatus{Phase: phase, Message: "why"},
		}
	}
	out := computeInsights(insightInput{
		// "gone" exists only in another namespace.
		Machines: []model.Machine{
			{Metadata: model.ObjectMeta{Name: "web", Namespace: "prod"}},
			{Metadata: model.ObjectMeta{Name: "gone", Namespace: "dev"}},
		},
		Migrations: []model.MachineMigration{
			mig("blocked-gone", "gone", "Blocked"),
			mig("blocked-live", "web", "Blocked"),
			mig("recovery-gone", "gone", "NeedsRecovery"),
			mig("running-gone", "gone", "Running"),
		},
	}, now)

	if _, ok := findInsight(out, "migration-stuck/prod/blocked-gone"); ok {
		t.Errorf("Blocked migration of a deleted Machine still flagged: %+v", out)
	}
	if i, ok := findInsight(out, "migration-stuck/prod/blocked-live"); !ok || i.Detail != "why" {
		t.Errorf("Blocked migration of an existing Machine: %+v", out)
	}
	for _, id := range []string{"migration-recovery/prod/recovery-gone", "migration-stuck/prod/running-gone"} {
		if i, ok := findInsight(out, id); !ok || i.Detail != "Machine gone no longer exists. why" {
			t.Errorf("%s not flagged as orphaned: %+v", id, out)
		}
	}
}

func TestComputeInsightsRuntimeConfig(t *testing.T) {
	machine := func(name, phase, status string) model.Machine {
		return model.Machine{
			Metadata: model.ObjectMeta{Name: name, Namespace: "prod"},
			Status: model.MachineStatus{Phase: phase, Conditions: []model.Condition{
				{Type: model.ConditionRuntimeConfigReady, Status: status, Reason: "ReconcileFailed", Message: `attach disk "d": not found`},
			}},
		}
	}
	got := computeInsights(insightInput{Machines: []model.Machine{
		machine("bad", "Running", "False"), machine("fine", "Running", "True"), machine("off", "Stopped", "False"),
	}}, time.Now())
	in, ok := findInsight(got, "runtime-config/prod/bad")
	if !ok || len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	if in.Detail != `attach disk "d": not found` || in.Page != "machines" || in.Target != "prod/bad" {
		t.Errorf("insight %+v", in)
	}
}

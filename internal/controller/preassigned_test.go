// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"testing"

	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/scheduler"
)

// spec.nodeName set by whoever created the Machine skips the scheduler, so
// quota and capacity must be checked before it first starts.
func TestPreassignedMachineIsNotAdmittedForFree(t *testing.T) {
	machine := func(name, phase, runtimeID string) model.Machine {
		m := model.Machine{}
		m.Metadata.Name, m.Metadata.Namespace = name, "prod"
		m.Spec.NodeName, m.Spec.Resources = "worker-1", model.ResourceSpec{CPU: "1", Memory: "512Mi"}
		m.Status.Phase, m.Status.RuntimeID = phase, runtimeID
		return m
	}
	max := 1
	quotas := []model.MachineQuota{{
		Metadata: model.ObjectMeta{Name: "q", Namespace: "prod"},
		Spec:     model.MachineQuotaSpec{MaxMachines: &max},
	}}
	for _, phase := range []string{"", "Pending", "Blocked", "Failed"} {
		machines := []model.Machine{machine("first", "Running", "vm-1"), machine("second", phase, "")}
		if _, blocked := buildQuota(quotas, machines, nil); blocked["prod/second"] == "" {
			t.Errorf("phase %q: preassigned Machine passed a full quota", phase)
		}
		if got := scheduler.BuildNodeLoad(machines, nil)["worker-1"].CPUMilli; got != scheduler.BuildNodeLoad(machines[:1], nil)["worker-1"].CPUMilli {
			t.Errorf("phase %q: unadmitted Machine already holds capacity", phase)
		}
	}
	// Once admitted it holds its place against a later one.
	first := machine("admitted", "", "")
	first.Status.Restart = &model.RestartStatus{Admitted: true}
	machines := []model.Machine{first, machine("second", "", "")}
	_, blocked := buildQuota(quotas, machines, nil)
	if blocked["prod/admitted"] != "" || blocked["prod/second"] == "" {
		t.Errorf("blocked=%v", blocked)
	}
}

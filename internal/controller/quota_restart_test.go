// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func restarting(name string) model.Machine {
	m := scheduledMachine(name, "worker-1")
	m.Spec.PowerState = "Running"
	m.Status.Phase = "Stopped"
	return m
}

func oneMoreQuota(max int) []model.MachineQuota {
	return []model.MachineQuota{{
		Metadata: model.ObjectMeta{Name: "q", Namespace: "prod"},
		Spec:     model.MachineQuotaSpec{MaxMachines: &max},
	}}
}

// Stop b, create c in its place, start b again: b must not get in.
func TestRestartOverQuotaIsBlocked(t *testing.T) {
	machines := []model.Machine{scheduledMachine("a", "worker-1"), restarting("b"), scheduledMachine("c", "worker-1")}
	trackers, blocked := buildQuota(oneMoreQuota(2), machines, nil)
	if blocked["prod/b"] == "" {
		t.Fatalf("restart of b was admitted over maxMachines; blocked=%v", blocked)
	}
	if got := trackers["prod"][0].used.UsedMachines; got != 2 {
		t.Fatalf("a blocked restart must not count: used=%d", got)
	}
}

// When only one of two fits, exactly one is admitted whatever the list order.
func TestRestartAdmissionIgnoresListOrder(t *testing.T) {
	a, b, c := scheduledMachine("a", "worker-1"), restarting("b"), restarting("c")
	for _, machines := range [][]model.Machine{{a, b, c}, {c, b, a}} {
		_, blocked := buildQuota(oneMoreQuota(2), machines, nil)
		if len(blocked) != 1 || blocked["prod/c"] == "" {
			t.Fatalf("want only c blocked, got %v", blocked)
		}
	}
	c.Spec.Priority = 10
	if _, blocked := buildQuota(oneMoreQuota(2), []model.Machine{a, b, c}, nil); blocked["prod/b"] == "" || len(blocked) != 1 {
		t.Fatalf("higher priority must go first, got %v", blocked)
	}
}

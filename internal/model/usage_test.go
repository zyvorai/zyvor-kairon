// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"testing"
	"time"
)

func usageMachine(name, nodeName string, cpuPercent float64, memoryBytes uint64) Machine {
	return Machine{
		Metadata: ObjectMeta{Name: name, Namespace: "default"},
		Spec:     MachineSpec{NodeName: nodeName},
		Status: MachineStatus{
			ResourceUsage: &ResourceUsage{CPUPercent: cpuPercent, MemoryBytes: memoryBytes, SampleTime: time.Now().UTC().Format(time.RFC3339)},
		},
	}
}

// TestAggregateUsageByNodeSortsAndGroupsByNode is this function's own
// pure-function unit test, kept alongside the type it groups/sums --
// internal/kaironctl's kaironctl_test.go re-exercises the same function
// through `kaironctl top nodes`' HTTP/flag-parsing layer, and
// internal/uiapi's nodeusage_test.go through GET /api/v1/nodes/usage;
// this one is the fastest, most direct check of the shared rule itself.
func TestAggregateUsageByNodeSortsAndGroupsByNode(t *testing.T) {
	got := AggregateUsageByNode([]Machine{
		usageMachine("vm-3", "worker-2", 10, 100),
		usageMachine("vm-1", "worker-1", 20, 200),
		usageMachine("vm-2", "worker-1", 5, 50),
	}, time.Now())
	want := []NodeUsageAggregate{
		{Node: "worker-1", Machines: 2, Reporting: 2, CPUPercent: 25, MemoryBytes: 250},
		{Node: "worker-2", Machines: 1, Reporting: 1, CPUPercent: 10, MemoryBytes: 100},
	}
	if len(got) != len(want) {
		t.Fatalf("AggregateUsageByNode() = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestAggregateUsageByNodeUnscheduledMachineGroupsUnderDash mirrors
// `kaironctl get machines`' own dash(m.Spec.NodeName) rendering for a
// not-yet-scheduled Machine (empty Spec.NodeName) -- it must group under
// "-" rather than under "" or its own uniquely-empty bucket.
func TestAggregateUsageByNodeUnscheduledMachineGroupsUnderDash(t *testing.T) {
	got := AggregateUsageByNode([]Machine{
		usageMachine("vm-1", "", 10, 100),
	}, time.Now())
	if len(got) != 1 || got[0].Node != "-" {
		t.Fatalf("AggregateUsageByNode() = %+v, want a single row grouped under \"-\"", got)
	}
}

// TestAggregateUsageByNodeCountsUnreportedMachinesWithoutPanicking covers
// a Machine with no ResourceUsage at all sharing a node with one that has
// reported -- it must still count toward Machines and contribute zero to
// the sums, never panic on the nil *ResourceUsage.
func TestAggregateUsageByNodeCountsUnreportedMachinesWithoutPanicking(t *testing.T) {
	got := AggregateUsageByNode([]Machine{
		usageMachine("vm-1", "worker-1", 40, 1024*1024*1024),
		{Metadata: ObjectMeta{Name: "vm-2", Namespace: "default"}, Spec: MachineSpec{NodeName: "worker-1"}},
	}, time.Now())
	if len(got) != 1 {
		t.Fatalf("expected a single worker-1 row, got %+v", got)
	}
	if got[0].Machines != 2 {
		t.Errorf("expected both machines counted, got %+v", got[0])
	}
	if got[0].CPUPercent != 40 || got[0].MemoryBytes != 1024*1024*1024 {
		t.Errorf("expected sums to reflect only the reporting machine, got %+v", got[0])
	}
}

func TestCurrentUsageHidesOldUndatedAndPoweredDownSamples(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	for _, tc := range []struct {
		phase, sampleTime string
		want              bool
	}{
		{"Running", at(-time.Minute), true},
		{"Paused", at(-time.Minute), true},
		{"Running", at(time.Minute), true}, // small clock skew
		{"Running", at(-UsageMaxAge - time.Second), false},
		{"Running", at(UsageMaxAge + time.Second), false},
		{"Running", "", false}, // written by an older agent
		{"Halted", at(-time.Second), false},
		{"Hibernated", at(-time.Second), false},
		{"Stopped", at(-time.Second), false},
		{"Starting", at(-time.Second), false},
		{"Pending", at(-time.Second), false},
	} {
		m := Machine{Status: MachineStatus{Phase: tc.phase, ResourceUsage: &ResourceUsage{MemoryBytes: 1, SampleTime: tc.sampleTime}}}
		if got := m.CurrentUsage(now) != nil; got != tc.want {
			t.Errorf("phase %s sampleTime %q: current = %v, want %v", tc.phase, tc.sampleTime, got, tc.want)
		}
	}
	old := usageMachine("vm-1", "n", 10, 100)
	rows := AggregateUsageByNode([]Machine{old}, time.Now().Add(time.Hour))
	if rows[0] != (NodeUsageAggregate{Node: "n", Machines: 1}) {
		t.Errorf("old sample summed: %+v", rows[0])
	}
}

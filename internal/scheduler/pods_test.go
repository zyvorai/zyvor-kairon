// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package scheduler

import (
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func testPod(ns, node, phase, cpu, mem string) model.Pod {
	return model.Pod{
		Metadata: model.ObjectMeta{Namespace: ns, Name: "p"},
		Spec: model.PodSpec{NodeName: node, Containers: []model.PodContainer{{Name: "c",
			Resources: model.PodResources{Requests: map[string]string{"cpu": cpu, "memory": mem}}}}},
		Status: model.PodStatus{Phase: phase},
	}
}

func TestBuildNodeLoadCountsBoundLivePods(t *testing.T) {
	load := BuildNodeLoad(nil, []model.Pod{
		testPod("a", "n", "Running", "1", "1Gi"),
		testPod("a", "n", "Pending", "1", "1Gi"), // bound, not started: counts
		testPod("a", "", "Pending", "1", "1Gi"),
		testPod("a", "n", "Succeeded", "1", "1Gi"),
		testPod("a", "n", "Failed", "1", "1Gi"),
	})["n"]
	if load.CPUMilli != 2000 || load.MemoryMiB != 2048 || load.GuaranteedMemoryMiB != 2048 || load.Count != 0 {
		t.Fatalf("load = %+v", load)
	}
}

func TestWorkloadPodsDropsOnlyKaironsPlaceholders(t *testing.T) {
	mine := testPod("kairon-system", "n", "Running", "1", "1Gi")
	mine.Metadata.Labels = map[string]string{model.LabelCapacityReservation: "x"}
	forged := testPod("tenant", "n", "Running", "1", "1Gi")
	forged.Metadata.Labels = mine.Metadata.Labels
	got := WorkloadPods([]model.Pod{mine, forged}, "kairon-system")
	if len(got) != 1 || got[0].Metadata.Namespace != "tenant" {
		t.Fatalf("got %+v", got)
	}
}

func TestPodsNarrowOvercommit(t *testing.T) {
	n := rebalanceNodeFixture("n")
	n.Status.Allocatable = map[string]string{"cpu": "32", "memory": "16Gi"}
	n.Metadata.Annotations = map[string]string{model.AnnotationMemoryOvercommitRatio: "2"}
	load := BuildNodeLoad(nil, []model.Pod{testPod("a", "n", "Running", "1", "8Gi")})["n"]
	m := runningOn("vm", "n", "1", "16Gi")
	m.Spec.Resources.ElasticMemory = &model.ElasticMemorySpec{Min: "4Gi"}
	// Pods are not elastic: Machines may overcommit only the 8Gi they leave.
	if ok, _ := Fits(n, m, load); !ok {
		t.Fatal("16Gi = 2 x the 8Gi Pods leave, should fit")
	}
	m.Spec.Resources.Memory = "17Gi"
	if ok, _ := Fits(n, m, load); ok {
		t.Fatal("17Gi is over (16-8) x 2")
	}
	// Only elastic memory is scaled down; the rest is guaranteed in full.
	m.Spec.Resources.Memory = "16Gi"
	if cpu, mem := ReservationSize(m, n); cpu != 1000 || mem != 8192 {
		t.Fatalf("elastic reservation = %dm %dMi, want 1000m 8192Mi", cpu, mem)
	}
	if _, mem := ReservationSize(runningOn("vm", "n", "1", "16Gi"), n); mem != 16384 {
		t.Fatalf("fixed-size reservation = %dMi, want 16384Mi", mem)
	}
}

func TestMachineMemoryOverhead(t *testing.T) {
	t.Cleanup(func() { MachineMemoryOverheadMiB = 0 })
	if err := SetMachineMemoryOverhead("256Mi"); err != nil {
		t.Fatal(err)
	}
	n := rebalanceNodeFixture("n")
	n.Status.Allocatable = map[string]string{"cpu": "7500m", "memory": "4Gi"}
	if ok, _ := Fits(n, runningOn("vm", "", "1", "4Gi"), NodeLoad{}); ok {
		t.Fatal("4Gi guest plus overhead does not fit 4Gi")
	}
	if cpu, _, _ := Allocatable(n); cpu != 7500 {
		t.Fatalf("allocatable cpu = %d, want 7500", cpu)
	}
}

func TestMigrationNeedsBothNodes(t *testing.T) {
	m := runningOn("vm", "a", "2", "2Gi")
	mig := model.MachineMigration{Spec: model.MachineMigrationSpec{MachineName: "vm"}}
	mig.Metadata.Namespace = m.Metadata.Namespace
	for _, tc := range []struct {
		phase string
		extra int64
	}{{"Pending", 0}, {"Starting", 2000}, {"Running", 2000}, {"Cutover", 2000}, {"Stopping", 2000}, {"Failed", 0}, {"Succeeded", 0}} {
		mig.Status = model.MachineMigrationStatus{Phase: tc.phase, SourceNode: "a", TargetNode: "b"}
		load := BuildNodeLoad([]model.Machine{m}, nil)
		ReserveMigrations(load, []model.Machine{m}, []model.MachineMigration{mig})
		if load["a"].CPUMilli != 2000 || load["b"].CPUMilli != tc.extra {
			t.Errorf("%s: a=%d b=%d, want b=%d", tc.phase, load["a"].CPUMilli, load["b"].CPUMilli, tc.extra)
		}
	}
}

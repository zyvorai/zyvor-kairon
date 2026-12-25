// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package scheduler

import (
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func cpuNode(ratio string) model.Node {
	n := rebalanceNodeFixture("n") // 8 CPU, 16Gi
	if ratio != "" {
		n.Metadata.Annotations = map[string]string{model.AnnotationCPUOvercommitRatio: ratio}
	}
	return n
}

func TestCPUOvercommitRatio(t *testing.T) {
	cases := map[string]float64{"": 1, "1.5": 1.5, "0.5": 1, "junk": 1, "NaN": 1, "Inf": MaxCPUOvercommitRatio, "99": MaxCPUOvercommitRatio}
	for raw, want := range cases {
		if got := CPUOvercommitRatio(cpuNode(raw)); got != want {
			t.Errorf("ratio %q: got %v want %v", raw, got, want)
		}
	}
}

func TestCPUOvercommitLeavesPodsAndPinnedInFull(t *testing.T) {
	pinned := runningOn("pinned", "n", "2", "1Gi")
	pinned.Spec.Resources.CPUPinning = true
	load := BuildNodeLoad([]model.Machine{pinned}, []model.Pod{testPod("a", "n", "Running", "2", "1Gi")})["n"]
	// 8 - 2 (Pod) - 2 (pinned) = 4 CPUs left, 16 shared vCPUs at 4:1.
	n := cpuNode("4")
	for range 2 {
		m := runningOn("vm", "n", "8", "1Gi")
		if ok, why := Fits(n, m, load); !ok {
			t.Fatalf("shared vCPUs should fit: %s", why)
		}
		load = load.withCPU(m, 8000)
	}
	if got := ChargedCPUMilli(n, load); got != 8000 {
		t.Fatalf("charged = %d", got)
	}
	if ok, why := Fits(n, runningOn("vm", "n", "1", "1Gi"), load); ok || !strings.Contains(why, "already charged") {
		t.Fatalf("full node: ok=%v %q", ok, why)
	}
	// Without the annotation nothing is divided.
	if got := ChargedCPUMilli(cpuNode(""), load); got != load.CPUMilli {
		t.Fatalf("charged = %d, want %d", got, load.CPUMilli)
	}
}

func TestCPUOvercommitSingleAndPinnedMachines(t *testing.T) {
	n := cpuNode("4")
	if ok, why := Fits(n, runningOn("vm", "n", "9", "1Gi"), NodeLoad{}); ok {
		t.Fatalf("one Machine larger than the node must not fit: %q", why)
	}
	// A pinned Machine needs whole CPUs: 28 shared vCPUs charge 7 of 8.
	pinned := runningOn("vm", "n", "2", "1Gi")
	pinned.Spec.Resources.CPUPinning = true
	load := NodeLoad{CPUMilli: 28000}
	if ok, _ := Fits(n, pinned, load); ok {
		t.Fatal("2 pinned CPUs do not fit in the 1 CPU left")
	}
	if ok, why := Fits(n, runningOn("vm", "n", "4", "1Gi"), load); !ok {
		t.Fatalf("4 shared vCPUs fit in the 1 CPU left: %s", why)
	}
	if cpu, _ := ReservationSize(pinned, n); cpu != 2000 {
		t.Fatalf("pinned reservation = %d", cpu)
	}
	if cpu, _ := ReservationSize(runningOn("vm", "n", "1", "1Gi"), cpuNode("3")); cpu != 334 {
		t.Fatalf("shared reservation = %d, want rounded up", cpu)
	}
}

// CPU overcommit must not relax the memory limit.
func TestCPUOvercommitLeavesMemoryAlone(t *testing.T) {
	if ok, why := Fits(cpuNode("8"), runningOn("vm", "n", "1", "4Gi"), NodeLoad{MemoryMiB: 14 * 1024}); ok || !strings.Contains(why, "memory") {
		t.Fatalf("ok=%v %q", ok, why)
	}
}

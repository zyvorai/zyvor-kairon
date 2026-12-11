// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agentplane

import (
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func synthTopos() []model.NodeTopology {
	numa := 0
	n1 := model.NodeTopology{Metadata: model.ObjectMeta{Name: "gpu-1"}, Status: model.NodeTopologyStatus{
		Devices: []model.TopologyDevice{
			{BDF: "0000:17:00.0", Class: "gpu", Vendor: "10de", Device: "2330", VRAMGiB: 80, NUMANode: &numa, Allocatable: true, Health: model.DeviceHealthy},
			{BDF: "0000:86:00.0", Class: "gpu", Vendor: "10de", Device: "2330", VRAMGiB: 80, Allocatable: true, Health: model.DeviceUnhealthy, HealthReasons: []string{"1 fatal PCIe AER errors"}},
			{BDF: "0000:b0:00.0", Class: "gpu", Vendor: "10de", Device: "2330", VRAMGiB: 80, Allocatable: true, Allocated: true},
			{BDF: "0000:c0:00.0", Class: "nic", Vendor: "15b3", Allocatable: true},
		}}}
	n2 := model.NodeTopology{Metadata: model.ObjectMeta{Name: "gpu-2"}, Status: model.NodeTopologyStatus{
		Devices: []model.TopologyDevice{
			{BDF: "0000:17:00.0", Class: "gpu", Vendor: "10de", Device: "20b5", VRAMGiB: 40, Allocatable: false, Health: model.DeviceDegraded, HealthReasons: []string{"uncorrectable ECC errors"}},
		},
		MediatedDevices: []model.TopologyMediatedParent{{Parent: "0000:17:00.0", Class: "gpu", Vendor: "10de", Device: "20b5", Allocatable: false, Health: model.DeviceDegraded, HealthReasons: []string{"uncorrectable ECC errors"},
			Types: []model.TopologyMediatedType{{ID: "nvidia-558", Name: "GRID A100-3-20C", Available: 2, FramebufferMiB: 20480}}}}}}
	n3 := model.NodeTopology{Metadata: model.ObjectMeta{Name: "cpu-1"}, Status: model.NodeTopologyStatus{
		Devices: []model.TopologyDevice{{BDF: "0000:01:00.0", Class: "nic", Allocatable: true}}}}
	return []model.NodeTopology{n2, n3, n1}
}

func TestListGPUs(t *testing.T) {
	got := ListGPUs(synthTopos())
	if len(got) != 2 || got[0].Node != "gpu-1" || got[1].Node != "gpu-2" {
		t.Fatalf("nodes = %+v", got)
	}
	g1 := got[0]
	if len(g1.Devices) != 3 {
		t.Fatalf("nic must not be listed: %+v", g1.Devices)
	}
	free := map[string]bool{}
	for _, d := range g1.Devices {
		free[d.BDF] = d.Free
	}
	if !free["0000:17:00.0"] || free["0000:86:00.0"] || free["0000:b0:00.0"] {
		t.Fatalf("free = %v", free)
	}
	g2 := got[1]
	if len(g2.Devices) != 0 || len(g2.Parents) != 1 || g2.Parents[0].Profiles[0].Available != 2 {
		t.Fatalf("mediated parent must be listed once, as a parent: %+v", g2)
	}
	if ListGPUs(nil) == nil {
		t.Fatal("empty result must be a list, not null")
	}
}

func TestGPUHealth(t *testing.T) {
	rep := GPUHealth(synthTopos())
	if rep.Apply || rep.Unhealthy != 1 || rep.Degraded != 1 || rep.Unknown != 1 {
		t.Fatalf("report = %+v", rep)
	}
	by := map[string]GPUHealthEntry{}
	for _, e := range rep.Entries {
		by[e.Node+"/"+e.Device] = e
	}
	if e := by["gpu-1/0000:86:00.0"]; !e.AER || !e.Excluded || e.ECC {
		t.Fatalf("aer entry = %+v", e)
	}
	if e := by["gpu-2/0000:17:00.0"]; !e.ECC || !e.Excluded || e.Kind != "mediated-parent" || e.Why != "not in the node's allowlist" {
		t.Fatalf("ecc entry = %+v", e)
	}
	if e := by["gpu-1/0000:17:00.0"]; e.Excluded || e.AER || e.ECC {
		t.Fatalf("healthy entry = %+v", e)
	}
}

func TestExplainGPUPending(t *testing.T) {
	topos := synthTopos()
	// Two whole H100-class GPUs: gpu-1 has only one free, the rest are
	// unhealthy or held.
	ex := ExplainGPUPending("train", []model.MachineDevice{{Name: "g", Class: "gpu", Vendor: "nvidia", Count: 2}}, topos,
		[]NodeFit{{Name: "scheduler", Reasons: []string{"no node has 2 gpu"}}})
	if !ex.Pending || ex.Apply || len(ex.Scheduler) != 1 {
		t.Fatalf("ex = %+v", ex)
	}
	var n1 GPUNodeVerdict
	for _, n := range ex.Nodes {
		if n.Node == "gpu-1" {
			n1 = n
		}
	}
	if n1.Candidates != 1 || n1.Fits || n1.Excluded["unhealthy"] != 1 || n1.Excluded["held by another VM"] != 1 {
		t.Fatalf("gpu-1 verdict = %+v", n1)
	}
	if !strings.Contains(strings.Join(ex.Hints, "|"), "gpu_health") {
		t.Fatalf("hints = %v", ex.Hints)
	}

	// One GPU fits on gpu-1.
	if ex := ExplainGPUPending("one", []model.MachineDevice{{Class: "gpu", Model: "2330"}}, topos, nil); ex.Pending {
		t.Fatalf("a free GPU exists: %+v", ex)
	}

	// Profile: the only parent is outside the allowlist and Degraded.
	ex = ExplainGPUPending("vgpu", []model.MachineDevice{{Class: "gpu", Profile: "GRID A100-3-20C"}}, topos, nil)
	if !ex.Pending {
		t.Fatalf("not allowlisted parent must not fit: %+v", ex)
	}
	// minMemory above the profile's framebuffer.
	topos[0].Status.MediatedDevices[0].Allocatable = true
	topos[0].Status.MediatedDevices[0].Health = model.DeviceHealthy
	if ex := ExplainGPUPending("vgpu", []model.MachineDevice{{Class: "gpu", Profile: "nvidia-558"}}, topos, nil); ex.Pending {
		t.Fatalf("allowed parent with 2 free must fit: %+v", ex)
	}
	ex = ExplainGPUPending("big", []model.MachineDevice{{Class: "gpu", Profile: "nvidia-558", MinMemory: "40Gi"}}, topos, nil)
	if !ex.Pending || ex.Nodes[2].Excluded["profile framebuffer below minMemory"] != 1 {
		t.Fatalf("ex = %+v", ex)
	}

	// Wrong vendor, no GPU request, no topology.
	ex = ExplainGPUPending("amd", []model.MachineDevice{{Class: "gpu", Vendor: "amd"}}, topos, nil)
	if !ex.Pending || !strings.Contains(strings.Join(ex.Hints, "|"), "vendor mismatch") {
		t.Fatalf("ex = %+v", ex)
	}
	if ex := ExplainGPUPending("nic", []model.MachineDevice{{Class: "nic"}}, topos, nil); ex.Pending || !strings.Contains(ex.Summary, "explain_pending") {
		t.Fatalf("ex = %+v", ex)
	}
	if ex := ExplainGPUPending("x", []model.MachineDevice{{Class: "gpu"}}, nil, nil); !ex.Pending {
		t.Fatalf("ex = %+v", ex)
	}
}

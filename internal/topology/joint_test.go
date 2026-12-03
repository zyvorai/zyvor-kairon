// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package topology

import (
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

// gpuNodeOf is a two-NUMA node with the given whole devices.
func gpuNodeOf(devs ...model.TopologyDevice) model.NodeTopology {
	nt := twoSocket()
	nt.Status.Devices = devs
	return nt
}

func dev(bdf, class string, numa int, root string, vramGiB int) model.TopologyDevice {
	return model.TopologyDevice{BDF: bdf, Class: class, Vendor: "10de", Device: "2330", NUMANode: intp(numa), PCIeRoot: root, VRAMGiB: vramGiB, Allocatable: true}
}

// Every one of these has a valid assignment that filling spec.devices one at
// a time, lowest address first, misses.
func TestAllocateSearchesAJointAssignment(t *testing.T) {
	anyGPU := model.MachineDevice{Name: "any", Class: "gpu"}
	large := model.MachineDevice{Name: "large", Class: "gpu", MinMemory: "80Gi"}
	rooted := []string{model.AlignSamePCIeRoot}
	numa := []string{model.AlignSameNUMA}
	cases := []struct {
		name   string
		nt     model.NodeTopology
		policy string
		devs   []model.MachineDevice
	}{
		{
			name: "an unconstrained request must leave the large GPU",
			nt:   gpuNodeOf(dev("0000:01:00.0", "gpu", 0, "r0", 80), dev("0000:02:00.0", "gpu", 0, "r0", 24)),
			devs: []model.MachineDevice{anyGPU, large},
		},
		{
			name: "the first usable PCIe root starves a later request",
			nt: gpuNodeOf(dev("0000:01:00.0", "gpu", 0, "r0", 80),
				dev("0000:02:00.0", "gpu", 0, "r1", 24), dev("0000:03:00.0", "nic", 0, "r0", 0), dev("0000:04:00.0", "nic", 0, "r1", 0)),
			devs: []model.MachineDevice{
				{Name: "gpu", Class: "gpu", Alignment: rooted}, {Name: "nic", Class: "nic", Alignment: rooted}, large,
			},
		},
		{
			name: "sameNuma must not take the lowest NUMA node",
			nt: gpuNodeOf(dev("0000:01:00.0", "gpu", 0, "r0", 80), dev("0000:02:00.0", "gpu", 0, "r0", 80),
				dev("0000:03:00.0", "gpu", 1, "r1", 24), dev("0000:04:00.0", "gpu", 1, "r1", 24)),
			devs: []model.MachineDevice{
				{Name: "pair", Class: "gpu", Count: 2, Alignment: numa},
				{Name: "large", Class: "gpu", Count: 2, MinMemory: "80Gi", Alignment: numa},
			},
		},
		{
			name: "vGPU instances must leave the parent only one profile fits",
			nt:   vgpuNode(),
			devs: []model.MachineDevice{vgpu("small", "mbochs-small", 1), vgpu("big", "nvidia-560", 1), vgpu("other", "nvidia-558", 1)},
		},
	}
	// The vGPU case: two PCI parents, "small" is offered by both and the
	// first one must stay whole.
	two := vgpuNode()
	two.Status.MediatedDevices = []model.TopologyMediatedParent{
		{Parent: "0000:01:00.0", Class: "gpu", Allocatable: true, Types: []model.TopologyMediatedType{
			{ID: "half", Available: 2, FramebufferMiB: 20480}, {ID: "full", Available: 1, FramebufferMiB: 40960},
		}},
		{Parent: "0000:02:00.0", Class: "gpu", Allocatable: true, Types: []model.TopologyMediatedType{
			{ID: "half", Available: 2, FramebufferMiB: 20480},
		}},
	}
	cases[3].nt = two
	cases[3].devs = []model.MachineDevice{vgpu("half", "half", 1), vgpu("full", "full", 1)}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy := tc.policy
			if policy == "" {
				policy = model.TopologyPolicyNone
			}
			_, _, reason := allocate(t, tc.nt, "0-15", nil, machine("a", "2", "2Gi", policy, tc.devs...))
			if reason != "" {
				t.Fatalf("left Pending although an assignment exists: %s", reason)
			}
		})
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package topology

import (
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

// migGPU is an idle 80GiB, 7-slice MIG GPU as a driver reports it.
func migGPU() model.NodeTopology {
	nt := twoSocket()
	nt.Status.MediatedDevices = []model.TopologyMediatedParent{{
		Parent: "0000:3b:00.0", Class: "gpu", Vendor: "10de", NUMANode: intp(0), VRAMMiB: 81920, Allocatable: true,
		Types: []model.TopologyMediatedType{
			migType("1g.10gb", 1, 10, 7), migType("2g.20gb", 2, 20, 3),
			migType("3g.40gb", 3, 40, 2), migType("7g.80gb", 7, 80, 1),
		},
	}}
	return nt
}

func migType(id string, slices, gib, available int) model.TopologyMediatedType {
	return model.TopologyMediatedType{ID: id, Available: available, FramebufferMiB: int64(gib) * 1024, MIGSlices: slices, MIGMemoryGiB: gib}
}

// pendingMIG is a Machine holding n instances the node has not created.
func pendingMIG(name, profile string, gib, n int) model.Machine {
	devs := make([]model.AllocatedDevice, 0, n)
	for i := range n {
		devs = append(devs, model.AllocatedDevice{
			Name: "gpu", BDF: "0000:3b:00.0", Parent: "0000:3b:00.0", Profile: profile,
			UUID: MediatedUUID("uid-"+name, "gpu", i), FramebufferMiB: int64(gib) * 1024,
		})
	}
	return placed(plain(name), devs...)
}

func TestPendingMIGInstancesLeaveTheRestOfTheGPU(t *testing.T) {
	others := []model.Machine{pendingMIG("big", "3g.40gb", 40, 1)}
	// 40GiB and four compute slices are left.
	for _, d := range []model.MachineDevice{vgpu("gpu", "2g.20gb", 2), vgpu("gpu", "1g.10gb", 4), vgpu("gpu", "3g.40gb", 1)} {
		if _, _, reason := allocate(t, migGPU(), "0-15", others, plain("a", d)); reason != "" {
			t.Errorf("%d x %s next to a pending 3g.40gb: %s", d.Count, d.Profile, reason)
		}
	}
	// In one Machine too.
	if _, _, reason := allocate(t, migGPU(), "0-15", nil, plain("a", vgpu("big", "3g.40gb", 1), vgpu("small", "2g.20gb", 2))); reason != "" {
		t.Errorf("3g.40gb and two 2g.20gb in one Machine: %s", reason)
	}
}

// Where what the node reports does not prove more room, MIG accounting stays
// on the side of Pending.
func TestMIGAccountingStaysConservative(t *testing.T) {
	// Without a framebuffer size, only slices and memory from the names
	// stop a pending profile from being forgotten.
	bare := migGPU().Status.MediatedDevices[0].Types
	for i := range bare {
		bare[i].FramebufferMiB = 0
	}
	cases := []struct {
		name    string
		types   []model.TopologyMediatedType
		pending []model.Machine
		ask     model.MachineDevice
		free    int
	}{
		{
			name: "a pending profile counts without framebuffer sizes", types: bare,
			pending: []model.Machine{pendingMIG("x", "7g.80gb", 0, 1)}, ask: vgpu("g", "1g.10gb", 1), free: 0,
		},
		{
			name:  "an idle GPU offers what the driver says",
			types: migGPU().Status.MediatedDevices[0].Types, ask: vgpu("g", "2g.20gb", 4), free: 3,
		},
		{
			name:  "pending instances take compute slices",
			types: migGPU().Status.MediatedDevices[0].Types, pending: []model.Machine{pendingMIG("x", "2g.20gb", 20, 3)},
			ask: vgpu("g", "1g.10gb", 2), free: 1,
		},
		{
			name:  "pending instances count against their profile's limit",
			types: migGPU().Status.MediatedDevices[0].Types, pending: []model.Machine{pendingMIG("x", "3g.40gb", 40, 2)},
			ask: vgpu("g", "1g.10gb", 1), free: 0,
		},
		{
			// Like an SR-IOV virtual function: any profile, one instance.
			name:    "a parent that may hold one instance holds one",
			types:   []model.TopologyMediatedType{migType("1g.10gb", 1, 10, 1), migType("3g.40gb", 3, 40, 1), migType("7g.80gb", 7, 80, 1)},
			pending: []model.Machine{pendingMIG("x", "3g.40gb", 40, 1)},
			ask:     vgpu("g", "1g.10gb", 1), free: 0,
		},
		{
			name:    "a pending profile of unknown size falls back to the framebuffer pool",
			types:   migGPU().Status.MediatedDevices[0].Types,
			pending: []model.Machine{pendingMIG("x", "gone", 40, 1)},
			ask:     vgpu("g", "2g.20gb", 2), free: 1,
		},
		{
			// 14 one-slice instances cannot each have a slice of a 7-slice
			// GPU, so that count proves nothing about free slices.
			name: "time-sliced MIG profiles do not widen the pool",
			types: []model.TopologyMediatedType{
				{ID: "half", Available: 14, FramebufferMiB: 5120, MIGSlices: 1, MIGMemoryGiB: 5},
				migType("2g.20gb", 2, 20, 3),
			},
			pending: []model.Machine{pendingMIG("x", "2g.20gb", 20, 2)},
			ask:     vgpu("g", "2g.20gb", 2), free: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nt := migGPU()
			nt.Status.MediatedDevices[0].Types = tc.types
			g := BuildGraph(nt, node("0-15"), tc.pending, model.Machine{})
			p := g.Mediated[0]
			typ, ok := mediatedType(p, tc.ask)
			if !ok {
				t.Fatal("no such profile")
			}
			if got := p.Free(typ, nil); got != tc.free {
				t.Fatalf("free %d, want %d", got, tc.free)
			}
		})
	}
}

func TestDeviceCapacityCountsPendingMIGBySlices(t *testing.T) {
	g := BuildGraph(migGPU(), node("0-15"), []model.Machine{pendingMIG("big", "3g.40gb", 40, 1)}, model.Machine{})
	got, reason := DeviceCapacity(g, []model.MachineDevice{vgpu("g", "2g.20gb", 1)}, 16)
	if got != 2 {
		t.Fatalf("fits %d (%s), want 2", got, reason)
	}
}

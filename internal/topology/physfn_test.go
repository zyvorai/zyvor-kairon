// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package topology

import (
	"fmt"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

const vfPF = "0000:3b:00.0"

func vf(i int) string { return fmt.Sprintf("0000:3b:00.%d", 4+i) }

// sriovGPU is twoSocket where the GPU at vfPF exposes n virtual functions,
// each a vGPU parent that holds one instance, as FluxVM would report an
// SR-IOV vGPU. types is what every virtual function offers.
func sriovGPU(n, vramGiB int, types ...model.TopologyMediatedType) model.NodeTopology {
	nt := twoSocket()
	nt.Status.Devices[0].VRAMGiB = vramGiB
	nt.Status.Devices[0].TotalVFs = n
	for i := range n {
		nt.Status.Devices = append(nt.Status.Devices, model.TopologyDevice{
			BDF: vf(i), Class: "gpu", Vendor: "10de", Device: "2330", NUMANode: intp(0),
			PCIeRoot: "pci0000:3a/0000:3a:00.0", PhysFn: vfPF, Allocatable: true,
		})
		nt.Status.MediatedDevices = append(nt.Status.MediatedDevices, model.TopologyMediatedParent{
			Parent: vf(i), Class: "gpu", Vendor: "10de", Device: "2330", NUMANode: intp(0),
			PCIeRoot: "pci0000:3a/0000:3a:00.0", Allocatable: true,
			Types: append([]model.TopologyMediatedType(nil), types...),
		})
	}
	return nt
}

func fbType(id string, gib, available int) model.TopologyMediatedType {
	return model.TopologyMediatedType{ID: id, Available: available, FramebufferMiB: int64(gib) * 1024}
}

// timeSliced is an idle 40GiB GPU's profiles as each VF reports them.
func timeSliced() []model.TopologyMediatedType {
	return []model.TopologyMediatedType{fbType("4q", 4, 1), fbType("20q", 20, 1), fbType("40q", 40, 1)}
}

func vfMIG() []model.TopologyMediatedType {
	return []model.TopologyMediatedType{migType("1g", 1, 10, 1), migType("3g", 3, 40, 1), migType("7g", 7, 80, 1)}
}

// holding is a Machine allocated one instance of t on parent.
func holding(name, parent string, t model.TopologyMediatedType) model.Machine {
	return placed(plain(name), model.AllocatedDevice{
		Name: "gpu", BDF: parent, Parent: parent, Profile: t.ID,
		UUID: MediatedUUID("uid-"+name, "gpu", 0), FramebufferMiB: t.FramebufferMiB,
	})
}

func holdingWhole(name, bdf string) model.Machine {
	return placed(plain(name), model.AllocatedDevice{Name: "d", BDF: bdf})
}

func TestPendingVGPUOnOneVFReducesItsSiblings(t *testing.T) {
	cases := []struct {
		name  string
		types []model.TopologyMediatedType
		held  model.TopologyMediatedType
		ask   model.MachineDevice
		fits  bool
	}{
		{"whole framebuffer pending", timeSliced(), fbType("40q", 40, 1), vgpu("g", "4q", 1), false},
		{"half pending, half asked", timeSliced(), fbType("20q", 20, 1), vgpu("g", "20q", 1), true},
		{"half pending, whole asked", timeSliced(), fbType("20q", 20, 1), vgpu("g", "40q", 1), false},
		{"half pending, more than the rest asked", timeSliced(), fbType("20q", 20, 1), vgpu("g", "4q", 6), false},
		{"half pending, the rest asked", timeSliced(), fbType("20q", 20, 1), vgpu("g", "4q", 5), true},
		{"MIG: whole GPU pending", vfMIG(), migType("7g", 7, 80, 1), vgpu("g", "1g", 1), false},
		// Every VF says "one 1g": that proves one 1g is free, not two.
		{"MIG: same profile pending", vfMIG(), migType("1g", 1, 10, 1), vgpu("g", "1g", 1), false},
		{"count only: anything pending", []model.TopologyMediatedType{{ID: "a", Available: 1}, {ID: "b", Available: 1}},
			model.TopologyMediatedType{ID: "a"}, vgpu("g", "b", 1), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nt := sriovGPU(8, 40, tc.types...)
			others := []model.Machine{holding("held", vf(0), tc.held)}
			a, _, reason := allocate(t, nt, "0-15", others, plain("a", tc.ask))
			if (reason == "") != tc.fits {
				t.Fatalf("fits = %t, want %t (reason %q, devices %+v)", reason == "", tc.fits, reason, a.Devices)
			}
		})
	}
}

func TestOneMachineCannotOversubscribeVFSiblings(t *testing.T) {
	nt := sriovGPU(8, 40, timeSliced()...)
	for _, tc := range []struct {
		devs []model.MachineDevice
		fits bool
	}{
		{[]model.MachineDevice{vgpu("g", "4q", 8)}, true},
		{[]model.MachineDevice{vgpu("g", "20q", 2)}, true},
		{[]model.MachineDevice{vgpu("g", "40q", 2)}, false},
		{[]model.MachineDevice{vgpu("g", "20q", 1), vgpu("h", "4q", 5)}, true},
		{[]model.MachineDevice{vgpu("g", "20q", 1), vgpu("h", "4q", 6)}, false},
		// Needs the joint search as well: the first request alone would
		// take the VF that holds nothing else.
		{[]model.MachineDevice{vgpu("g", "4q", 1), vgpu("h", "40q", 1)}, false},
	} {
		a, _, reason := allocate(t, nt, "0-15", nil, plain("a", tc.devs...))
		if (reason == "") != tc.fits {
			t.Errorf("%+v: fits = %t, want %t (reason %q, devices %+v)", tc.devs, reason == "", tc.fits, reason, a.Devices)
		}
		seen := map[string]bool{}
		for _, d := range a.Devices {
			if seen[d.Parent] {
				t.Errorf("%+v: two instances on one VF %s", tc.devs, d.Parent)
			}
			seen[d.Parent] = true
		}
	}
}

// Two GPUs do not share anything.
func TestVFGroupsAreIndependent(t *testing.T) {
	nt := sriovGPU(2, 40, timeSliced()...)
	nt.Status.Devices[2].VRAMGiB = 40 // the second GPU, at 86:00.0
	other := sriovGPU(2, 40, timeSliced()...)
	for i, p := range other.Status.MediatedDevices {
		p.Parent = fmt.Sprintf("0000:86:00.%d", 4+i)
		nt.Status.MediatedDevices = append(nt.Status.MediatedDevices, p)
		d := other.Status.Devices[len(twoSocket().Status.Devices)+i]
		d.BDF, d.PhysFn = p.Parent, "0000:86:00.0"
		nt.Status.Devices = append(nt.Status.Devices, d)
	}
	others := []model.Machine{holding("held", vf(0), fbType("40q", 40, 1))}
	a, _, reason := allocate(t, nt, "0-15", others, plain("a", vgpu("g", "40q", 1)))
	if reason != "" || !strings.HasPrefix(a.Devices[0].Parent, "0000:86:") {
		t.Fatalf("%q %+v", reason, a.Devices)
	}
	if a, _, reason := allocate(t, nt, "0-15", others, plain("a", vgpu("g", "40q", 2))); reason == "" {
		t.Fatal("two whole GPUs' worth fit on one free GPU", a.Devices)
	}
}

// Pending instances count against the physical GPU even on a virtual
// function Kairon may no longer use.
func TestPendingOnAnUnusableSiblingStillCounts(t *testing.T) {
	held := []model.Machine{holding("held", vf(0), fbType("40q", 40, 1))}
	for name, spoil := range map[string]func(*model.TopologyMediatedParent){
		"unhealthy":             func(p *model.TopologyMediatedParent) { p.Health = model.DeviceUnhealthy },
		"not in --mdev-parents": func(p *model.TopologyMediatedParent) { p.Allocatable = false },
	} {
		nt := sriovGPU(4, 40, timeSliced()...)
		spoil(&nt.Status.MediatedDevices[0])
		if a, _, reason := allocate(t, nt, "0-15", held, plain("a", vgpu("g", "4q", 1))); reason == "" {
			t.Errorf("%s: allocated %+v", name, a.Devices)
		}
	}
	// Not even listed as a vGPU parent any more.
	nt := sriovGPU(4, 40, timeSliced()...)
	nt.Status.MediatedDevices = nt.Status.MediatedDevices[1:]
	if a, _, reason := allocate(t, nt, "0-15", held, plain("a", vgpu("g", "4q", 1))); reason == "" {
		t.Errorf("unlisted: allocated %+v", a.Devices)
	}
}

// After the node has created instances, the driver's counts may prove less
// than is free. The physical GPU's VRAM minus the instances Machines hold
// is then another proof, but only when every instance is one of those.
func TestCreatedVFInstancesAndTheGPUsMemory(t *testing.T) {
	small := fbType("4q", 4, 1)
	build := func(vramGiB int) model.NodeTopology {
		// One 4q exists: like a driver in equal-size mode, only 4q is left.
		nt := sriovGPU(8, vramGiB, small, fbType("20q", 20, 0), fbType("40q", 40, 0))
		nt.Status.MediatedDevices[0].Types = []model.TopologyMediatedType{fbType("4q", 4, 0)}
		nt.Status.MediatedDevices[0].Instances = []string{MediatedUUID("uid-running", "gpu", 0)}
		return nt
	}
	machines := []model.Machine{holding("running", vf(0), small), holding("stopped", vf(1), small)}
	if _, _, reason := allocate(t, build(40), "0-15", machines, plain("a", vgpu("g", "4q", 7))); reason == "" {
		t.Error("seven more than the two held do not fit: only six VFs are idle")
	}
	if _, _, reason := allocate(t, build(40), "0-15", machines, plain("a", vgpu("g", "4q", 6))); reason != "" {
		t.Errorf("a stopped Machine froze the GPU: %s", reason)
	}
	if _, _, reason := allocate(t, build(16), "0-15", machines, plain("a", vgpu("g", "4q", 3))); reason == "" {
		t.Error("16GiB holds four 4q, two are held")
	}
	for name, tc := range map[string]struct {
		nt       model.NodeTopology
		machines []model.Machine
	}{
		"no VRAM reported":             {build(0), machines},
		"an instance no Machine holds": {build(40), machines[1:]},
	} {
		// Only the count proves anything: one 4q, spoken for.
		if a, _, reason := allocate(t, tc.nt, "0-15", tc.machines, plain("a", vgpu("g", "4q", 1))); reason == "" {
			t.Errorf("%s: allocated %+v", name, a.Devices)
		}
	}
}

func TestVFDeviceCapacity(t *testing.T) {
	nt := sriovGPU(8, 40, timeSliced()...)
	for _, tc := range []struct {
		profile     string
		count, want int
	}{{"40q", 1, 1}, {"20q", 1, 2}, {"4q", 1, 8}, {"4q", 3, 2}} {
		g := BuildGraph(nt, node("0-15"), nil, model.Machine{})
		reqs := []model.MachineDevice{vgpu("g", tc.profile, tc.count)}
		got, reason := DeviceCapacity(g, reqs, 16)
		again, _ := DeviceCapacity(g, reqs, 16)
		if got != tc.want || again != got {
			t.Errorf("%d x %s: capacity %d then %d, want %d (%s)", tc.count, tc.profile, got, again, tc.want, reason)
		}
	}
}

// The physical function runs the vendor's host driver: it never goes to a
// guest whole while its virtual functions are vGPU parents.
func TestPFOfVGPUParentsIsNotPassedThrough(t *testing.T) {
	whole := model.MachineDevice{Name: "g", Class: "gpu", Alignment: []string{model.AlignSameNUMA}, Count: 1}
	nt := sriovGPU(2, 40, timeSliced()...)
	a, _, reason := allocate(t, nt, "0-15", nil, plain("a", whole))
	if reason != "" || a.Devices[0].BDF != "0000:86:00.0" {
		t.Fatalf("%q %+v", reason, a.Devices)
	}
	whole.Count = 1
	if a, _, reason := allocate(t, nt, "0-15", []model.Machine{holdingWhole("x", "0000:86:00.0")}, plain("a", whole)); reason == "" {
		t.Fatalf("the PF went to a guest: %+v", a.Devices)
	}
}

// A physical function held whole takes its virtual functions with it, and a
// held virtual function keeps the physical function from going whole.
func TestWholePassthroughExcludesTheOtherFunctions(t *testing.T) {
	const pf, vf1, vf2 = "0000:af:00.0", "0000:af:00.2", "0000:af:00.3"
	vfs := model.MachineDevice{Name: "v", Class: "nic", VirtualFunction: true}
	whole := model.MachineDevice{Name: "n", Class: "nic", Count: 2} // the other whole NIC and the PF
	fluxHolds := func(bdf string) model.NodeTopology {
		nt := twoSocket()
		for i := range nt.Status.Devices {
			if nt.Status.Devices[i].BDF == bdf {
				nt.Status.Devices[i].Allocated = true
			}
		}
		return nt
	}
	unhealthyPF := twoSocket()
	unhealthyPF.Status.Devices[3].Health = model.DeviceUnhealthy
	for _, tc := range []struct {
		name   string
		nt     model.NodeTopology
		others []model.Machine
		ask    model.MachineDevice
		fits   bool
	}{
		{"idle: PF", twoSocket(), nil, whole, true},
		{"idle: VF", twoSocket(), nil, vfs, true},
		{"VF held by a Machine", twoSocket(), []model.Machine{holdingWhole("x", vf1)}, whole, false},
		{"VF held by a VM", fluxHolds(vf2), nil, whole, false},
		{"PF held by a Machine", twoSocket(), []model.Machine{holdingWhole("x", pf)}, vfs, false},
		{"PF held by a VM", fluxHolds(pf), nil, vfs, false},
		{"PF unhealthy", unhealthyPF, nil, vfs, false},
	} {
		a, _, reason := allocate(t, tc.nt, "0-15", tc.others, plain("a", tc.ask))
		if (reason == "") != tc.fits {
			t.Errorf("%s: fits = %t, want %t (%q %+v)", tc.name, reason == "", tc.fits, reason, a.Devices)
		}
	}
}

func TestOneMachineCannotTakeAPFAndItsVF(t *testing.T) {
	nt := twoSocket()
	// Only the PF with VFs is a whole NIC.
	nt.Status.Devices[1].Allocatable = false
	vfs := model.MachineDevice{Name: "v", Class: "nic", VirtualFunction: true}
	whole := model.MachineDevice{Name: "n", Class: "nic"}
	for _, devs := range [][]model.MachineDevice{{vfs, whole}, {whole, vfs}} {
		if a, _, reason := allocate(t, nt, "0-15", nil, plain("a", devs...)); reason == "" {
			t.Errorf("PF and its own VF: %+v", a.Devices)
		}
	}
	// With a second adapter's VF, the pair is its VF and the first PF, or
	// the other way round, whichever order the requests come in.
	nt.Status.Devices = append(nt.Status.Devices, model.TopologyDevice{
		BDF: "0000:d0:00.2", Class: "nic", Vendor: "15b3", PCIeRoot: "pci0000:d0", PhysFn: "0000:d0:00.0", Allocatable: true,
	})
	for _, devs := range [][]model.MachineDevice{{vfs, whole}, {whole, vfs}} {
		a, _, reason := allocate(t, nt, "0-15", nil, plain("a", devs...))
		if reason != "" {
			t.Errorf("%+v: %s", devs, reason)
			continue
		}
		for _, d := range a.Devices {
			if d.Name == "v" && d.BDF != "0000:d0:00.2" {
				t.Errorf("%+v: %+v", devs, a.Devices)
			}
		}
	}
	// Capacity: the PF once, or its two VFs, never both.
	nt = twoSocket()
	nt.Status.Devices[1].Allocatable = false
	g := BuildGraph(nt, node("0-15"), nil, model.Machine{})
	if got, _ := DeviceCapacity(g, []model.MachineDevice{whole}, 16); got != 1 {
		t.Errorf("whole NIC capacity %d", got)
	}
	if got, _ := DeviceCapacity(g, []model.MachineDevice{vfs}, 16); got != 2 {
		t.Errorf("VF capacity %d", got)
	}
	nt.Status.Devices = append(nt.Status.Devices[:4:4], nt.Status.Devices[4])
	g = BuildGraph(nt, node("0-15"), nil, model.Machine{})
	if got, _ := DeviceCapacity(g, []model.MachineDevice{whole, vfs}, 16); got != 0 {
		t.Errorf("PF and VF capacity %d", got)
	}
}

// Without physfn there is nothing to group by: parents count one by one, as
// before.
func TestParentsWithoutPhysFnAreNotGrouped(t *testing.T) {
	nt := sriovGPU(2, 40, timeSliced()...)
	for i := range nt.Status.Devices {
		nt.Status.Devices[i].PhysFn = ""
	}
	others := []model.Machine{holding("held", vf(0), fbType("40q", 40, 1))}
	if _, _, reason := allocate(t, nt, "0-15", others, plain("a", vgpu("g", "40q", 1))); reason != "" {
		t.Fatal(reason)
	}
}

func TestVRAMUsageCountsAPhysicalGPUOnce(t *testing.T) {
	nt := sriovGPU(8, 40, timeSliced()...)
	machines := []model.Machine{holding("held", vf(0), fbType("4q", 4, 1))}
	// The other GPU on twoSocket has 80GiB.
	if v := VRAMUsage(nt, "n1", machines); v.TotalMiB != (40+80)*1024 || v.AllocatedMiB != 4096 {
		t.Fatalf("%+v", v)
	}
	// Without the physical function's VRAM, the largest pool any VF
	// proves, once.
	nt = sriovGPU(8, 0, timeSliced()...)
	if v := VRAMUsage(nt, "n1", nil); v.TotalMiB != (40+80)*1024 {
		t.Fatalf("%+v", v)
	}
}

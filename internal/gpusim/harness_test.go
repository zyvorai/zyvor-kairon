// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// SIMULATED GPU harness. See doc.go.
package gpusim

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/scheduler"
)

type gpuShape struct {
	Vendor    string `json:"vendor"`
	Device    string `json:"device"`
	MemoryGiB int    `json:"memoryGiB"`
}

type migProfile struct {
	Name      string `json:"name"`
	Slices    int    `json:"slices"`
	MemoryGiB int    `json:"memoryGiB"`
	MaxPerGPU int    `json:"maxPerGPU"`
}

type migShape struct {
	Slices   int          `json:"slices"`
	Profiles []migProfile `json:"profiles"`
}

type catalog struct {
	GPUs map[string]gpuShape `json:"gpus"`
	MIG  map[string]migShape `json:"mig"`
	// VGPU are time-sliced vGPU shapes: no compute slices.
	VGPU map[string]migShape `json:"vgpu"`
}

// vgpu is what GPU model offers as a vGPU parent.
func (c catalog) vgpu(model string) (migShape, bool) {
	if s, ok := c.MIG[model]; ok {
		return s, true
	}
	s, ok := c.VGPU[model]
	return s, ok
}

type simGPU struct {
	ID      string `json:"id"`
	Profile string `json:"profile"`
	NUMA    int    `json:"numa"`
	Root    string `json:"root"`
	Health  string `json:"health,omitempty"`
	// MIG makes the GPU a vGPU parent offering the catalog's profiles for
	// its model (MIG-backed or time-sliced) instead of a whole device.
	MIG bool `json:"mig,omitempty"`
	// VFs, on such a GPU, makes it SR-IOV: the vGPU parents are that many
	// virtual functions, each holding at most one instance and reporting
	// only whether it could create one.
	VFs int `json:"vfs,omitempty"`
}

type simNIC struct {
	ID   string `json:"id"`
	NUMA int    `json:"numa"`
	Root string `json:"root"`
}

type simNode struct {
	Name string   `json:"name"`
	GPUs []simGPU `json:"gpus"`
	NICs []simNIC `json:"nics,omitempty"`
}

type simJob struct {
	Name     string `json:"name"`
	At       int    `json:"at"`
	For      int    `json:"for,omitempty"`
	Count    int    `json:"count"`
	Profile  string `json:"profile"`
	MIG      string `json:"mig,omitempty"`
	SameNUMA bool   `json:"sameNuma,omitempty"`
	SameRoot bool   `json:"sameRoot,omitempty"`
	NIC      bool   `json:"nic,omitempty"`
	Policy   string `json:"policy,omitempty"`
	// Materialize has the simulated node create the vGPU instances right
	// after scheduling, so the driver's counts include them. Otherwise they
	// stay pending, as for a Machine the node has not started yet.
	Materialize bool `json:"materialize,omitempty"`
	Want        int  `json:"want"`
}

type scenario struct {
	Name  string    `json:"name"`
	Nodes []simNode `json:"nodes"`
	Jobs  []simJob  `json:"jobs"`
}

type placement struct {
	Start   int      `json:"start"`
	Node    string   `json:"node,omitempty"`
	Devices []string `json:"devices,omitempty"`
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func loadCatalog(t *testing.T) catalog {
	t.Helper()
	var c catalog
	readJSON(t, "testdata/profiles.json", &c)
	return c
}

// cluster is a scenario's simulated hardware and the Machines on it.
type cluster struct {
	cat      catalog
	nodes    []simNode
	k8s      []model.Node
	topo     map[string]model.NodeTopology
	machines []model.Machine
}

func bdf(i int) string { return fmt.Sprintf("0000:%02x:00.0", i+1) }

// vfBDF is virtual function k of GPU i.
func vfBDF(i, k int) string { return fmt.Sprintf("0000:%02x:%02x.%d", i+1, 1+k/8, k%8) }

// gpuAt is the index of node n's GPU at addr, a physical or virtual
// function, or -1.
func gpuAt(n simNode, addr string) int {
	for i, g := range n.GPUs {
		if bdf(i) == addr {
			return i
		}
		for k := range g.VFs {
			if vfBDF(i, k) == addr {
				return i
			}
		}
	}
	return -1
}

func rootName(r string) string {
	if r == "" {
		return ""
	}
	return "pci0000:" + r
}

func newCluster(cat catalog, nodes []simNode) *cluster {
	c := &cluster{cat: cat, nodes: nodes, topo: map[string]model.NodeTopology{}}
	for _, n := range nodes {
		var k model.Node
		k.Metadata.Name = n.Name
		k.Metadata.Labels = map[string]string{model.CapableLabel: "true", model.PinnableCPUsLabel: "0-127"}
		k.Status.Conditions = []model.NodeCondition{{Type: "Ready", Status: "True"}}
		c.k8s = append(c.k8s, k)

		nt := model.NodeTopology{Metadata: model.ObjectMeta{Name: n.Name}}
		nt.Status.NUMABinding = true
		nt.Status.NUMANodes = []model.TopologyNUMANode{
			{ID: 0, CPUs: "0-63", MemoryMiB: 1 << 20},
			{ID: 1, CPUs: "64-127", MemoryMiB: 1 << 20},
		}
		for i, g := range n.GPUs {
			shape := cat.GPUs[g.Profile]
			numa := g.NUMA
			nt.Status.Devices = append(nt.Status.Devices, model.TopologyDevice{
				BDF: bdf(i), Class: model.DeviceClassGPU, Vendor: shape.Vendor, Device: shape.Device,
				NUMANode: &numa, PCIeRoot: rootName(g.Root), VRAMGiB: shape.MemoryGiB, Allocatable: true, Health: g.Health,
			})
			if !g.MIG {
				continue
			}
			p := model.TopologyMediatedParent{
				Parent: bdf(i), Class: model.DeviceClassGPU, Vendor: shape.Vendor, Device: shape.Device,
				NUMANode: &numa, PCIeRoot: rootName(g.Root), VRAMMiB: int64(shape.MemoryGiB) * 1024,
				Allocatable: true, Health: g.Health,
			}
			vgpu, _ := cat.vgpu(g.Profile)
			for _, m := range vgpu.Profiles {
				mt := model.TopologyMediatedType{
					ID: "sim-" + m.Name, Name: m.Name, Available: m.MaxPerGPU, FramebufferMiB: int64(m.MemoryGiB) * 1024,
				}
				if m.Slices > 0 {
					mt.MIGSlices, mt.MIGMemoryGiB = m.Slices, m.MemoryGiB
				}
				if g.VFs > 0 {
					mt.Available = 1
				}
				p.Types = append(p.Types, mt)
			}
			if g.VFs == 0 {
				nt.Status.MediatedDevices = append(nt.Status.MediatedDevices, p)
				continue
			}
			// As FluxVM reports SR-IOV: the physical function is a PCI
			// device that creates nothing; its VFs are the vGPU parents.
			nt.Status.Devices[len(nt.Status.Devices)-1].TotalVFs = g.VFs
			for k := range g.VFs {
				nt.Status.Devices = append(nt.Status.Devices, model.TopologyDevice{
					BDF: vfBDF(i, k), PhysFn: bdf(i), Class: model.DeviceClassGPU, Vendor: shape.Vendor, Device: shape.Device,
					NUMANode: &numa, PCIeRoot: rootName(g.Root), Allocatable: true,
				})
				vf := p
				vf.Parent, vf.VRAMMiB, vf.Types = vfBDF(i, k), 0, slices.Clone(p.Types)
				nt.Status.MediatedDevices = append(nt.Status.MediatedDevices, vf)
			}
		}
		for i, nic := range n.NICs {
			numa := nic.NUMA
			nt.Status.Devices = append(nt.Status.Devices, model.TopologyDevice{
				BDF: fmt.Sprintf("0000:%02x:00.0", 0x80+i), Class: model.DeviceClassNIC, Vendor: "15b3", Device: "101d",
				NUMANode: &numa, PCIeRoot: rootName(nic.Root), Allocatable: true,
			})
		}
		c.topo[n.Name] = nt
	}
	return c
}

// request is the job's accelerator profile, expanded into spec.devices by
// the same code kairon-controller uses.
func (c *cluster) request(j simJob) model.MachineAcceleratorProfileSpec {
	shape := c.cat.GPUs[j.Profile]
	s := model.MachineAcceleratorProfileSpec{Vendor: shape.Vendor, Model: shape.Device, Count: j.Count, Profile: j.MIG}
	if j.SameNUMA || j.SameRoot {
		s.Topology = &model.AcceleratorTopology{SameNUMA: j.SameNUMA, P2PRequired: j.SameRoot}
	}
	if j.NIC {
		s.NIC = &model.AcceleratorNIC{Vendor: "mellanox"}
	}
	return s
}

func (c *cluster) machine(j simJob) model.Machine {
	m := model.Machine{
		Metadata: model.ObjectMeta{Name: j.Name, Namespace: "sim", UID: "uid-" + j.Name},
		Spec: model.MachineSpec{
			PowerState: "Running",
			Resources:  model.ResourceSpec{CPU: "2", Memory: "2Gi"},
			Devices:    c.request(j).Devices("acc"),
		},
	}
	if j.Policy != "" {
		m.Spec.Resources.CPUPinning = true
		m.Spec.Topology = &model.TopologySpec{Policy: j.Policy}
	}
	return m
}

// schedule places one job with the calls kairon-controller's scheduling
// loop makes. It reports false when the Machine would stay Pending.
func (c *cluster) schedule(t *testing.T, j simJob) (placement, bool) {
	t.Helper()
	if err := c.request(j).Validate(); err != nil {
		t.Fatalf("job %s: %v", j.Name, err)
	}
	m := c.machine(j)
	topo := scheduler.TopologyInput{Nodes: c.topo}
	s := scheduler.Scheduler{RequireCapableLabel: true}
	name, err := s.ChooseTopology(m, c.k8s, c.machines, scheduler.BuildNodeLoad(c.machines, nil), topo)
	if err != nil {
		return placement{}, false
	}
	i := slices.IndexFunc(c.k8s, func(n model.Node) bool { return n.Metadata.Name == name })
	alloc, _, reason, ok := scheduler.AllocateTopology(m, c.k8s[i], c.machines, topo)
	if !ok || reason != "" {
		t.Fatalf("job %s: node %s was chosen but has no allocation: %s", j.Name, name, reason)
	}
	m.Spec.NodeName = name
	m.Spec.TopologyAllocation = alloc.TopologyAllocation()
	m.Spec.Resources.AllocatedCPUSet = alloc.CPUs
	c.machines = append(c.machines, m)
	if j.Materialize {
		for _, d := range alloc.Devices {
			if d.Mediated() {
				c.setInstance(name, d.Parent, d.UUID, true)
			}
		}
	}
	p := placement{Node: name}
	for _, d := range alloc.Devices {
		id := c.deviceID(name, d)
		if d.Mediated() {
			id += "/" + strings.TrimPrefix(d.Profile, "sim-")
		}
		p.Devices = append(p.Devices, id)
	}
	return p, true
}

func (c *cluster) deviceID(node string, d model.AllocatedDevice) string {
	addr := d.BDF
	if d.Mediated() {
		addr = d.Parent
	}
	for _, n := range c.nodes {
		if n.Name != node {
			continue
		}
		if i := gpuAt(n, addr); i >= 0 {
			return n.GPUs[i].ID
		}
		for i, nic := range n.NICs {
			if fmt.Sprintf("0000:%02x:00.0", 0x80+i) == addr {
				return nic.ID
			}
		}
	}
	return addr
}

func (c *cluster) release(name string) {
	i := slices.IndexFunc(c.machines, func(m model.Machine) bool { return m.Metadata.Name == name })
	m := c.machines[i]
	c.machines = slices.Delete(c.machines, i, i+1)
	for _, d := range m.Spec.TopologyAllocation.Devices {
		if d.Mediated() {
			c.setInstance(m.Spec.NodeName, d.Parent, d.UUID, false)
		}
	}
}

// setInstance creates or removes a vGPU instance and recomputes what the
// simulated driver reports as available. The driver model is free memory,
// free compute slices and the per-profile maximum, shared by the virtual
// functions of an SR-IOV GPU, each of which holds one instance; it ignores
// the placement positions real MIG hardware also enforces.
func (c *cluster) setInstance(node, parent, uuid string, present bool) {
	nt := c.topo[node]
	parents := slices.Clone(nt.Status.MediatedDevices)
	i := slices.IndexFunc(parents, func(p model.TopologyMediatedParent) bool { return p.Parent == parent })
	switch has := slices.Contains(parents[i].Instances, uuid); {
	case present && !has:
		parents[i].Instances = append(slices.Clone(parents[i].Instances), uuid)
	case !present && has:
		parents[i].Instances = slices.DeleteFunc(slices.Clone(parents[i].Instances), func(u string) bool { return u == uuid })
	default:
		return
	}
	n := c.nodes[slices.IndexFunc(c.nodes, func(n simNode) bool { return n.Name == node })]
	k := gpuAt(n, parent)
	g := n.GPUs[k]
	shape, _ := c.cat.vgpu(g.Profile)
	var instances []string
	for _, p := range parents {
		if gpuAt(n, p.Parent) == k {
			instances = append(instances, p.Instances...)
		}
	}
	usedSlices, usedGiB, count := 0, 0, map[string]int{}
	for _, m := range c.machines {
		if m.Spec.NodeName != node {
			continue
		}
		for _, d := range m.Spec.TopologyAllocation.Devices {
			if gpuAt(n, d.Parent) != k || !slices.Contains(instances, d.UUID) {
				continue
			}
			for _, mp := range shape.Profiles {
				if "sim-"+mp.Name == d.Profile {
					usedSlices += mp.Slices
					usedGiB += mp.MemoryGiB
					count[d.Profile]++
				}
			}
		}
	}
	for j := range parents {
		p := &parents[j]
		if gpuAt(n, p.Parent) != k {
			continue
		}
		p.Types = slices.Clone(p.Types)
		for x, mp := range shape.Profiles {
			free := min(mp.MaxPerGPU-count["sim-"+mp.Name], (c.cat.GPUs[g.Profile].MemoryGiB-usedGiB)/mp.MemoryGiB)
			if mp.Slices > 0 {
				free = min(free, (shape.Slices-usedSlices)/mp.Slices)
			}
			if g.VFs > 0 {
				free = min(free, 1-len(p.Instances))
			}
			p.Types[x].Available = max(free, 0)
		}
	}
	nt.Status.MediatedDevices = parents
	c.topo[node] = nt
}

// violations checks every running allocation against the scenario's
// hardware, without using the allocator's own bookkeeping.
func (c *cluster) violations(jobs map[string]simJob) []string {
	var out []string
	bad := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	whole := map[string]string{}
	uuids := map[string]string{}
	cpus := map[string]string{}
	type use struct {
		slices, gib int
		count       map[string]int
	}
	mig := map[string]*use{}
	functions := map[string]string{}
	for _, m := range c.machines {
		j := jobs[m.Metadata.Name]
		var node simNode
		for _, n := range c.nodes {
			if n.Name == m.Spec.NodeName {
				node = n
			}
		}
		for _, cpu := range m.Spec.Resources.AllocatedCPUSet {
			key := fmt.Sprintf("%s cpu %d", node.Name, cpu)
			if other := cpus[key]; other != "" {
				bad("%s held by %s and %s", key, other, j.Name)
			}
			cpus[key] = j.Name
		}
		gpus, nics := 0, 0
		roots, numas := map[string]bool{}, map[int]bool{}
		for _, d := range m.Spec.TopologyAllocation.Devices {
			id := c.deviceID(node.Name, d)
			key := node.Name + "/" + id
			var root string
			var numa int
			if k := slices.IndexFunc(node.NICs, func(n simNIC) bool { return n.ID == id }); k >= 0 {
				nics++
				root, numa = node.NICs[k].Root, node.NICs[k].NUMA
				if other := whole[key]; other != "" {
					bad("%s held by %s and %s", key, other, j.Name)
				}
				whole[key] = j.Name
			} else {
				k := slices.IndexFunc(node.GPUs, func(g simGPU) bool { return g.ID == id })
				if k < 0 {
					bad("%s: no such device %s", j.Name, key)
					continue
				}
				g := node.GPUs[k]
				gpus++
				root, numa = g.Root, g.NUMA
				if g.Health == model.DeviceUnhealthy {
					bad("%s got Unhealthy %s", j.Name, key)
				}
				if g.Profile != j.Profile {
					bad("%s asked for %s, got %s (%s)", j.Name, j.Profile, key, g.Profile)
				}
				if g.MIG != d.Mediated() || d.Mediated() != (j.MIG != "") {
					bad("%s: whole GPU and vGPU parent mixed up on %s", j.Name, key)
				}
				if !d.Mediated() {
					if other := whole[key]; other != "" {
						bad("%s held by %s and %s", key, other, j.Name)
					}
					whole[key] = j.Name
				} else {
					if other := uuids[d.UUID]; other != "" {
						bad("instance %s held by %s and %s", d.UUID, other, j.Name)
					}
					uuids[d.UUID] = j.Name
					if g.VFs > 0 {
						fn := node.Name + "/" + d.Parent
						if other := functions[fn]; other != "" || d.Parent == bdf(k) {
							bad("%s: virtual function %s held by %q and %s", key, d.Parent, other, j.Name)
						}
						functions[fn] = j.Name
					}
					if d.Profile != "sim-"+j.MIG {
						bad("%s asked for %s, got %s", j.Name, j.MIG, d.Profile)
					}
					u := mig[key]
					if u == nil {
						u = &use{count: map[string]int{}}
						mig[key] = u
					}
					shape, _ := c.cat.vgpu(g.Profile)
					for _, mp := range shape.Profiles {
						if "sim-"+mp.Name != d.Profile {
							continue
						}
						u.slices += mp.Slices
						u.gib += mp.MemoryGiB
						u.count[mp.Name]++
						if u.count[mp.Name] > mp.MaxPerGPU {
							bad("%s: %d x %s, at most %d", key, u.count[mp.Name], mp.Name, mp.MaxPerGPU)
						}
					}
					if u.slices > shape.Slices {
						bad("%s: %d MIG compute slices of %d", key, u.slices, shape.Slices)
					}
					if total := c.cat.GPUs[g.Profile].MemoryGiB; u.gib > total {
						bad("%s: %dGiB of %dGiB GPU memory", key, u.gib, total)
					}
				}
			}
			// A device with no reported root shares it with nothing.
			if root == "" {
				root = "unknown:" + id
			}
			roots[root] = true
			numas[numa] = true
		}
		if gpus != j.Count {
			bad("%s asked for %d GPUs or instances, got %d", j.Name, j.Count, gpus)
		}
		if j.NIC && nics != 1 {
			bad("%s asked for a NIC, got %d", j.Name, nics)
		}
		if (j.SameRoot || j.NIC) && len(roots) > 1 {
			bad("%s needs one PCIe root, spans %d", j.Name, len(roots))
		}
		if j.SameNUMA && len(numas) > 1 {
			bad("%s needs one NUMA node, spans %d", j.Name, len(numas))
		}
		if j.Policy == model.TopologyPolicySingleNUMANode {
			for _, cpu := range m.Spec.Resources.AllocatedCPUSet {
				numas[int(cpu/64)] = true
			}
			if len(numas) > 1 {
				bad("%s is single-numa-node, CPUs and devices span %d", j.Name, len(numas))
			}
		}
	}
	return out
}

// run steps through a scenario: releases, then arrivals, then every waiting
// job in arrival order, as a reconcile tick retries Pending Machines.
// refused is called for each job that stays Pending in a step.
func run(t *testing.T, cat catalog, sc scenario, refused func(*cluster, simJob)) map[string]placement {
	t.Helper()
	c := newCluster(cat, sc.Nodes)
	jobs := map[string]simJob{}
	last := 0
	for _, j := range sc.Jobs {
		jobs[j.Name] = j
		last = max(last, j.At)
		last += j.For
	}
	out := map[string]placement{}
	var waiting []simJob
	arrivals := 0
	for _, j := range sc.Jobs {
		arrivals = max(arrivals, j.At)
	}
	for step := 0; step <= last+1; step++ {
		// After the last arrival, only a release can change anything.
		if step > arrivals+1 && !slices.ContainsFunc(c.machines, func(m model.Machine) bool { return jobs[m.Metadata.Name].For > 0 }) {
			break
		}
		for _, j := range sc.Jobs {
			if p, ok := out[j.Name]; ok && j.For > 0 && p.Start+j.For == step {
				c.release(j.Name)
			}
		}
		for _, j := range sc.Jobs {
			if j.At == step {
				waiting = append(waiting, j)
			}
		}
		var still []simJob
		for _, j := range waiting {
			p, ok := c.schedule(t, j)
			if !ok {
				still = append(still, j)
				if refused != nil {
					refused(c, j)
				}
				continue
			}
			p.Start = step
			out[j.Name] = p
		}
		waiting = still
		if v := c.violations(jobs); len(v) > 0 {
			t.Fatalf("scenario %s, step %d:\n  %s", sc.Name, step, strings.Join(v, "\n  "))
		}
	}
	for _, j := range waiting {
		out[j.Name] = placement{Start: -1}
	}
	return out
}

// TestSimulatedScenarios runs testdata/scenarios.json through the real
// scheduler. With KAIRON_GPUSIM_OUT set it also writes the placements, which
// scripts/gpu-sim-compare.py compares with Zyvor Janus.
func TestSimulatedScenarios(t *testing.T) {
	cat := loadCatalog(t)
	var file struct {
		Scenarios []scenario `json:"scenarios"`
	}
	readJSON(t, "testdata/scenarios.json", &file)
	results := map[string]map[string]placement{}
	for _, sc := range file.Scenarios {
		t.Run(sc.Name, func(t *testing.T) {
			got := run(t, cat, sc, nil)
			results[sc.Name] = got
			for _, j := range sc.Jobs {
				if got[j.Name].Start != j.Want {
					t.Errorf("job %s started at step %d, want %d (%+v)", j.Name, got[j.Name].Start, j.Want, got[j.Name])
				}
			}
		})
	}
	if path := os.Getenv("KAIRON_GPUSIM_OUT"); path != "" {
		b, err := json.MarshalIndent(results, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

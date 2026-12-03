// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// SIMULATED GPU harness. See doc.go.
package gpusim

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/scheduler"
	"github.com/zyvorai/kairon/internal/topology"
)

// This file is a brute-force oracle for Machines with several spec.devices
// entries. It reads only the scenario's hardware and the devices Machines
// hold, never the allocator's graph or bookkeeping.

const oracleClusters = 4000

// item is one physical device of a node.
type item struct {
	id   string
	gpu  *simGPU
	nic  *simNIC
	numa int
	root string
}

func items(n simNode) []item {
	out := make([]item, 0, len(n.GPUs)+len(n.NICs))
	for i := range n.GPUs {
		g := &n.GPUs[i]
		out = append(out, item{id: g.ID, gpu: g, numa: g.NUMA, root: g.Root})
	}
	for i := range n.NICs {
		nic := &n.NICs[i]
		out = append(out, item{id: nic.ID, nic: nic, numa: nic.NUMA, root: nic.Root})
	}
	for i := range out {
		// A device with no reported root shares it with nothing.
		if out[i].root == "" {
			out[i].root = "own:" + out[i].id
		}
	}
	return out
}

// hardware is what has been taken of a node's devices.
type hardware struct {
	cat   catalog
	items []item
	whole map[int]bool
	mig   map[int]map[string]int // instances by GPU and profile
}

func (c *cluster) hardware(t *testing.T, n simNode) *hardware {
	t.Helper()
	h := &hardware{cat: c.cat, items: items(n), whole: map[int]bool{}, mig: map[int]map[string]int{}}
	for _, m := range c.machines {
		if m.Spec.NodeName != n.Name {
			continue
		}
		for _, d := range m.Spec.TopologyAllocation.Devices {
			k := h.index(t, c, n.Name, d)
			if !d.Mediated() {
				h.whole[k] = true
				continue
			}
			h.addMIG(k, strings.TrimPrefix(d.Profile, "sim-"), 1)
		}
	}
	return h
}

func (h *hardware) index(t *testing.T, c *cluster, node string, d model.AllocatedDevice) int {
	t.Helper()
	id := c.deviceID(node, d)
	k := slices.IndexFunc(h.items, func(i item) bool { return i.id == id })
	if k < 0 {
		t.Fatalf("no such device %s/%s", node, id)
	}
	return k
}

func (h *hardware) addMIG(k int, profile string, n int) {
	if h.mig[k] == nil {
		h.mig[k] = map[string]int{}
	}
	h.mig[k][profile] += n
}

// accepts says whether item k is the kind of device r asks for.
func (h *hardware) accepts(r model.MachineDevice, k int) bool {
	it := h.items[k]
	if r.Class == model.DeviceClassNIC {
		return it.nic != nil
	}
	if it.gpu == nil || it.gpu.Health == model.DeviceUnhealthy || it.gpu.MIG != (r.Profile != "") {
		return false
	}
	shape := h.cat.GPUs[it.gpu.Profile]
	if r.Model != "" && r.Model != shape.Device {
		return false
	}
	if r.MinMemory != "" && r.MinMemory != "1Gi" {
		var gib int
		if _, err := fmt.Sscanf(r.MinMemory, "%dGi", &gib); err != nil || shape.MemoryGiB < gib {
			return false
		}
	}
	return true
}

// take gives r one device or instance of item k if the hardware has it.
func (h *hardware) take(r model.MachineDevice, k int) bool {
	if !h.accepts(r, k) {
		return false
	}
	if r.Profile == "" {
		if h.whole[k] {
			return false
		}
		h.whole[k] = true
		return true
	}
	g := h.items[k].gpu
	shape := h.cat.MIG[g.Profile]
	h.addMIG(k, r.Profile, 1)
	used, gib, ok := 0, 0, true
	for _, p := range shape.Profiles {
		n := h.mig[k][p.Name]
		used += n * p.Slices
		gib += n * p.MemoryGiB
		ok = ok && n <= p.MaxPerGPU
	}
	if !ok || used > shape.Slices || gib > h.cat.GPUs[g.Profile].MemoryGiB {
		h.addMIG(k, r.Profile, -1)
		return false
	}
	return true
}

func (h *hardware) release(r model.MachineDevice, k int) {
	if r.Profile == "" {
		delete(h.whole, k)
		return
	}
	h.addMIG(k, r.Profile, -1)
}

// aligned says whether the devices chosen so far, by request, meet every
// alignment and the Machine's NUMA policy.
func (h *hardware) aligned(m model.Machine, chosen [][]int) bool {
	roots, all := map[string]bool{}, map[int]bool{}
	for i, r := range m.Spec.Devices {
		numas := map[int]bool{}
		for _, k := range chosen[i] {
			numas[h.items[k].numa] = true
			all[h.items[k].numa] = true
			if r.Aligned(model.AlignSamePCIeRoot) {
				roots[h.items[k].root] = true
			}
		}
		if r.Aligned(model.AlignSameNUMA) && len(numas) > 1 {
			return false
		}
	}
	return len(roots) <= 1 && (m.Spec.TopologyPolicy() != model.TopologyPolicySingleNUMANode || len(all) <= 1)
}

// exists tries every way of giving m its devices.
func (h *hardware) exists(m model.Machine) bool {
	chosen := make([][]int, len(m.Spec.Devices))
	var rec func(i, from int) bool
	rec = func(i, from int) bool {
		if i == len(m.Spec.Devices) {
			return true
		}
		r := m.Spec.Devices[i]
		if len(chosen[i]) == r.DeviceCount() {
			return rec(i+1, 0)
		}
		for k := from; k < len(h.items); k++ {
			if !h.take(r, k) {
				continue
			}
			chosen[i] = append(chosen[i], k)
			// One request's devices in ascending order: the other
			// orders are the same assignment.
			ok := h.aligned(m, chosen) && rec(i, k)
			chosen[i] = chosen[i][:len(chosen[i])-1]
			h.release(r, k)
			if ok {
				return true
			}
		}
		return false
	}
	return rec(0, 0)
}

// check returns what is wrong with giving m the devices in got.
func (h *hardware) check(t *testing.T, c *cluster, node string, m model.Machine, got []model.AllocatedDevice) string {
	t.Helper()
	chosen := make([][]int, len(m.Spec.Devices))
	var taken []func()
	defer func() {
		for _, undo := range taken {
			undo()
		}
	}()
	for _, d := range got {
		i := slices.IndexFunc(m.Spec.Devices, func(r model.MachineDevice) bool { return r.Name == d.Name })
		if i < 0 {
			return "a device for no request: " + d.Name
		}
		r, k := m.Spec.Devices[i], h.index(t, c, node, d)
		if d.Mediated() != (r.Profile != "") || (d.Mediated() && d.Profile != "sim-"+r.Profile) {
			return fmt.Sprintf("%s got the wrong kind of device %+v", r.Name, d)
		}
		if !h.take(r, k) {
			return fmt.Sprintf("%s: %s cannot give it", r.Name, h.items[k].id)
		}
		taken = append(taken, func() { h.release(r, k) })
		chosen[i] = append(chosen[i], k)
	}
	for i, r := range m.Spec.Devices {
		if len(chosen[i]) != r.DeviceCount() {
			return fmt.Sprintf("%s got %d of %d", r.Name, len(chosen[i]), r.DeviceCount())
		}
	}
	if !h.aligned(m, chosen) {
		return "alignment or NUMA policy broken"
	}
	return ""
}

func oracleCluster(cat catalog, r *rand.Rand) *cluster {
	pick := func(s ...string) string { return s[r.IntN(len(s))] }
	count := 1 + r.IntN(2)
	nodes := make([]simNode, 0, count)
	for n := range count {
		node := simNode{Name: fmt.Sprintf("n%d", n)}
		for i := range 3 + r.IntN(4) {
			root := r.IntN(3)
			g := simGPU{
				ID: fmt.Sprintf("g%d", i), Profile: pick("H100_80GB", "H100_80GB", "L4_24GB"),
				NUMA: root % 2, Root: fmt.Sprintf("r%d", root), Health: pick("", "", "", "Degraded", "Unhealthy"),
			}
			if r.IntN(8) == 0 {
				g.Root = ""
			}
			if _, ok := cat.MIG[g.Profile]; ok {
				g.MIG = r.IntN(2) == 0
			}
			node.GPUs = append(node.GPUs, g)
		}
		for i := range r.IntN(3) {
			root := r.IntN(3)
			node.NICs = append(node.NICs, simNIC{ID: fmt.Sprintf("nic%d", i), NUMA: root % 2, Root: fmt.Sprintf("r%d", root)})
		}
		nodes = append(nodes, node)
	}
	return newCluster(cat, nodes)
}

func oracleMachine(cat catalog, r *rand.Rand, name string, requests int) model.Machine {
	h100, l4 := cat.GPUs["H100_80GB"], cat.GPUs["L4_24GB"]
	var devs []model.MachineDevice
	units := 0
	for i := range requests {
		d := model.MachineDevice{Name: fmt.Sprintf("d%d", i), Class: model.DeviceClassGPU, Count: 1 + r.IntN(3)}
		switch r.IntN(8) {
		case 0:
			d.Class, d.Count = model.DeviceClassNIC, 1
		case 1:
			d.Model = h100.Device
		case 2:
			d.Model = l4.Device
		case 3:
			d.MinMemory = "40Gi"
		case 4, 5, 6:
			profiles := cat.MIG["H100_80GB"].Profiles
			d.Profile = profiles[r.IntN(len(profiles))].Name
			d.Count = 1 + r.IntN(4)
		}
		if r.IntN(6) == 0 {
			d.Alignment = append(d.Alignment, model.AlignSameNUMA)
		}
		if r.IntN(8) == 0 {
			d.Alignment = append(d.Alignment, model.AlignSamePCIeRoot)
		}
		if units += d.Count; units > 8 {
			break
		}
		devs = append(devs, d)
	}
	m := model.Machine{
		Metadata: model.ObjectMeta{Name: name, Namespace: "sim", UID: "uid-" + name},
		Spec:     model.MachineSpec{PowerState: "Running", Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, Devices: devs},
	}
	policy := []string{"", "", "", model.TopologyPolicySingleNUMANode, model.TopologyPolicyRestricted, model.TopologyPolicyBestEffort}[r.IntN(6)]
	if policy != "" {
		m.Spec.Resources.CPUPinning = true
		m.Spec.Topology = &model.TopologySpec{Policy: policy}
	}
	return m
}

// materialised says whether the node has created any vGPU instance.
func (c *cluster) materialised(node string) bool {
	return slices.ContainsFunc(c.topo[node].Status.MediatedDevices, func(p model.TopologyMediatedParent) bool {
		return len(p.Instances) > 0
	})
}

// TestSimulatedOracle asks, for many small clusters with Machines already on
// them and a Machine with several device requests, whether a brute-force
// search of the hardware agrees with Kairon's allocator on every node: no
// valid assignment is missed and no invalid one is produced.
//
// One kind of miss is allowed and counted. Once the node has created MIG
// instances, the driver's free counts no longer say how much of each GPU is
// left, and Kairon trusts only what they prove.
func TestSimulatedOracle(t *testing.T) {
	cat := loadCatalog(t)
	var placed, joint, refused, conservative int
	for seed := range uint64(oracleClusters) {
		r := rand.New(rand.NewPCG(seed, 2)) //nolint:gosec // reproducible test input
		c := oracleCluster(cat, r)
		created := r.IntN(2) == 0
		for i := range r.IntN(4) {
			m := oracleMachine(cat, r, fmt.Sprintf("held%d", i), 1)
			c.add(t, m, created && r.IntN(2) == 0)
		}
		for p := range 4 {
			m := oracleMachine(cat, r, fmt.Sprintf("probe%d", p), 2+r.IntN(2))
			if len(m.Spec.Devices) == 0 {
				continue
			}
			for i, n := range c.nodes {
				h := c.hardware(t, n)
				alloc, _, reason, ok := scheduler.AllocateTopology(m, c.k8s[i], c.machines, scheduler.TopologyInput{Nodes: c.topo})
				if !ok {
					t.Fatalf("seed %d: no NodeTopology", seed)
				}
				if strings.Contains(reason, "stopped at its limit") {
					t.Fatalf("seed %d: the search gave up on a small node: %s", seed, reason)
				}
				want := h.exists(m)
				if reason != "" {
					if want && !c.materialised(n.Name) {
						t.Fatalf("seed %d, %s: missed an assignment for %+v policy %q: %s\nnode %+v\nheld %+v",
							seed, n.Name, m.Spec.Devices, m.Spec.TopologyPolicy(), reason, n, c.machines)
					}
					if want {
						conservative++
					} else {
						refused++
					}
					continue
				}
				if bad := h.check(t, c, n.Name, m, alloc.Devices); bad != "" {
					t.Fatalf("seed %d, %s: invalid assignment for %+v: %s\n%+v\nnode %+v\nheld %+v",
						seed, n.Name, m.Spec.Devices, bad, alloc.Devices, n, c.machines)
				}
				placed++
				if !oneAtATime(c, n, m) {
					joint++
				}
			}
		}
	}
	if placed < oracleClusters/4 || refused < oracleClusters/4 || joint < 20 {
		t.Fatalf("weak run: %d placed, %d refused, %d needing the joint search", placed, refused, joint)
	}
	t.Logf("SIMULATED: %d assignments checked (%d need a joint search), %d refusals confirmed, %d conservative MIG refusals",
		placed, joint, refused, conservative)
}

// oneAtATime says whether m's requests can each be placed in turn, each
// keeping what the allocator gave it alone: false means only looking at them
// together finds m's devices. Alignment across requests is ignored.
func oneAtATime(c *cluster, n simNode, m model.Machine) bool {
	g := topology.BuildGraph(c.topo[n.Name], c.k8s[slices.IndexFunc(c.nodes, func(o simNode) bool { return o.Name == n.Name })], c.machines, m)
	held := slices.Clone(c.machines)
	for i, d := range m.Spec.Devices {
		a, _, reason := topology.Allocate(g, topology.Request{Devices: []model.MachineDevice{d}, Seed: fmt.Sprint(i)})
		if reason != "" {
			return false
		}
		other := model.Machine{Metadata: model.ObjectMeta{Name: fmt.Sprintf("part%d", i), Namespace: "sim"}}
		other.Spec.NodeName, other.Spec.TopologyAllocation = n.Name, a.TopologyAllocation()
		held = append(held, other)
		g = topology.BuildGraph(c.topo[n.Name], c.k8s[slices.IndexFunc(c.nodes, func(o simNode) bool { return o.Name == n.Name })], held, m)
	}
	return true
}

// add schedules m if it fits anywhere, creating its vGPU instances when
// materialize is set.
func (c *cluster) add(t *testing.T, m model.Machine, materialize bool) {
	t.Helper()
	if len(m.Spec.Devices) == 0 {
		return
	}
	topo := scheduler.TopologyInput{Nodes: c.topo}
	s := scheduler.Scheduler{RequireCapableLabel: true}
	name, err := s.ChooseTopology(m, c.k8s, c.machines, scheduler.BuildNodeLoad(c.machines), topo)
	if err != nil {
		return
	}
	i := slices.IndexFunc(c.k8s, func(n model.Node) bool { return n.Metadata.Name == name })
	alloc, _, reason, _ := scheduler.AllocateTopology(m, c.k8s[i], c.machines, topo)
	if reason != "" {
		t.Fatalf("%s was chosen but has no allocation: %s", name, reason)
	}
	m.Spec.NodeName, m.Spec.TopologyAllocation, m.Spec.Resources.AllocatedCPUSet = name, alloc.TopologyAllocation(), alloc.CPUs
	c.machines = append(c.machines, m)
	if materialize {
		for _, d := range alloc.Devices {
			if d.Mediated() {
				c.setInstance(name, d.Parent, d.UUID, true)
			}
		}
	}
}

// TestSimulatedPendingMIGNeverOversubscribes fills one GPU with random MIG
// profiles, creating some instances and leaving others pending, and then has
// the node create every pending one: the hardware must take them all.
func TestSimulatedPendingMIGNeverOversubscribes(t *testing.T) {
	cat := loadCatalog(t)
	profiles := cat.MIG["H100_80GB"].Profiles
	node := simNode{Name: "n1", GPUs: []simGPU{{ID: "g0", Profile: "H100_80GB", Root: "r0", MIG: true}}}
	full := 0
	for seed := range uint64(2000) {
		r := rand.New(rand.NewPCG(seed, 3)) //nolint:gosec // reproducible test input
		c := newCluster(cat, []simNode{node})
		for i := range 20 {
			if len(c.machines) > 0 && r.IntN(5) == 0 {
				c.release(c.machines[r.IntN(len(c.machines))].Metadata.Name)
				continue
			}
			name := fmt.Sprintf("m%d", i)
			c.add(t, model.Machine{
				Metadata: model.ObjectMeta{Name: name, Namespace: "sim", UID: "uid-" + name},
				Spec: model.MachineSpec{PowerState: "Running", Resources: model.ResourceSpec{CPU: "1", Memory: "1Gi"}, Devices: []model.MachineDevice{
					{Name: "g", Class: model.DeviceClassGPU, Profile: profiles[r.IntN(len(profiles))].Name, Count: 1 + r.IntN(2)},
				}},
			}, r.IntN(2) == 0)
			// Everything held, created or not, must fit the GPU.
			h := &hardware{cat: cat, items: items(node), whole: map[int]bool{}, mig: map[int]map[string]int{}}
			slicesUsed := 0
			for _, m := range c.machines {
				for _, d := range m.Spec.TopologyAllocation.Devices {
					profile := strings.TrimPrefix(d.Profile, "sim-")
					if !h.take(model.MachineDevice{Class: model.DeviceClassGPU, Profile: profile}, 0) {
						t.Fatalf("seed %d: GPU oversubscribed by %s: %+v", seed, profile, h.mig[0])
					}
					slicesUsed += profiles[slices.IndexFunc(profiles, func(p migProfile) bool { return p.Name == profile })].Slices
				}
			}
			if slicesUsed == cat.MIG["H100_80GB"].Slices {
				full++
			}
		}
	}
	if full == 0 {
		t.Fatal("weak run: the GPU was never filled")
	}
}

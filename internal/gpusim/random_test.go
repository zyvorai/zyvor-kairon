// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// SIMULATED GPU harness. See doc.go.
package gpusim

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/scheduler"
)

const randomClusters = 150

func randomScenario(cat catalog, seed uint64) scenario {
	r := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // reproducible test input
	pick := func(s ...string) string { return s[r.IntN(len(s))] }
	sc := scenario{Name: fmt.Sprintf("seed-%d", seed)}
	kinds := make([]simGPU, 0, 24)
	for n := range 1 + r.IntN(3) {
		node := simNode{Name: fmt.Sprintf("n%d", n)}
		for i := range 2 + r.IntN(7) {
			root := r.IntN(3)
			g := simGPU{
				ID: fmt.Sprintf("g%d", i), Profile: pick("H100_80GB", "H100_80GB", "L4_24GB", "A100_40GB"),
				NUMA: root % 2, Root: fmt.Sprintf("r%d", root),
				Health: pick("", "", "Healthy", "Degraded", "Unhealthy"),
			}
			if r.IntN(10) == 0 {
				g.Root = ""
			}
			if _, ok := cat.vgpu(g.Profile); ok {
				g.MIG = r.IntN(3) == 0
				if g.MIG && r.IntN(2) == 0 {
					g.VFs = 2 + r.IntN(9)
					// A host always reports a function's PCIe root.
					g.Root = fmt.Sprintf("r%d", root)
				}
			}
			node.GPUs = append(node.GPUs, g)
			kinds = append(kinds, g)
		}
		for i := range r.IntN(3) {
			node.NICs = append(node.NICs, simNIC{ID: fmt.Sprintf("nic%d", i), NUMA: i % 2, Root: fmt.Sprintf("r%d", i)})
		}
		sc.Nodes = append(sc.Nodes, node)
	}
	for i := range 30 {
		g := kinds[r.IntN(len(kinds))]
		j := simJob{Name: fmt.Sprintf("j%d", i), At: i / 3, For: r.IntN(6), Count: 1 + r.IntN(4), Profile: g.Profile}
		if g.MIG {
			vgpu, _ := cat.vgpu(g.Profile)
			profiles := vgpu.Profiles
			j.MIG = profiles[r.IntN(len(profiles))].Name
			j.Count = 1 + r.IntN(5)
			j.Materialize = r.IntN(2) == 0
		}
		j.SameNUMA = r.IntN(4) == 0
		j.SameRoot = r.IntN(5) == 0
		j.NIC = r.IntN(12) == 0
		if r.IntN(8) == 0 {
			j.Policy = model.TopologyPolicySingleNUMANode
		}
		sc.Jobs = append(sc.Jobs, j)
	}
	return sc
}

// wholeGPUsFit says, independently of the allocator, whether some node has
// j.Count free whole GPUs meeting j's constraints.
func wholeGPUsFit(c *cluster, j simJob) bool {
	for _, n := range c.nodes {
		taken := map[string]bool{}
		for _, m := range c.machines {
			if m.Spec.NodeName == n.Name {
				for _, d := range m.Spec.TopologyAllocation.Devices {
					taken[c.deviceID(n.Name, d)] = true
				}
			}
		}
		groups := map[string]int{}
		for _, g := range n.GPUs {
			if g.MIG || g.Profile != j.Profile || g.Health == model.DeviceUnhealthy || taken[g.ID] {
				continue
			}
			key := ""
			if j.SameNUMA {
				key += fmt.Sprintf("numa%d", g.NUMA)
			}
			if j.SameRoot {
				if g.Root == "" {
					key += "own" + g.ID
				} else {
					key += "root" + g.Root
				}
			}
			groups[key]++
		}
		for _, free := range groups {
			if free >= j.Count {
				return true
			}
		}
	}
	return false
}

// migFit is wholeGPUsFit for vGPU instances, counting pending and created
// instances alike against the GPU. sure is set when a node can take the job
// on what its driver reports proves: not on a MIG parent once the node holds
// created instances, whose counts then do not say all that is free, and for a
// MIG-backed SR-IOV GPU, whose virtual functions each report at most one,
// only one instance on a GPU that holds none.
func migFit(c *cluster, j simJob) (fits, sure bool) {
	shape, _ := c.cat.vgpu(j.Profile)
	want := shape.Profiles[slices.IndexFunc(shape.Profiles, func(p migProfile) bool { return p.Name == j.MIG })]
	for _, n := range c.nodes {
		groups, provable := map[string]int{}, map[string]int{}
		for i, g := range n.GPUs {
			if !g.MIG || g.Profile != j.Profile || g.Health == model.DeviceUnhealthy {
				continue
			}
			used, gib, same, held := 0, 0, 0, 0
			for _, m := range c.machines {
				for _, d := range m.Spec.TopologyAllocation.Devices {
					if m.Spec.NodeName != n.Name || !d.Mediated() || gpuAt(n, d.Parent) != i {
						continue
					}
					p := shape.Profiles[slices.IndexFunc(shape.Profiles, func(p migProfile) bool { return "sim-"+p.Name == d.Profile })]
					used += p.Slices
					gib += p.MemoryGiB
					held++
					if p.Name == want.Name {
						same++
					}
				}
			}
			key := ""
			if j.SameNUMA {
				key += fmt.Sprintf("numa%d", g.NUMA)
			}
			if j.SameRoot {
				if g.Root == "" {
					key += "own" + g.ID
				} else {
					key += "root" + g.Root
				}
			}
			free := min(want.MaxPerGPU-same, (c.cat.GPUs[g.Profile].MemoryGiB-gib)/want.MemoryGiB)
			if want.Slices > 0 {
				free = min(free, (shape.Slices-used)/want.Slices)
			}
			if g.VFs > 0 {
				free = min(free, g.VFs-held)
			}
			free = max(free, 0)
			groups[key] += free
			switch {
			case want.Slices == 0:
				provable[key] += free
			case g.VFs > 0:
				if held == 0 {
					provable[key] += min(free, 1)
				}
			case !c.unproven(n.Name):
				provable[key] += free
			}
		}
		for key, free := range groups {
			fits = fits || free >= j.Count
			sure = sure || provable[key] >= j.Count
		}
	}
	return fits, sure
}

// TestSimulatedRandomClusters checks the placement invariants after every
// step of many seeded clusters and job streams. For requests without a NIC
// or a NUMA policy it also checks the converse: a job is only left Pending
// when no node could take it, except where migFit says MIG counts cannot
// prove it.
func TestSimulatedRandomClusters(t *testing.T) {
	cat := loadCatalog(t)
	placed, refusals, migRefusals, unsureRefusals := 0, 0, 0, 0
	for seed := range uint64(randomClusters) {
		sc := randomScenario(cat, seed)
		got := run(t, cat, sc, func(c *cluster, j simJob) {
			switch {
			case j.NIC || j.Policy != "":
			case j.MIG == "":
				refusals++
				if wholeGPUsFit(c, j) {
					t.Fatalf("seed %d: %+v left Pending although a node has the GPUs free", seed, j)
				}
			default:
				fits, sure := migFit(c, j)
				switch {
				case sure:
					t.Fatalf("seed %d: %+v left Pending although a node has the instances free: %+v\n%+v", seed, j, c.nodes, c.machines)
				case fits:
					unsureRefusals++
				default:
					migRefusals++
				}
			}
		})
		for _, p := range got {
			if p.Start >= 0 {
				placed++
			}
		}
	}
	// Guard against a generator change that leaves nothing to check.
	if placed < randomClusters || refusals < randomClusters || migRefusals < randomClusters {
		t.Fatalf("weak run: %d jobs placed, %d whole-GPU and %d MIG refusals checked", placed, refusals, migRefusals)
	}
	t.Logf("SIMULATED: %d clusters, %d jobs placed, %d whole-GPU and %d MIG refusals confirmed, %d conservative MIG refusals",
		randomClusters, placed, refusals, migRefusals, unsureRefusals)
}

// TestSimulatedStricterRequestListedLast is a Machine whose first request
// accepts the only GPU its second one does.
func TestSimulatedStricterRequestListedLast(t *testing.T) {
	c := newCluster(loadCatalog(t), []simNode{{Name: "n1", GPUs: []simGPU{
		{ID: "big", Profile: "H100_80GB", Root: "r0"},
		{ID: "small", Profile: "L4_24GB", Root: "r0"},
	}}})
	m := model.Machine{
		Metadata: model.ObjectMeta{Name: "vm", Namespace: "sim"},
		Spec: model.MachineSpec{
			PowerState: "Running",
			Resources:  model.ResourceSpec{CPU: "2", Memory: "2Gi"},
			Devices: []model.MachineDevice{
				{Name: "any", Class: model.DeviceClassGPU},
				{Name: "large", Class: model.DeviceClassGPU, MinMemory: "80Gi"},
			},
		},
	}
	for range 2 {
		s := scheduler.Scheduler{RequireCapableLabel: true}
		if _, err := s.ChooseTopology(m, c.k8s, nil, map[string]scheduler.NodeLoad{}, scheduler.TopologyInput{Nodes: c.topo}); err != nil {
			t.Fatalf("devices %+v: %v", m.Spec.Devices, err)
		}
		slices.Reverse(m.Spec.Devices)
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package topology

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

// randomVGPUGraph is a few vGPU parents (MIG-backed, shared framebuffer
// pools and one-instance ones, some with pending instances) and a few
// whole devices.
func randomVGPUGraph(r *rand.Rand) Graph {
	var g Graph
	for i := range 1 + r.IntN(4) {
		numa := r.IntN(2)
		p := MediatedParent{NUMA: numa, Pending: map[string]int{}, TopologyMediatedParent: model.TopologyMediatedParent{
			Parent: fmt.Sprintf("0000:%02x:00.0", i+1), Class: "gpu", Vendor: "10de",
			PCIeRoot: []string{"", "r0", "r1"}[r.IntN(3)],
		}}
		switch r.IntN(3) {
		case 0:
			p.Types = []model.TopologyMediatedType{migType("a", 1, 10, 4+r.IntN(4)), migType("b", 2, 20, 1+r.IntN(3)), migType("c", 3, 40, r.IntN(3))}
		case 1:
			pool := 2 + r.IntN(6)
			p.Types = []model.TopologyMediatedType{
				{ID: "a", Available: pool, FramebufferMiB: 10}, {ID: "b", Available: pool / 2, FramebufferMiB: 20},
				{ID: "c", Available: min(1+r.IntN(2), pool/4), FramebufferMiB: 40},
			}
		default:
			p.Types = []model.TopologyMediatedType{{ID: "a", Available: r.IntN(3)}, {ID: "b", Available: r.IntN(3)}, migType("c", 3, 40, r.IntN(2))}
		}
		if r.IntN(3) == 0 {
			t := p.Types[r.IntN(len(p.Types))]
			p.Pending[t.ID] = 1
			p.PendingMiB = t.FramebufferMiB
		}
		g.Mediated = append(g.Mediated, p)
	}
	for i := range r.IntN(4) {
		g.Devices = append(g.Devices, Device{NUMA: r.IntN(2), TopologyDevice: model.TopologyDevice{
			BDF: fmt.Sprintf("0000:%02x:00.0", 0x40+i), Class: "nic", PCIeRoot: []string{"", "r0", "r1"}[r.IntN(3)],
		}})
	}
	return g
}

func randomRequests(r *rand.Rand) []model.MachineDevice {
	var out []model.MachineDevice
	units := 0
	for i := range 2 + r.IntN(3) {
		d := model.MachineDevice{Name: fmt.Sprintf("d%d", i), Class: "gpu", Profile: []string{"a", "b", "c"}[r.IntN(3)], Count: 1 + r.IntN(3)}
		if r.IntN(5) == 0 {
			d = model.MachineDevice{Name: d.Name, Class: "nic", Count: 1 + r.IntN(2)}
		}
		if r.IntN(4) == 0 {
			d.Alignment = append(d.Alignment, model.AlignSameNUMA)
		}
		if r.IntN(5) == 0 {
			d.Alignment = append(d.Alignment, model.AlignSamePCIeRoot)
		}
		if units += d.Count; units > 8 {
			break
		}
		out = append(out, d)
	}
	return out
}

// gone says whether d is held, or is the PF or a VF of a held device.
func gone(g Graph, d Device, held map[string]bool) bool {
	if held[d.BDF] || held[d.PhysFn] {
		return true
	}
	return slices.ContainsFunc(g.Devices, func(v Device) bool { return v.PhysFn == d.BDF && held[v.BDF] })
}

// bruteForce reports whether reqs can be filled one instance at a time in
// any order, each instance accepted by Free when it is taken. It uses
// neither pickDevices' order nor the searcher.
func bruteForce(g Graph, reqs []model.MachineDevice) bool {
	roots := []string{""}
	for _, r := range reqs {
		if r.Aligned(model.AlignSamePCIeRoot) {
			roots = rootNames(g)
		}
	}
	for _, root := range roots {
		left := make([]int, len(reqs))
		numa := make([]int, len(reqs))
		for i, r := range reqs {
			left[i], numa[i] = r.DeviceCount(), -1
		}
		held := map[string]bool{}
		picked := make([]map[string]int, len(g.Mediated))
		for i := range picked {
			picked[i] = map[string]int{}
		}
		onGPU := map[string]map[string]int{}
		failed := map[string]bool{}
		var rec func() bool
		rec = func() bool {
			done := true
			for _, n := range left {
				done = done && n == 0
			}
			if done {
				return true
			}
			key := fmt.Sprint(left, numa, held, picked)
			if failed[key] {
				return false
			}
			for i, r := range reqs {
				if left[i] == 0 {
					continue
				}
				try := func(on int, devRoot string, take, undo func()) bool {
					if r.Aligned(model.AlignSamePCIeRoot) && devRoot != root {
						return false
					}
					was := numa[i]
					if r.Aligned(model.AlignSameNUMA) {
						if on < 0 || (was >= 0 && was != on) {
							return false
						}
						numa[i] = on
					}
					left[i]--
					take()
					ok := rec()
					undo()
					left[i]++
					numa[i] = was
					return ok
				}
				if r.Profile == "" {
					for _, d := range g.Devices {
						if d.Class == r.Class && r.VirtualFunction == (d.PhysFn != "") && !gone(g, d, held) && try(d.NUMA, d.root(), func() { held[d.BDF] = true }, func() { delete(held, d.BDF) }) {
							return true
						}
					}
					continue
				}
				for k, p := range g.Mediated {
					t, ok := mediatedType(p, r)
					if !ok || p.Free(t, picked[k]) < 1 || (p.GPU != nil && p.GPU.Free(t, onGPU[p.GPU.PhysFn]) < 1) {
						continue
					}
					add := func(n int) {
						picked[k][t.ID] += n
						if picked[k][t.ID] == 0 {
							delete(picked[k], t.ID)
						}
						if p.GPU == nil {
							return
						}
						if onGPU[p.GPU.PhysFn] == nil {
							onGPU[p.GPU.PhysFn] = map[string]int{}
						}
						onGPU[p.GPU.PhysFn][t.ID] += n
						if onGPU[p.GPU.PhysFn][t.ID] == 0 {
							delete(onGPU[p.GPU.PhysFn], t.ID)
						}
					}
					if try(p.NUMA, p.root(), func() { add(1) }, func() { add(-1) }) {
						return true
					}
				}
			}
			failed[key] = true
			return false
		}
		if rec() {
			return true
		}
	}
	return false
}

// randomSRIOVGraph is randomVGPUGraph with the vGPU parents spread over one or
// two SR-IOV GPUs, and the NICs a mix of two adapters' PFs and VFs.
func randomSRIOVGraph(r *rand.Rand) (Graph, []model.MachineDevice) {
	g := randomVGPUGraph(r)
	for range r.IntN(4) {
		p := g.Mediated[r.IntN(len(g.Mediated))]
		p.Parent += "v"
		p.Pending, p.PendingMiB = map[string]int{}, 0
		if !slices.ContainsFunc(g.Mediated, func(x MediatedParent) bool { return x.Parent == p.Parent }) {
			g.Mediated = append(g.Mediated, p)
		}
	}
	gpus := []*SharedGPU{
		{PhysFn: "pf0", Pending: map[string]int{}},
		{PhysFn: "pf1", Pending: map[string]int{}, FreeMiB: int64(r.IntN(3)) * 40},
	}
	for i := range g.Mediated {
		p := &g.Mediated[i]
		k := r.IntN(3)
		if k == 2 {
			continue
		}
		p.GPU = gpus[k]
		if p.GPU.Types == nil {
			p.GPU.Types = slices.Clone(p.Types)
			continue
		}
		// The functions of one GPU offer the same profiles, each with its
		// own count.
		p.Types = slices.Clone(p.GPU.Types)
		p.Pending, p.PendingMiB = map[string]int{}, 0
		for j := range p.Types {
			p.Types[j].Available = r.IntN(p.GPU.Types[j].Available + 1)
		}
	}
	for _, s := range gpus {
		if len(s.Types) > 0 && r.IntN(3) == 0 {
			u := s.Types[r.IntN(len(s.Types))]
			s.add(u.ID, u.FramebufferMiB, 1)
		}
	}
	g.Devices = nil
	for a := range 2 {
		pf := fmt.Sprintf("0000:%02x:00.0", 0x40+a)
		for f := range 3 {
			d := Device{NUMA: a, TopologyDevice: model.TopologyDevice{BDF: pf, Class: "nic", PCIeRoot: fmt.Sprintf("r%d", a)}}
			if f > 0 {
				d.BDF, d.PhysFn = fmt.Sprintf("0000:%02x:00.%d", 0x40+a, f), pf
			}
			if r.IntN(3) > 0 {
				g.Devices = append(g.Devices, d)
			}
		}
	}
	reqs := randomRequests(r)
	for i := range reqs {
		if reqs[i].Class == "nic" || r.IntN(4) == 0 {
			reqs[i] = model.MachineDevice{Name: reqs[i].Name, Class: "nic", VirtualFunction: r.IntN(2) == 0, Alignment: reqs[i].Alignment}
		}
	}
	return g, reqs
}

func TestJointSearchAgainstBruteForce(t *testing.T) {
	jointSearchAgainstBruteForce(t, 7, func(r *rand.Rand) (Graph, []model.MachineDevice) {
		return randomVGPUGraph(r), randomRequests(r)
	})
}

func TestJointSearchAgainstBruteForceSRIOV(t *testing.T) {
	jointSearchAgainstBruteForce(t, 11, randomSRIOVGraph)
}

func jointSearchAgainstBruteForce(t *testing.T, stream uint64, random func(*rand.Rand) (Graph, []model.MachineDevice)) {
	t.Helper()
	found, jointOnly, none := 0, 0, 0
	for seed := range uint64(6000) {
		r := rand.New(rand.NewPCG(seed, stream)) //nolint:gosec // reproducible test input
		g, reqs := random(r)
		greedy, greedyReason := pickDevices(g, reqs, nil)
		a, _, reason := Allocate(g, Request{Devices: reqs, Seed: "x"})
		if strings.Contains(reason, "stopped at its limit") {
			t.Fatalf("seed %d: the search gave up on a small graph", seed)
		}
		if want := bruteForce(g, reqs); want != (reason == "") {
			t.Fatalf("seed %d: brute force says %v, Allocate says %q\n%+v\n%+v", seed, want, reason, g, reqs)
		}
		again, _, againReason := Allocate(g, Request{Devices: reqs, Seed: "x"})
		if !reflect.DeepEqual(a, again) || reason != againReason {
			t.Fatalf("seed %d: not deterministic", seed)
		}
		switch {
		case reason != "":
			none++
			continue
		case greedyReason != "":
			jointOnly++
		default:
			found++
			for i := range a.Devices {
				a.Devices[i].UUID = ""
			}
			if !reflect.DeepEqual(a.Devices, greedy) {
				t.Fatalf("seed %d: the greedy answer changed", seed)
			}
		}
		checkDevices(t, g, reqs, a.Devices)
	}
	if found < 500 || jointOnly < 50 || none < 500 {
		t.Fatalf("weak run: %d greedy, %d joint only, %d none", found, jointOnly, none)
	}
	t.Logf("%d placed greedily, %d only jointly, %d have no assignment", found, jointOnly, none)
}

// checkDevices checks an allocation against reqs and g.
func checkDevices(t *testing.T, g Graph, reqs []model.MachineDevice, got []model.AllocatedDevice) {
	t.Helper()
	byName := map[string]model.MachineDevice{}
	count := map[string]int{}
	for _, r := range reqs {
		byName[r.Name] = r
	}
	held := map[string]bool{}
	picked := map[string]map[string]int{}
	numas, roots := map[string]map[int]bool{}, map[string]bool{}
	for _, d := range got {
		r := byName[d.Name]
		count[d.Name]++
		numa, root := -1, ""
		if r.Profile == "" {
			if i := slices.IndexFunc(g.Devices, func(x Device) bool { return x.BDF == d.BDF }); i >= 0 && gone(g, g.Devices[i], held) {
				t.Fatalf("device %s, its PF or its VF handed out twice", d.BDF)
			}
			held[d.BDF] = true
			for _, x := range g.Devices {
				if x.BDF == d.BDF && x.Class == r.Class {
					numa, root = x.NUMA, x.root()
				}
			}
		} else {
			if d.Profile != r.Profile {
				t.Fatalf("%s: profile %s, asked %s", d.Name, d.Profile, r.Profile)
			}
			if picked[d.Parent] == nil {
				picked[d.Parent] = map[string]int{}
			}
			picked[d.Parent][d.Profile]++
			for _, p := range g.Mediated {
				if p.Parent == d.Parent {
					numa, root = p.NUMA, p.root()
				}
			}
		}
		if root == "" {
			t.Fatalf("%s: unknown device %+v", d.Name, d)
		}
		if r.Aligned(model.AlignSameNUMA) {
			if numas[d.Name] == nil {
				numas[d.Name] = map[int]bool{}
			}
			numas[d.Name][numa] = true
			if len(numas[d.Name]) > 1 || numa < 0 {
				t.Fatalf("%s: sameNuma broken", d.Name)
			}
		}
		if r.Aligned(model.AlignSamePCIeRoot) {
			roots[root] = true
		}
	}
	if len(roots) > 1 {
		t.Fatalf("samePcieRoot spans %v", roots)
	}
	for _, r := range reqs {
		if count[r.Name] != r.DeviceCount() {
			t.Fatalf("%s: got %d of %d", r.Name, count[r.Name], r.DeviceCount())
		}
	}
	onGPU := map[*SharedGPU]map[string]int{}
	for _, p := range g.Mediated {
		if !p.fits(picked[p.Parent]) {
			t.Fatalf("%s oversubscribed: %v", p.Parent, picked[p.Parent])
		}
		if p.GPU == nil {
			continue
		}
		if onGPU[p.GPU] == nil {
			onGPU[p.GPU] = map[string]int{}
		}
		for id, n := range picked[p.Parent] {
			onGPU[p.GPU][id] += n
		}
	}
	for s, counts := range onGPU {
		if !s.fits(counts) {
			t.Fatalf("GPU %s oversubscribed: %v", s.PhysFn, counts)
		}
	}
}

// hardGraph has parents that hold one "big" and one "small", or two "small",
// all told apart by a profile nobody asks for. Its requests need one small
// more than fits, which only trying the combinations shows.
func hardGraph(parents int) (Graph, []model.MachineDevice) {
	var g Graph
	for i := range parents {
		g.Mediated = append(g.Mediated, MediatedParent{NUMA: i % 2, Pending: map[string]int{}, TopologyMediatedParent: model.TopologyMediatedParent{
			Parent: fmt.Sprintf("0000:%02x:00.0", i+1), Class: "gpu",
			Types: []model.TopologyMediatedType{
				{ID: "big", Available: 1, FramebufferMiB: 60}, {ID: "small", Available: 2, FramebufferMiB: 40},
				{ID: "other", Available: i + 1},
			},
		}})
	}
	reqs := make([]model.MachineDevice, 0, 8)
	for i := range 4 {
		reqs = append(reqs, vgpu(fmt.Sprintf("s%d", i), "small", (parents*3/2+4-i)/4))
	}
	for i := range 4 {
		reqs = append(reqs, vgpu(fmt.Sprintf("b%d", i), "big", (parents/2+i)/4))
	}
	return g, reqs
}

func TestJointSearchSaysWhenItGivesUp(t *testing.T) {
	g, reqs := hardGraph(16)
	_, _, reason := Allocate(g, Request{Devices: reqs})
	if !strings.Contains(reason, "stopped at its limit of 5000 steps, so an assignment may exist") {
		t.Fatalf("reason %q", reason)
	}
	_, _, again := Allocate(g, Request{Devices: reqs})
	if again != reason {
		t.Fatalf("not deterministic: %q then %q", reason, again)
	}
}

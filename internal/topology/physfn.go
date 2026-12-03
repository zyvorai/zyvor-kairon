// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package topology

import (
	"maps"
	"slices"
	"strings"

	"github.com/zyvorai/kairon/internal/model"
)

// An SR-IOV physical function (PF) and its virtual functions (VFs) are one
// piece of hardware. NodeTopology says which is which in devices[].physfn;
// a vGPU parent's PF is that of the device with the parent's address. Without
// physfn a parent is taken to be a GPU of its own.
type functions struct {
	pf    map[string]string // VF address -> its PF's
	hasVF map[string]bool   // PF address
}

func functionsOf(nt model.NodeTopology) functions {
	f := functions{pf: map[string]string{}, hasVF: map[string]bool{}}
	for _, d := range nt.Status.Devices {
		if d.PhysFn != "" {
			f.pf[d.BDF] = d.PhysFn
			f.hasVF[d.PhysFn] = true
		}
	}
	return f
}

// gpu is the physical function bdf shares its hardware under, or "" when bdf
// is not part of an SR-IOV device.
func (f functions) gpu(bdf string) string {
	if pf := f.pf[bdf]; pf != "" {
		return pf
	}
	if f.hasVF[bdf] {
		return bdf
	}
	return ""
}

// SharedGPU is what the vGPU parents on one SR-IOV GPU's functions draw on
// together. Kairon assumes, as for NVIDIA vGPU on SR-IOV hardware, that an
// instance on one virtual function takes capacity from all of them.
type SharedGPU struct {
	// PhysFn is the physical function's address.
	PhysFn string
	// Types is every profile of the GPU's parents, each with the most
	// instances any one parent can still create.
	Types []model.TopologyMediatedType
	// PendingMiB and Pending (by type) are the allocated instances no
	// parent of the GPU lists yet.
	PendingMiB int64
	Pending    map[string]int
	// Unsized counts the pending instances of unknown framebuffer.
	Unsized int
	// FreeMiB is the physical function's VRAM minus the instances that
	// exist, or 0 when the VRAM or the size of any instance is unknown.
	FreeMiB int64
}

func (s *SharedGPU) pool() MediatedParent {
	return MediatedParent{
		TopologyMediatedParent: model.TopologyMediatedParent{Types: s.Types},
		PendingMiB:             s.PendingMiB, Pending: s.Pending,
	}
}

// Free is how many more instances of t the physical GPU can take after the
// pending ones and extra, the instances by type ID this placement has already
// picked on any of its functions.
//
// A virtual function's count says what that function can create, so counts of
// several functions are never added up. What is proven free on the GPU is:
// for profiles with a framebuffer, the largest count x framebuffer any
// function reports for any such profile, or FreeMiB if that is more; for
// MIG-backed profiles, the rules of MediatedParent.Free over the largest
// count per profile; otherwise the largest count of t, against every pending
// instance of any profile.
func (s *SharedGPU) Free(t model.TopologyMediatedType, extra map[string]int) int {
	p := s.pool()
	t, ok := p.typeByID(t.ID)
	if !ok {
		return 0
	}
	if migBacked(t) {
		if n, ok := p.migFree(t, extra); ok {
			return n
		}
		if t.FramebufferMiB == 0 {
			return 0
		}
	}
	if t.FramebufferMiB == 0 {
		return max(t.Available-total(s.Pending)-total(extra), 0)
	}
	if s.Unsized > 0 {
		return 0
	}
	used := s.PendingMiB
	for id, k := range extra {
		u, _ := p.typeByID(id)
		if k > 0 && u.FramebufferMiB == 0 {
			return 0
		}
		used += int64(k) * u.FramebufferMiB
	}
	proof := int64(t.Available) * t.FramebufferMiB
	if !migBacked(t) {
		proof = max(proof, s.FreeMiB)
		for _, u := range s.Types {
			if !migBacked(u) {
				proof = max(proof, int64(u.Available)*u.FramebufferMiB)
			}
		}
	}
	return int(max((proof-used)/t.FramebufferMiB, 0))
}

func (s *SharedGPU) fits(picked map[string]int) bool {
	return fitsInOrder(s.Types, picked, s.Free)
}

// add records n more pending instances of a type.
func (s *SharedGPU) add(typeID string, framebufferMiB int64, n int) {
	s.Pending[typeID] += n
	s.PendingMiB += int64(n) * framebufferMiB
	if framebufferMiB == 0 {
		s.Unsized += n
	}
}

func total(counts map[string]int) int {
	n := 0
	for _, k := range counts {
		n += k
	}
	return n
}

// sharedGPUs builds the SharedGPU of every SR-IOV GPU with a vGPU parent.
// pending are the allocated instances no parent lists, by parent address, and
// machines every Machine, to size the instances that exist.
func sharedGPUs(nt model.NodeTopology, f functions, node string, machines []model.Machine, pending []model.AllocatedDevice) map[string]*SharedGPU {
	out := map[string]*SharedGPU{}
	for _, p := range nt.Status.MediatedDevices {
		pf := f.gpu(p.Parent)
		if pf == "" {
			continue
		}
		s := out[pf]
		if s == nil {
			s = &SharedGPU{PhysFn: pf, Pending: map[string]int{}}
			out[pf] = s
		}
		for _, t := range p.Types {
			i := slices.IndexFunc(s.Types, func(u model.TopologyMediatedType) bool { return u.ID == t.ID })
			switch {
			case i < 0:
				s.Types = append(s.Types, t)
			case t.Available > s.Types[i].Available:
				s.Types[i] = t
			}
		}
	}
	for _, d := range pending {
		if s := out[f.gpu(d.Parent)]; s != nil {
			s.add(d.Profile, d.FramebufferMiB, 1)
		}
	}
	sizes := instanceSizes(node, machines)
	for pf, s := range out {
		var vram int64
		for _, d := range nt.Status.Devices {
			if d.BDF == pf {
				vram = int64(d.VRAMGiB) * 1024
			}
		}
		for _, p := range nt.Status.MediatedDevices {
			if f.gpu(p.Parent) != pf {
				continue
			}
			for _, u := range p.Instances {
				mib := sizes[strings.ToLower(u)]
				if mib == 0 {
					vram = 0
				}
				vram -= min(mib, vram)
			}
		}
		s.FreeMiB = vram
	}
	return out
}

// instanceSizes maps the UUID of every mediated device a Machine on node is
// allocated, deleted Machines still there included, to its framebuffer.
func instanceSizes(node string, machines []model.Machine) map[string]int64 {
	out := map[string]int64{}
	for _, m := range machines {
		if m.Spec.NodeName != node || m.Spec.TopologyAllocation == nil {
			continue
		}
		for _, d := range m.Spec.TopologyAllocation.Devices {
			if d.Mediated() {
				out[strings.ToLower(d.UUID)] = d.FramebufferMiB
			}
		}
	}
	return out
}

// familyVariants splits a graph where one request set could draw both on a PF
// whole and on its VFs into graphs that offer only one of the two, so a joint
// search never takes both. Beyond the first four such PFs, only the VFs are
// offered.
func familyVariants(g Graph, reqs []model.MachineDevice) []Graph {
	wanted := func(d Device) bool {
		return slices.ContainsFunc(reqs, func(r model.MachineDevice) bool {
			return r.Profile == "" && matches(d, r, minMemoryMiB(r))
		})
	}
	vfsWanted := map[string]bool{}
	for _, d := range g.Devices {
		if d.PhysFn != "" && wanted(d) {
			vfsWanted[d.PhysFn] = true
		}
	}
	bit := map[string]int{}
	for _, d := range g.Devices {
		if vfsWanted[d.BDF] && wanted(d) {
			bit[d.BDF] = len(bit)
		}
	}
	if len(bit) == 0 {
		return []Graph{g}
	}
	out := make([]Graph, 0, 16)
	for mask := range 1 << min(len(bit), 4) {
		whole := func(pf string) bool { return mask&(1<<bit[pf]) != 0 }
		v := g
		v.Devices = slices.DeleteFunc(slices.Clone(g.Devices), func(d Device) bool {
			if _, ok := bit[d.BDF]; ok {
				return !whole(d.BDF)
			}
			_, ok := bit[d.PhysFn]
			return ok && whole(d.PhysFn)
		})
		out = append(out, v)
	}
	return out
}

// clonePending copies the parents' pending counts so they can be added to.
// Parents that share a GPU keep sharing its copy.
func clonePending(mediated []MediatedParent) []MediatedParent {
	out := slices.Clone(mediated)
	shared := map[*SharedGPU]*SharedGPU{}
	counts := func(m map[string]int) map[string]int {
		if m == nil {
			return map[string]int{}
		}
		return maps.Clone(m)
	}
	for i := range out {
		out[i].Pending = counts(out[i].Pending)
		if s := out[i].GPU; s != nil {
			if shared[s] == nil {
				c := *s
				c.Pending = counts(s.Pending)
				shared[s] = &c
			}
			out[i].GPU = shared[s]
		}
	}
	return out
}

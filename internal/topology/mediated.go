// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package topology

import (
	"slices"

	"github.com/zyvorai/kairon/internal/model"
)

// maxMIGSlices is the most compute slices a MIG GPU has. A profile whose
// free count times its slices is more than that does not use its slices
// exclusively, so its count says nothing about the GPU's free slices.
const maxMIGSlices = 7

// migBacked reports whether the host said what an instance of t takes from
// a MIG GPU.
func migBacked(t model.TopologyMediatedType) bool {
	return t.MIGSlices > 0 && t.MIGMemoryGiB > 0
}

func (p MediatedParent) typeByID(id string) (model.TopologyMediatedType, bool) {
	for _, t := range p.Types {
		if t.ID == id {
			return t, true
		}
	}
	return model.TopologyMediatedType{}, false
}

// Free is how many more instances of t fit on p after the pending ones and
// extra, the instances by type ID this placement has already picked on p.
//
// For MIG-backed profiles see migFree. Otherwise, with a known framebuffer
// the parent is treated as one memory pool of t's free count times its
// framebuffer, which is exact for the kernel's mbochs and NVIDIA's
// mixed-size vGPU, and optimistic for parents that allow one profile at a
// time (FluxVM's create is the final word there).
func (p MediatedParent) Free(t model.TopologyMediatedType, extra map[string]int) int {
	if migBacked(t) {
		if n, ok := p.migFree(t, extra); ok {
			return n
		}
		if t.FramebufferMiB == 0 {
			return 0
		}
	}
	var n int64
	if t.FramebufferMiB > 0 {
		used := p.PendingMiB
		for id, k := range extra {
			u, _ := p.typeByID(id)
			used += int64(k) * u.FramebufferMiB
		}
		n = (int64(t.Available)*t.FramebufferMiB - used) / t.FramebufferMiB
	} else {
		n = int64(t.Available - p.Pending[t.ID] - extra[t.ID])
	}
	return int(max(n, 0))
}

// migFree is Free for a MIG-backed profile: instances are sums of compute
// slices and GPU memory.
//
// The node does not report a GPU's totals, only how many instances of each
// profile the driver can still create. Each such count proves that much is
// free: count x the profile's slices and memory. When some profile can be
// created at least twice, the parent holds several instances and all its
// MIG profiles draw on it, so the largest proof of any profile is what
// pending and picked instances come out of. When none can, the parent may be
// one that holds a single instance (an SR-IOV virtual function), and only
// t's own count is trusted. Either way, no more than t's count minus the
// instances of t already spoken for.
//
// This counts sums, not MIG placement positions, which the node does not
// report: the driver can still refuse a create, and FluxVM passes that on.
//
// ok is false when a pending or picked instance is of a profile whose
// slices are unknown.
func (p MediatedParent) migFree(t model.TopologyMediatedType, extra map[string]int) (n int, ok bool) {
	slices, gib := 0, 0
	for _, counts := range []map[string]int{p.Pending, extra} {
		for id, k := range counts {
			if k == 0 {
				continue
			}
			u, found := p.typeByID(id)
			if !found || !migBacked(u) {
				return 0, false
			}
			slices += k * u.MIGSlices
			gib += k * u.MIGMemoryGiB
		}
	}
	freeSlices, freeGiB := t.Available*t.MIGSlices, t.Available*t.MIGMemoryGiB
	if freeSlices > maxMIGSlices {
		return 0, false
	}
	shared := false
	for _, u := range p.Types {
		shared = shared || (migBacked(u) && u.Available >= 2)
	}
	if shared {
		for _, u := range p.Types {
			if migBacked(u) && u.Available*u.MIGSlices <= maxMIGSlices {
				freeSlices = max(freeSlices, u.Available*u.MIGSlices)
				freeGiB = max(freeGiB, u.Available*u.MIGMemoryGiB)
			}
		}
	}
	n = min(t.Available-p.Pending[t.ID]-extra[t.ID], (freeSlices-slices)/t.MIGSlices, (freeGiB-gib)/t.MIGMemoryGiB)
	return max(n, 0), true
}

// room is how many more instances of t p can give: what fits on p after own,
// the instances this placement picked on it, and, on an SR-IOV function, what
// fits on the physical GPU after gpu, those picked on all its functions.
func (p MediatedParent) room(t model.TopologyMediatedType, own, gpu map[string]int) int {
	n := p.Free(t, own)
	if p.GPU != nil {
		n = min(n, p.GPU.Free(t, gpu))
	}
	return n
}

// fits reports whether the picked instances, by type ID, can be taken from p
// one after another with Free allowing each.
func (p MediatedParent) fits(picked map[string]int) bool {
	return fitsInOrder(p.Types, picked, p.Free)
}

// fitsInOrder reports whether free allows the picked instances to be taken in
// some order. Fewer taken first always leaves more room, so working backwards
// from any profile that can go last is enough.
func fitsInOrder(all []model.TopologyMediatedType, picked map[string]int,
	free func(model.TopologyMediatedType, map[string]int) int) bool {
	left := make(map[string]int, len(picked))
	for id, k := range picked {
		if k > 0 {
			left[id] = k
		}
	}
	for len(left) > 0 {
		i := slices.IndexFunc(all, func(t model.TopologyMediatedType) bool {
			k := left[t.ID]
			if k == 0 {
				return false
			}
			delete(left, t.ID)
			// Each instance of t lowers free(t) by exactly one.
			if free(t, left) >= k {
				return true
			}
			left[t.ID] = k
			return false
		})
		if i < 0 {
			return false
		}
	}
	return true
}

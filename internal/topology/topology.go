// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package topology places a Machine's CPUs, memory and PCI devices on a
// node's NUMA nodes and PCIe roots, from the node's NodeTopology and the
// allocations other Machines already hold. Allocate is deterministic: the
// same graph and request always give the same answer, including where its
// bounded search for a joint device assignment gives up.
package topology

import (
	"crypto/sha1" //nolint:gosec // a name-based UUID, not a security digest
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/zyvorai/kairon/internal/model"
)

// NUMANode is one host NUMA node's capacity left for a new Machine.
type NUMANode struct {
	ID       int
	FreeCPUs []uint32
	// FreeMemoryMiB is the node's memory minus other Machines'
	// topologyAllocation on it.
	FreeMemoryMiB int64
	// FreeHugepages is free pages by size ("2Mi", "1Gi") minus other
	// Machines' allocations.
	FreeHugepages map[string]int64
}

// Device is an allocatable PCI device nobody holds yet.
type Device struct {
	model.TopologyDevice
	// NUMA is the device's NUMA node, or -1 when the kernel does not say.
	NUMA int
}

// MediatedParent is an allocatable, not Unhealthy vGPU parent.
type MediatedParent struct {
	model.TopologyMediatedParent
	// NUMA is the parent's NUMA node, or -1 when unknown.
	NUMA int
	// PendingMiB and Pending (by type) are instances other Machines are
	// allocated that the parent does not list yet, so its available
	// counts do not include them.
	PendingMiB int64
	Pending    map[string]int
	// GPU is set on a function of an SR-IOV GPU: an instance must fit both
	// the parent and the GPU its functions share.
	GPU *SharedGPU
}

// PCI reports whether the parent is a PCI device (Parent is its BDF).
func (p MediatedParent) PCI() bool { return p.Vendor != "" }

// root is the parent's PCIe root for samePcieRoot. A parent with no PCIe
// root (a virtual parent such as mbochs) is a root of its own, so its
// instances can only share it with each other.
func (p MediatedParent) root() string {
	if p.PCIeRoot != "" {
		return p.PCIeRoot
	}
	return "mdev:" + p.Parent
}

// root is the device's PCIe root for samePcieRoot. A device whose root the
// host did not report is a root of its own.
func (d Device) root() string {
	if d.PCIeRoot != "" {
		return d.PCIeRoot
	}
	return "device:" + d.BDF
}

type Graph struct {
	NUMANodes []NUMANode
	Devices   []Device
	Mediated  []MediatedParent
	// Binding is true when FluxVM on the node binds guest NUMA memory.
	Binding bool
}

type Request struct {
	VCPUs        int
	MemoryMiB    int64
	HugepageSize string
	Policy       string
	Devices      []model.MachineDevice
	// RequiredNUMA are host NUMA nodes the Machine's CPUs must include,
	// from DRA-allocated devices.
	RequiredNUMA []int
	// Seed makes mediated device UUIDs stable for one Machine: its UID,
	// or namespace/name.
	Seed string
}

type Allocation struct {
	NUMANodes []model.AllocatedNUMANode
	Devices   []model.AllocatedDevice
	// CPUs is every host CPU the Machine owns, ascending.
	CPUs []uint32
}

// TopologyAllocation is the part patched into spec.topologyAllocation.
func (a Allocation) TopologyAllocation() *model.TopologyAllocation {
	return &model.TopologyAllocation{NUMANodes: a.NUMANodes, Devices: a.Devices}
}

func hugepageMiB(size string) int64 {
	switch size {
	case "2Mi":
		return 2
	case "1Gi":
		return 1024
	}
	return 0
}

// RequestFor turns a Machine's spec into a Request.
func RequestFor(m model.Machine) (Request, error) {
	vcpus, err := model.ParseVCPUs(m.Spec.Resources.CPU)
	if err != nil {
		return Request{}, fmt.Errorf("spec.resources.cpu: %w", err)
	}
	mem, err := model.ParseMemoryMiB(m.Spec.Resources.Memory)
	if err != nil {
		return Request{}, fmt.Errorf("spec.resources.memory: %w", err)
	}
	r := Request{
		VCPUs:     int(vcpus),
		MemoryMiB: int64(mem),
		Policy:    m.Spec.TopologyPolicy(),
		Devices:   m.Spec.Devices,
		Seed:      m.Metadata.UID,
	}
	if r.Seed == "" {
		r.Seed = m.Namespace() + "/" + m.Metadata.Name
	}
	if m.Spec.Topology != nil {
		r.HugepageSize = m.Spec.Topology.HugepageSize
	}
	return r, nil
}

// BuildGraph is node's NodeTopology minus what every other live Machine on
// it holds: pinned CPUs (allocatedCpuSet), NUMA memory and hugepages
// (topologyAllocation) and devices. The functions of an SR-IOV device share
// it: see functions and SharedGPU.
func BuildGraph(nt model.NodeTopology, node model.Node, machines []model.Machine, self model.Machine) Graph {
	pinnable, _ := model.ParseCPUList(node.Metadata.Labels[model.PinnableCPUsLabel])
	pinnableSet := map[uint32]bool{}
	for _, c := range pinnable {
		pinnableSet[c] = true
	}
	usedCPU := map[uint32]bool{}
	usedMem := map[int]int64{}
	usedPages := map[int]map[string]int64{}
	usedBDF := map[string]bool{}
	instances := map[string]bool{}
	mdevParent := map[string]bool{}
	for _, p := range nt.Status.MediatedDevices {
		mdevParent[p.Parent] = true
		for _, u := range p.Instances {
			instances[strings.ToLower(u)] = true
		}
	}
	pendingMiB := map[string]int64{}
	pending := map[string]map[string]int{}
	var notCreated []model.AllocatedDevice
	for _, o := range machines {
		if o.Spec.NodeName != node.Metadata.Name || o.Metadata.DeletionTimestamp != nil {
			continue
		}
		if o.Namespace() == self.Namespace() && o.Metadata.Name == self.Metadata.Name {
			continue
		}
		for _, c := range o.Spec.Resources.AllocatedCPUSet {
			usedCPU[c] = true
		}
		a := o.Spec.TopologyAllocation
		if a == nil {
			continue
		}
		size := ""
		if o.Spec.Topology != nil {
			size = o.Spec.Topology.HugepageSize
		}
		for _, n := range a.NUMANodes {
			if size != "" && n.Hugepages > 0 {
				if usedPages[n.ID] == nil {
					usedPages[n.ID] = map[string]int64{}
				}
				usedPages[n.ID][size] += n.Hugepages
				continue
			}
			usedMem[n.ID] += n.MemoryMiB
		}
		for _, d := range a.Devices {
			if !d.Mediated() {
				usedBDF[d.BDF] = true
				continue
			}
			if instances[strings.ToLower(d.UUID)] {
				continue
			}
			notCreated = append(notCreated, d)
			pendingMiB[d.Parent] += d.FramebufferMiB
			if pending[d.Parent] == nil {
				pending[d.Parent] = map[string]int{}
			}
			pending[d.Parent][d.Profile]++
		}
	}

	g := Graph{Binding: nt.Status.NUMABinding}
	for _, n := range nt.Status.NUMANodes {
		cpus, _ := model.ParseCPUList(n.CPUs)
		free := []uint32{}
		for _, c := range cpus {
			if pinnableSet[c] && !usedCPU[c] {
				free = append(free, c)
			}
		}
		pages := map[string]int64{}
		for _, hp := range n.Hugepages {
			pages[hp.Size] = hp.Total - usedPages[n.ID][hp.Size]
		}
		g.NUMANodes = append(g.NUMANodes, NUMANode{
			ID:            n.ID,
			FreeCPUs:      free,
			FreeMemoryMiB: n.MemoryMiB - usedMem[n.ID],
			FreeHugepages: pages,
		})
	}
	sort.Slice(g.NUMANodes, func(i, j int) bool { return g.NUMANodes[i].ID < g.NUMANodes[j].ID })
	numaOf := func(n *int) int {
		switch {
		case n != nil:
			return *n
		case len(g.NUMANodes) == 1:
			return g.NUMANodes[0].ID
		}
		return -1
	}
	// lost are PFs whose VFs cannot be used: held whole, or Unhealthy.
	// busy are PFs that cannot go to a guest whole: a VF of theirs is held,
	// or runs a vGPU host driver that lives on the PF.
	fn := functionsOf(nt)
	lost, busy := map[string]bool{}, map[string]bool{}
	for _, d := range nt.Status.Devices {
		if fn.hasVF[d.BDF] && (d.Allocated || usedBDF[d.BDF] || d.Health == model.DeviceUnhealthy) {
			lost[d.BDF] = true
		}
		if d.PhysFn != "" && (d.Allocated || usedBDF[d.BDF] || mdevParent[d.BDF] || pending[d.BDF] != nil) {
			busy[d.PhysFn] = true
		}
	}
	// A vGPU parent runs the vendor's host driver, so it cannot also go
	// to a guest whole.
	for _, d := range nt.Status.Devices {
		if !d.Allocatable || d.Allocated || usedBDF[d.BDF] || d.Health == model.DeviceUnhealthy || mdevParent[d.BDF] {
			continue
		}
		if lost[d.PhysFn] || busy[d.BDF] {
			continue
		}
		g.Devices = append(g.Devices, Device{TopologyDevice: d, NUMA: numaOf(d.NUMANode)})
	}
	sort.Slice(g.Devices, func(i, j int) bool { return g.Devices[i].BDF < g.Devices[j].BDF })
	shared := sharedGPUs(nt, fn, node.Metadata.Name, machines, notCreated)
	for _, p := range nt.Status.MediatedDevices {
		pf := fn.gpu(p.Parent)
		if !p.Allocatable || p.Health == model.DeviceUnhealthy || lost[pf] {
			continue
		}
		g.Mediated = append(g.Mediated, MediatedParent{
			TopologyMediatedParent: p, NUMA: numaOf(p.NUMANode),
			PendingMiB: pendingMiB[p.Parent], Pending: pending[p.Parent], GPU: shared[pf],
		})
	}
	sort.Slice(g.Mediated, func(i, j int) bool { return g.Mediated[i].Parent < g.Mediated[j].Parent })
	return g
}

// NodesForBDFs maps device BDFs to their NUMA nodes in nt; unknown or
// NUMA-less devices are skipped.
func NodesForBDFs(nt model.NodeTopology, bdfs []string) []int {
	want := map[string]bool{}
	for _, b := range bdfs {
		want[strings.ToLower(b)] = true
	}
	seen := map[int]bool{}
	var out []int
	for _, d := range nt.Status.Devices {
		if want[strings.ToLower(d.BDF)] && d.NUMANode != nil && !seen[*d.NUMANode] {
			seen[*d.NUMANode] = true
			out = append(out, *d.NUMANode)
		}
	}
	sort.Ints(out)
	return out
}

// Locality scores, highest first.
const (
	scoreOneNode    = 100
	scoreTwoNodes   = 70
	scoreManyNodes  = 40
	scoreNotLocal   = 20
	scoreNoNUMAPlan = 50
)

// Allocate places r on g. It returns the allocation and a locality score
// (0-100), or a reason when nothing fits. Device requests are filled one at
// a time, lowest address first; only when that leaves r unplaced are they
// searched jointly (see placeJointly). Mediated devices get UUIDs
// derived from r.Seed, so placing the same Machine again names the same
// instances.
func Allocate(g Graph, r Request) (Allocation, int, string) {
	a, score, reason := place(g, r)
	if reason != "" {
		return a, score, reason
	}
	nth := map[string]int{}
	for i, d := range a.Devices {
		if d.Profile == "" {
			continue
		}
		a.Devices[i].UUID = MediatedUUID(r.Seed, d.Name, nth[d.Name])
		nth[d.Name]++
	}
	return a, score, ""
}

// MediatedUUID is the name-based (version 5 layout) UUID of the n-th
// instance of device request name for seed.
func MediatedUUID(seed, name string, n int) string {
	h := sha1.Sum([]byte(fmt.Sprintf("kairon-mdev\x00%s\x00%s\x00%d", seed, name, n)))
	h[6] = h[6]&0x0f | 0x50
	h[8] = h[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

func place(g Graph, r Request) (Allocation, int, string) {
	a, score, reason := placeWith(g, r, func(allowed map[int]bool) ([]model.AllocatedDevice, string) {
		return pickDevices(g, r.Devices, allowed)
	})
	// One request on its own is filled completely by pickDevices.
	if reason == "" || len(r.Devices) < 2 {
		return a, score, reason
	}
	return placeJointly(g, r, reason)
}

// placeJointly places a Machine that filling its device requests one at a
// time could not, searching for devices that satisfy all of them together.
// reason is why that failed; it stays the answer when there is no
// assignment, with a note when the search gave up before knowing that.
func placeJointly(g Graph, r Request, reason string) (Allocation, int, string) {
	var anywhere, local searcher
	reqs := rootedFirst(r.Devices)
	devs, found := anywhere.search(g, reqs, nil)
	if !found && !anywhere.exhausted {
		return Allocation{}, 0, reason
	}
	a, score, jointReason := placeWith(g, r, func(allowed map[int]bool) ([]model.AllocatedDevice, string) {
		if allowed == nil {
			if found {
				return devs, ""
			}
			return nil, reason
		}
		if d, ok := local.search(g, reqs, allowed); ok {
			return d, ""
		}
		return nil, reason
	})
	if jointReason == "" {
		return a, score, ""
	}
	if anywhere.exhausted || local.exhausted {
		reason += searchLimitReason()
	}
	return Allocation{}, 0, reason
}

// picker chooses every device request's devices on the allowed NUMA nodes
// (nil: anywhere), or says why it cannot.
type picker func(allowed map[int]bool) ([]model.AllocatedDevice, string)

// placeWith chooses NUMA nodes, CPUs and memory for r, with pick for its
// devices.
func placeWith(g Graph, r Request, pick picker) (Allocation, int, string) {
	hard := r.Policy == model.TopologyPolicyRestricted || r.Policy == model.TopologyPolicySingleNUMANode
	if hard && !g.Binding {
		return Allocation{}, 0, "the node's FluxVM cannot bind guest NUMA memory"
	}
	if r.Policy == model.TopologyPolicyNone || r.Policy == "" {
		devs, reason := pick(nil)
		if reason != "" {
			return Allocation{}, 0, reason
		}
		return Allocation{Devices: devs}, scoreNoNUMAPlan, ""
	}
	if len(g.NUMANodes) == 0 {
		return Allocation{}, 0, "NodeTopology has no NUMA nodes"
	}
	if p := hugepageMiB(r.HugepageSize); p > 0 && r.MemoryMiB%p != 0 {
		return Allocation{}, 0, fmt.Sprintf("memory %dMiB is not a multiple of the %s hugepage size", r.MemoryMiB, r.HugepageSize)
	}

	var sizes []int
	switch r.Policy {
	case model.TopologyPolicySingleNUMANode:
		sizes = []int{1}
	case model.TopologyPolicyRestricted:
		sizes = []int{1, 2}
	default:
		sizes = []int{1, 2, len(g.NUMANodes)}
	}
	var singleReasons []string
	tried := map[int]bool{}
	for _, size := range sizes {
		if size > len(g.NUMANodes) || tried[size] {
			continue
		}
		tried[size] = true
		var best *Allocation
		bestSlack := 0
		for _, combo := range combinations(len(g.NUMANodes), size) {
			a, slack, reason := tryNodes(g, r, combo, true, pick)
			if reason != "" {
				if size == 1 {
					singleReasons = append(singleReasons, fmt.Sprintf("numa%d: %s", g.NUMANodes[combo[0]].ID, reason))
				}
				continue
			}
			if best == nil || slack < bestSlack {
				a := a
				best, bestSlack = &a, slack
			}
		}
		if best != nil {
			switch size {
			case 1:
				return *best, scoreOneNode, ""
			case 2:
				return *best, scoreTwoNodes, ""
			default:
				return *best, scoreManyNodes, ""
			}
		}
	}
	if r.Policy == model.TopologyPolicyBestEffort {
		all := combinations(len(g.NUMANodes), len(g.NUMANodes))[0]
		a, _, reason := tryNodes(g, r, all, false, pick)
		if reason != "" {
			return Allocation{}, 0, reason
		}
		return a, scoreNotLocal, ""
	}
	if r.Policy == model.TopologyPolicySingleNUMANode {
		return Allocation{}, 0, "no single NUMA node fits (" + strings.Join(singleReasons, "; ") + ")"
	}
	return Allocation{}, 0, "no set of one or two NUMA nodes fits (" + strings.Join(singleReasons, "; ") + ")"
}

// AllocateShape places an already-running guest NUMA layout on g for live
// migration: each guest node keeps its CPU count and memory and gets its
// own host NUMA node, the lowest-numbered one with room. Devices are not
// placed (VFIO devices cannot live-migrate).
func AllocateShape(g Graph, shape []model.AllocatedNUMANode, hugepageSize string) (Allocation, string) {
	if !g.Binding {
		return Allocation{}, "the node's FluxVM cannot bind guest NUMA memory"
	}
	used := map[int]bool{}
	var a Allocation
	for gi, s := range shape {
		cpus, err := model.ParseCPUList(s.CPUs)
		if err != nil {
			return Allocation{}, fmt.Sprintf("guest node %d: %v", gi, err)
		}
		placed := false
		for i, n := range g.NUMANodes {
			if used[i] || len(n.FreeCPUs) < len(cpus) {
				continue
			}
			if hugepageSize != "" && s.Hugepages > 0 {
				if n.FreeHugepages[hugepageSize] < s.Hugepages {
					continue
				}
			} else if n.FreeMemoryMiB < s.MemoryMiB {
				continue
			}
			used[i] = true
			take := n.FreeCPUs[:len(cpus)]
			a.CPUs = append(a.CPUs, take...)
			a.NUMANodes = append(a.NUMANodes, model.AllocatedNUMANode{
				ID: n.ID, CPUs: model.FormatCPUList(take), MemoryMiB: s.MemoryMiB, Hugepages: s.Hugepages,
			})
			placed = true
			break
		}
		if !placed {
			return Allocation{}, fmt.Sprintf("no free NUMA node has %d CPUs and %dMiB for guest node %d", len(cpus), s.MemoryMiB, gi)
		}
	}
	sort.Slice(a.CPUs, func(i, j int) bool { return a.CPUs[i] < a.CPUs[j] })
	return a, ""
}

// combinations lists every size-k subset of 0..n-1 in lexicographic order.
func combinations(n, k int) [][]int {
	var out [][]int
	cur := make([]int, 0, k)
	var rec func(start int)
	rec = func(start int) {
		if len(cur) == k {
			out = append(out, append([]int(nil), cur...))
			return
		}
		for i := start; i <= n-(k-len(cur)); i++ {
			cur = append(cur, i)
			rec(i + 1)
			cur = cur[:len(cur)-1]
		}
	}
	rec(0)
	return out
}

// tryNodes fits r onto the NUMA nodes at indexes combo. slack is the free
// CPUs left on those nodes, for best-fit packing.
func tryNodes(g Graph, r Request, combo []int, local bool, pick picker) (Allocation, int, string) {
	inSet := map[int]bool{}
	for _, i := range combo {
		inSet[g.NUMANodes[i].ID] = true
	}
	if local {
		for _, id := range r.RequiredNUMA {
			if !inSet[id] {
				return Allocation{}, 0, fmt.Sprintf("a DRA device is on NUMA node %d", id)
			}
		}
	}

	shares, reason := splitCPUs(g, combo, r.VCPUs)
	if reason != "" {
		return Allocation{}, 0, reason
	}
	page := hugepageMiB(r.HugepageSize)
	var a Allocation
	var assigned int64
	slack := 0
	for k, i := range combo {
		n := g.NUMANodes[i]
		mem := r.MemoryMiB * int64(shares[k]) / int64(r.VCPUs)
		if page > 0 {
			mem -= mem % page
		}
		if k == len(combo)-1 {
			mem = r.MemoryMiB - assigned
		}
		assigned += mem
		an := model.AllocatedNUMANode{ID: n.ID, MemoryMiB: mem}
		if page > 0 {
			an.Hugepages = mem / page
			if free := n.FreeHugepages[r.HugepageSize]; an.Hugepages > free {
				return Allocation{}, 0, fmt.Sprintf("needs %d %s hugepages, %d free", an.Hugepages, r.HugepageSize, free)
			}
		} else if mem > n.FreeMemoryMiB {
			return Allocation{}, 0, fmt.Sprintf("needs %dMiB memory, %dMiB free", mem, n.FreeMemoryMiB)
		}
		cpus := n.FreeCPUs[:shares[k]]
		an.CPUs = model.FormatCPUList(cpus)
		a.CPUs = append(a.CPUs, cpus...)
		a.NUMANodes = append(a.NUMANodes, an)
		slack += len(n.FreeCPUs) - shares[k]
	}
	sort.Slice(a.CPUs, func(i, j int) bool { return a.CPUs[i] < a.CPUs[j] })

	var allowed map[int]bool
	if local {
		allowed = inSet
	}
	devs, reason := pick(allowed)
	if reason != "" {
		return Allocation{}, 0, reason
	}
	a.Devices = devs
	return a, slack, ""
}

// splitCPUs spreads vcpus over the nodes at combo as evenly as their free
// CPUs allow, at least one per node.
func splitCPUs(g Graph, combo []int, vcpus int) ([]int, string) {
	free := 0
	for _, i := range combo {
		free += len(g.NUMANodes[i].FreeCPUs)
	}
	if free < vcpus {
		return nil, fmt.Sprintf("%d free pinnable CPUs, needs %d", free, vcpus)
	}
	if vcpus < len(combo) {
		return nil, fmt.Sprintf("%d vCPUs cannot span %d NUMA nodes", vcpus, len(combo))
	}
	shares := make([]int, len(combo))
	for k := range shares {
		shares[k] = vcpus / len(combo)
		if k < vcpus%len(combo) {
			shares[k]++
		}
	}
	over := 0
	for k, i := range combo {
		if c := len(g.NUMANodes[i].FreeCPUs); shares[k] > c {
			over += shares[k] - c
			shares[k] = c
		}
	}
	for k, i := range combo {
		if over == 0 {
			break
		}
		room := len(g.NUMANodes[i].FreeCPUs) - shares[k]
		if room > over {
			room = over
		}
		shares[k] += room
		over -= room
	}
	for _, s := range shares {
		if s == 0 {
			return nil, fmt.Sprintf("%d vCPUs cannot span %d NUMA nodes", vcpus, len(combo))
		}
	}
	return shares, ""
}

func matches(d Device, req model.MachineDevice, minMiB uint64) bool {
	if d.Class != req.Class {
		return false
	}
	if req.VirtualFunction != (d.PhysFn != "") {
		return false
	}
	if req.Vendor != "" && !strings.EqualFold(d.Vendor, model.PCIVendorID(req.Vendor)) {
		return false
	}
	if req.Model != "" && !strings.EqualFold(d.Device, req.Model) {
		return false
	}
	if minMiB > 0 && uint64(d.VRAMGiB)*1024 < minMiB {
		return false
	}
	return true
}

func describe(req model.MachineDevice) string {
	s := fmt.Sprintf("%d %s", req.DeviceCount(), req.Class)
	if req.VirtualFunction {
		s += " VF"
	}
	if req.Profile != "" {
		s += " profile " + req.Profile
	}
	if req.Vendor != "" {
		s += " vendor " + req.Vendor
	}
	if req.Model != "" {
		s += " model " + req.Model
	}
	if req.MinMemory != "" {
		s += " with " + req.MinMemory
	}
	return s
}

// usage is what one allocation has picked so far: whole devices by BDF, the
// PFs of the VFs among them, and mediated instances by parent and type ID and,
// on SR-IOV GPUs, by physical function and type ID.
type usage struct {
	bdf  map[string]bool
	vfOf map[string]bool
	mdev map[string]map[string]int
	gpu  map[string]map[string]int
}

func newUsage() *usage {
	return &usage{bdf: map[string]bool{}, vfOf: map[string]bool{}, mdev: map[string]map[string]int{}, gpu: map[string]map[string]int{}}
}

func addCount(m map[string]map[string]int, key, typeID string, n int) {
	if m[key] == nil {
		m[key] = map[string]int{}
	}
	m[key][typeID] += n
}

// taken says whether d is gone: picked itself, or the other end of a picked
// PF or VF.
func (u *usage) taken(d Device) bool {
	return u.bdf[d.BDF] || u.vfOf[d.BDF] || (d.PhysFn != "" && u.bdf[d.PhysFn])
}

func (u *usage) takeWhole(d Device) {
	u.bdf[d.BDF] = true
	if d.PhysFn != "" {
		u.vfOf[d.PhysFn] = true
	}
}

// room is how many more instances of t parent p can give next to u.
func (u *usage) room(p MediatedParent, t model.TopologyMediatedType) int {
	var gpu map[string]int
	if p.GPU != nil {
		gpu = u.gpu[p.GPU.PhysFn]
	}
	return p.room(t, u.mdev[p.Parent], gpu)
}

func (u *usage) take(p MediatedParent, typeID string, n int) {
	addCount(u.mdev, p.Parent, typeID, n)
	if p.GPU != nil {
		addCount(u.gpu, p.GPU.PhysFn, typeID, n)
	}
}

func (u *usage) merge(o *usage) {
	maps.Copy(u.bdf, o.bdf)
	maps.Copy(u.vfOf, o.vfOf)
	for to, from := range map[*map[string]map[string]int]map[string]map[string]int{&u.mdev: o.mdev, &u.gpu: o.gpu} {
		for key, types := range from {
			for id, n := range types {
				addCount(*to, key, id, n)
			}
		}
	}
}

func (u *usage) clone() *usage {
	c := newUsage()
	c.merge(u)
	return c
}

// pickDevices chooses devices for every request, lowest BDF first. allowed
// limits devices to those NUMA nodes (nil: anywhere). Requests with
// samePcieRoot all share one root.
func pickDevices(g Graph, reqs []model.MachineDevice, allowed map[int]bool) ([]model.AllocatedDevice, string) {
	if len(reqs) == 0 {
		return nil, ""
	}
	ordered := rootedFirst(reqs)
	n := 0
	for n < len(ordered) && ordered[n].Aligned(model.AlignSamePCIeRoot) {
		n++
	}
	rooted, rest := ordered[:n], ordered[n:]
	used := newUsage()
	var out []model.AllocatedDevice
	if len(rooted) > 0 {
		found := false
		for _, root := range rootNames(g) {
			tryUsed := newUsage()
			var picked []model.AllocatedDevice
			ok := true
			for _, req := range rooted {
				p, reason := pickOne(g, req, allowed, root, tryUsed)
				if reason != "" {
					ok = false
					break
				}
				picked = append(picked, p...)
			}
			if ok {
				used.merge(tryUsed)
				out = append(out, picked...)
				found = true
				break
			}
		}
		if !found {
			parts := make([]string, 0, len(rooted))
			for _, r := range rooted {
				parts = append(parts, describe(r))
			}
			return nil, "no PCIe root has " + strings.Join(parts, " and ") + " free" + localSuffix(allowed)
		}
	}
	for _, req := range rest {
		p, reason := pickOne(g, req, allowed, "", used)
		if reason != "" {
			return nil, reason
		}
		out = append(out, p...)
	}
	return out, ""
}

// rootedFirst orders requests as they are filled: the samePcieRoot ones,
// then the rest.
func rootedFirst(reqs []model.MachineDevice) []model.MachineDevice {
	out := slices.Clone(reqs)
	slices.SortStableFunc(out, func(a, b model.MachineDevice) int {
		switch ar, br := a.Aligned(model.AlignSamePCIeRoot), b.Aligned(model.AlignSamePCIeRoot); {
		case ar == br:
			return 0
		case ar:
			return -1
		}
		return 1
	})
	return out
}

// rootNames lists the PCIe roots g's devices and vGPU parents are on.
func rootNames(g Graph) []string {
	out := make([]string, 0, len(g.Devices)+len(g.Mediated))
	for _, d := range g.Devices {
		out = append(out, d.root())
	}
	for _, p := range g.Mediated {
		out = append(out, p.root())
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func localSuffix(allowed map[int]bool) string {
	if allowed == nil {
		return ""
	}
	return " on the chosen NUMA nodes"
}

func minMemoryMiB(req model.MachineDevice) uint64 {
	if req.MinMemory == "" {
		return 0
	}
	mib, _ := model.ParseMemoryMiB(req.MinMemory)
	return mib
}

// pickOne picks req.Count devices for one request, optionally under one
// PCIe root, all on one NUMA node when sameNuma is set.
func pickOne(g Graph, req model.MachineDevice, allowed map[int]bool, root string, used *usage) ([]model.AllocatedDevice, string) {
	if req.Profile != "" {
		return pickMediated(g, req, allowed, root, used)
	}
	minMiB := minMemoryMiB(req)
	var cands []Device
	for _, d := range g.Devices {
		if used.taken(d) || !matches(d, req, minMiB) {
			continue
		}
		if root != "" && d.root() != root {
			continue
		}
		if allowed != nil && !allowed[d.NUMA] {
			continue
		}
		cands = append(cands, d)
	}
	need := req.DeviceCount()
	if req.Aligned(model.AlignSameNUMA) {
		byNode := map[int][]Device{}
		var ids []int
		for _, d := range cands {
			if d.NUMA < 0 {
				continue
			}
			if _, ok := byNode[d.NUMA]; !ok {
				ids = append(ids, d.NUMA)
			}
			byNode[d.NUMA] = append(byNode[d.NUMA], d)
		}
		sort.Ints(ids)
		cands = nil
		for _, id := range ids {
			if len(byNode[id]) >= need {
				cands = byNode[id]
				break
			}
		}
	}
	if len(cands) < need {
		return nil, fmt.Sprintf("needs %s, %d free%s", describe(req), len(cands), localSuffix(allowed))
	}
	out := make([]model.AllocatedDevice, 0, need)
	for _, d := range cands[:need] {
		used.takeWhole(d)
		out = append(out, wholeDevice(req.Name, d))
	}
	return out, ""
}

func wholeDevice(name string, d Device) model.AllocatedDevice {
	ad := model.AllocatedDevice{Name: name, BDF: d.BDF, PCIeRoot: d.PCIeRoot}
	if d.NUMA >= 0 {
		n := d.NUMA
		ad.NUMANode = &n
	}
	return ad
}

func mediatedDevice(name string, p MediatedParent, t model.TopologyMediatedType) model.AllocatedDevice {
	ad := model.AllocatedDevice{
		Name: name, PCIeRoot: p.PCIeRoot,
		Parent: p.Parent, Profile: t.ID, FramebufferMiB: t.FramebufferMiB,
	}
	if p.PCI() {
		ad.BDF = p.Parent
	}
	if p.NUMA >= 0 {
		n := p.NUMA
		ad.NUMANode = &n
	}
	return ad
}

// mediatedType is the profile of p that req asks for.
func mediatedType(p MediatedParent, req model.MachineDevice) (model.TopologyMediatedType, bool) {
	if req.Profile == "" || p.Class != req.Class {
		return model.TopologyMediatedType{}, false
	}
	if req.Vendor != "" && !strings.EqualFold(p.Vendor, model.PCIVendorID(req.Vendor)) {
		return model.TopologyMediatedType{}, false
	}
	if req.Model != "" && !strings.EqualFold(p.Device, req.Model) {
		return model.TopologyMediatedType{}, false
	}
	minMiB := minMemoryMiB(req)
	for _, t := range p.Types {
		if t.Matches(req.Profile) && (minMiB == 0 || uint64(t.FramebufferMiB) >= minMiB) {
			return t, true
		}
	}
	return model.TopologyMediatedType{}, false
}

type mediatedCand struct {
	parent MediatedParent
	typ    model.TopologyMediatedType
}

// takeMediated takes up to need instances from cands next to used, filling
// each parent before the next, and reports how many each gave.
func takeMediated(cands []mediatedCand, used *usage, need int) (int, []int) {
	took, n := make([]int, len(cands)), 0
	for i, c := range cands {
		took[i] = min(used.room(c.parent, c.typ), need-n)
		used.take(c.parent, c.typ.ID, took[i])
		n += took[i]
	}
	return n, took
}

// pickMediated picks req.Count instances of req.Profile, filling the
// lowest-named parent before the next one.
func pickMediated(g Graph, req model.MachineDevice, allowed map[int]bool, root string, used *usage) ([]model.AllocatedDevice, string) {
	var cands []mediatedCand
	for _, p := range g.Mediated {
		t, ok := mediatedType(p, req)
		if !ok || (root != "" && p.root() != root) || (allowed != nil && !allowed[p.NUMA]) {
			continue
		}
		if used.room(p, t) > 0 {
			cands = append(cands, mediatedCand{parent: p, typ: t})
		}
	}
	// available is how many instances cs can give together, which on one
	// SR-IOV GPU is less than the sum of what each gives alone.
	available := func(cs []mediatedCand) int {
		n, _ := takeMediated(cs, used.clone(), math.MaxInt)
		return n
	}
	need := req.DeviceCount()
	if req.Aligned(model.AlignSameNUMA) {
		byNode := map[int][]mediatedCand{}
		var ids []int
		for _, c := range cands {
			if c.parent.NUMA < 0 {
				continue
			}
			if _, ok := byNode[c.parent.NUMA]; !ok {
				ids = append(ids, c.parent.NUMA)
			}
			byNode[c.parent.NUMA] = append(byNode[c.parent.NUMA], c)
		}
		sort.Ints(ids)
		cands = nil
		for _, id := range ids {
			if available(byNode[id]) >= need {
				cands = byNode[id]
				break
			}
		}
	}
	if free := available(cands); free < need {
		return nil, fmt.Sprintf("needs %s, %d free%s", describe(req), free, localSuffix(allowed))
	}
	_, took := takeMediated(cands, used, need)
	out := make([]model.AllocatedDevice, 0, need)
	for i, c := range cands {
		for range took[i] {
			out = append(out, mediatedDevice(req.Name, c.parent, c.typ))
		}
	}
	return out, ""
}

// DeviceCapacity is how many times reqs fit on g's free devices, up to
// limit, ignoring CPUs and memory. When fewer than limit fit, reason says
// what the next one lacks.
func DeviceCapacity(g Graph, reqs []model.MachineDevice, limit int) (int, string) {
	g.Devices, g.Mediated = slices.Clone(g.Devices), clonePending(g.Mediated)
	for n := 0; n < limit; n++ {
		alloc, _, reason := place(g, Request{Devices: reqs})
		if reason != "" {
			return n, reason
		}
		taken := map[string]bool{}
		for _, d := range alloc.Devices {
			if d.Profile == "" {
				taken[d.BDF] = true
				continue
			}
			for i := range g.Mediated {
				if p := &g.Mediated[i]; p.Parent == d.Parent {
					p.PendingMiB += d.FramebufferMiB
					p.Pending[d.Profile]++
					if p.GPU != nil {
						p.GPU.add(d.Profile, d.FramebufferMiB, 1)
					}
				}
			}
		}
		// A PF taken whole takes its VFs along, and a VF its PF.
		vfOf := map[string]bool{}
		for _, d := range g.Devices {
			if taken[d.BDF] && d.PhysFn != "" {
				vfOf[d.PhysFn] = true
			}
		}
		g.Devices = slices.DeleteFunc(slices.Clone(g.Devices), func(d Device) bool {
			return taken[d.BDF] || vfOf[d.BDF] || taken[d.PhysFn]
		})
		g.Mediated = slices.DeleteFunc(g.Mediated, func(p MediatedParent) bool {
			return p.GPU != nil && taken[p.GPU.PhysFn]
		})
	}
	return limit, ""
}

// VRAM is a node's GPU memory and the part Machines are allocated.
type VRAM struct {
	TotalMiB     int64
	AllocatedMiB int64
}

// VRAMUsage adds up nt's GPU memory: whole GPUs by their VRAM, vGPU parents
// by their reported VRAM or, when the host does not say, by what their
// existing instances use plus the largest free profile pool. The functions of
// one SR-IOV GPU count once, by the physical function's VRAM when known.
// Allocated is whole GPUs held by Machines on the node plus their vGPU
// framebuffers.
func VRAMUsage(nt model.NodeTopology, node string, machines []model.Machine) VRAM {
	whole := map[string]int64{}
	for _, d := range nt.Status.Devices {
		if d.Class == model.DeviceClassGPU {
			whole[d.BDF] = int64(d.VRAMGiB) * 1024
		}
	}
	existing := map[string]int64{}
	var v VRAM
	for _, o := range machines {
		if o.Spec.NodeName != node || o.Metadata.DeletionTimestamp != nil || o.Spec.TopologyAllocation == nil {
			continue
		}
		for _, d := range o.Spec.TopologyAllocation.Devices {
			if d.Mediated() {
				v.AllocatedMiB += d.FramebufferMiB
				existing[d.Parent+"/"+strings.ToLower(d.UUID)] = d.FramebufferMiB
				continue
			}
			v.AllocatedMiB += whole[d.BDF]
		}
	}
	// By physical GPU: a parent on its own, or an SR-IOV GPU's functions.
	fn := functionsOf(nt)
	type memory struct{ reported, proven, instances int64 }
	gpus := map[string]*memory{}
	for _, p := range nt.Status.MediatedDevices {
		key := fn.gpu(p.Parent)
		if key == "" {
			key = p.Parent
		}
		m := gpus[key]
		if m == nil {
			m = &memory{}
			gpus[key] = m
		}
		m.reported = max(m.reported, p.VRAMMiB)
		for _, t := range p.Types {
			m.proven = max(m.proven, int64(t.Available)*t.FramebufferMiB)
		}
		for _, u := range p.Instances {
			m.instances += existing[p.Parent+"/"+strings.ToLower(u)]
		}
	}
	for key, m := range gpus {
		total := m.reported
		if total == 0 || (fn.hasVF[key] && whole[key] > 0) {
			total = whole[key]
		}
		if total == 0 {
			total = m.proven + m.instances
		}
		v.TotalMiB += total
		delete(whole, key)
		for vf, pf := range fn.pf {
			if pf == key {
				delete(whole, vf)
			}
		}
	}
	for _, mib := range whole {
		v.TotalMiB += mib
	}
	return v
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agentplane

import (
	"fmt"
	"sort"
	"strings"

	"github.com/zyvorai/kairon/internal/model"
)

// GPUDevice is one whole GPU as a NodeTopology reports it. Free means a
// whole-device request could take it now: allowed, not held by a VM and
// not Unhealthy.
type GPUDevice struct {
	BDF           string   `json:"bdf"`
	Vendor        string   `json:"vendor,omitempty"`
	Device        string   `json:"device,omitempty"`
	Driver        string   `json:"driver,omitempty"`
	VRAMGiB       int      `json:"vramGiB,omitempty"`
	NUMANode      *int     `json:"numaNode,omitempty"`
	Allocatable   bool     `json:"allocatable"`
	Allocated     bool     `json:"allocated,omitempty"`
	Health        string   `json:"health,omitempty"`
	HealthReasons []string `json:"healthReasons,omitempty"`
	Free          bool     `json:"free"`
}

// GPUProfile is one vGPU or MIG profile of a mediated parent. Available
// is what FluxVM reports; instances that scheduled but unstarted Machines
// will take are not subtracted.
type GPUProfile struct {
	ID             string `json:"id"`
	Name           string `json:"name,omitempty"`
	Available      int    `json:"available"`
	FramebufferMiB int64  `json:"framebufferMiB,omitempty"`
	MIGSlices      int    `json:"migSlices,omitempty"`
	MIGMemoryGiB   int    `json:"migMemoryGiB,omitempty"`
}

// GPUParent is a vGPU-capable parent with its profiles.
type GPUParent struct {
	Parent        string       `json:"parent"`
	Vendor        string       `json:"vendor,omitempty"`
	Device        string       `json:"device,omitempty"`
	VRAMMiB       int64        `json:"vramMiB,omitempty"`
	Allocatable   bool         `json:"allocatable"`
	Health        string       `json:"health,omitempty"`
	HealthReasons []string     `json:"healthReasons,omitempty"`
	Instances     int          `json:"instances"`
	Profiles      []GPUProfile `json:"profiles,omitempty"`
}

// NodeGPUs is the GPU view of one node.
type NodeGPUs struct {
	Node    string      `json:"node"`
	Devices []GPUDevice `json:"devices,omitempty"`
	Parents []GPUParent `json:"mediatedParents,omitempty"`
}

// mediatedBDFs are PCI parents that create mediated devices; they are
// listed under mediatedParents, not as whole devices.
func mediatedBDFs(st model.NodeTopologyStatus) map[string]bool {
	out := map[string]bool{}
	for _, p := range st.MediatedDevices {
		if p.Class == model.DeviceClassGPU {
			out[p.Parent] = true
		}
	}
	return out
}

// ListGPUs reads GPUs out of NodeTopologies. Pure: no apiserver call.
// Nodes with no GPU are left out. Order is by node name.
func ListGPUs(topos []model.NodeTopology) []NodeGPUs {
	out := []NodeGPUs{}
	for _, nt := range topos {
		st := nt.Status
		skip := mediatedBDFs(st)
		n := NodeGPUs{Node: nt.Metadata.Name}
		for _, d := range st.Devices {
			if d.Class != model.DeviceClassGPU || skip[d.BDF] || d.PhysFn != "" {
				continue
			}
			n.Devices = append(n.Devices, GPUDevice{
				BDF: d.BDF, Vendor: d.Vendor, Device: d.Device, Driver: d.Driver, VRAMGiB: d.VRAMGiB,
				NUMANode: d.NUMANode, Allocatable: d.Allocatable, Allocated: d.Allocated,
				Health: d.Health, HealthReasons: d.HealthReasons,
				Free: d.Allocatable && !d.Allocated && d.Health != model.DeviceUnhealthy,
			})
		}
		for _, p := range st.MediatedDevices {
			if p.Class != model.DeviceClassGPU {
				continue
			}
			gp := GPUParent{
				Parent: p.Parent, Vendor: p.Vendor, Device: p.Device, VRAMMiB: p.VRAMMiB,
				Allocatable: p.Allocatable, Health: p.Health, HealthReasons: p.HealthReasons,
				Instances: len(p.Instances),
			}
			for _, t := range p.Types {
				gp.Profiles = append(gp.Profiles, GPUProfile{
					ID: t.ID, Name: t.Name, Available: t.Available, FramebufferMiB: t.FramebufferMiB,
					MIGSlices: t.MIGSlices, MIGMemoryGiB: t.MIGMemoryGiB,
				})
			}
			n.Parents = append(n.Parents, gp)
		}
		if len(n.Devices)+len(n.Parents) > 0 {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Node < out[j].Node })
	return out
}

// GPUHealthEntry is one GPU's health. Health and Reasons are copied from
// the NodeTopology. The topology has no ECC, AER or quarantine field of
// its own: AER and ECC are set only when a reason string mentions them,
// and Excluded means the scheduler will not hand the device out (Unhealthy
// or outside the node's allowlist).
type GPUHealthEntry struct {
	Node     string   `json:"node"`
	Device   string   `json:"device"`
	Kind     string   `json:"kind"` // "device" or "mediated-parent"
	Health   string   `json:"health,omitempty"`
	Reasons  []string `json:"reasons,omitempty"`
	AER      bool     `json:"aer,omitempty"`
	ECC      bool     `json:"ecc,omitempty"`
	Excluded bool     `json:"excluded"`
	Why      string   `json:"excludedBecause,omitempty"`
}

type GPUHealthReport struct {
	Entries   []GPUHealthEntry `json:"entries"`
	Unhealthy int              `json:"unhealthy"`
	Degraded  int              `json:"degraded"`
	Unknown   int              `json:"unknown"`
	Note      string           `json:"note"`
	Apply     bool             `json:"apply"`
}

func mentions(reasons []string, word string) bool {
	for _, r := range reasons {
		if strings.Contains(strings.ToLower(r), word) {
			return true
		}
	}
	return false
}

func healthEntry(node, dev, kind, health string, reasons []string, allocatable bool) GPUHealthEntry {
	e := GPUHealthEntry{Node: node, Device: dev, Kind: kind, Health: health, Reasons: reasons,
		AER: mentions(reasons, "aer"), ECC: mentions(reasons, "ecc")}
	switch {
	case health == model.DeviceUnhealthy:
		e.Excluded, e.Why = true, "Unhealthy: the scheduler never picks it"
	case !allocatable:
		e.Excluded, e.Why = true, "not in the node's allowlist"
	}
	return e
}

// GPUHealth reports health for every GPU in topos. A GPU whose health
// FluxVM did not report has empty Health and is counted as unknown.
func GPUHealth(topos []model.NodeTopology) GPUHealthReport {
	rep := GPUHealthReport{Entries: []GPUHealthEntry{},
		Note: "health and reasons come from FluxVM GET /v1/host/gpus/health via NodeTopology; aer and ecc are set only when a reason mentions them; the topology has no separate quarantine field"}
	for _, nt := range topos {
		node := nt.Metadata.Name
		skip := mediatedBDFs(nt.Status)
		for _, d := range nt.Status.Devices {
			if d.Class == model.DeviceClassGPU && !skip[d.BDF] && d.PhysFn == "" {
				rep.Entries = append(rep.Entries, healthEntry(node, d.BDF, "device", d.Health, d.HealthReasons, d.Allocatable))
			}
		}
		for _, p := range nt.Status.MediatedDevices {
			if p.Class == model.DeviceClassGPU {
				rep.Entries = append(rep.Entries, healthEntry(node, p.Parent, "mediated-parent", p.Health, p.HealthReasons, p.Allocatable))
			}
		}
	}
	sort.Slice(rep.Entries, func(i, j int) bool {
		a, b := rep.Entries[i], rep.Entries[j]
		if a.Node != b.Node {
			return a.Node < b.Node
		}
		return a.Device < b.Device
	})
	for _, e := range rep.Entries {
		switch e.Health {
		case model.DeviceUnhealthy:
			rep.Unhealthy++
		case model.DeviceDegraded:
			rep.Degraded++
		case "":
			rep.Unknown++
		}
	}
	return rep
}

// GPUNodeVerdict is why one node cannot serve a GPU request, or that it
// has enough candidates.
type GPUNodeVerdict struct {
	Node       string         `json:"node"`
	Candidates int            `json:"candidates"`
	Need       int            `json:"need"`
	Fits       bool           `json:"fits"`
	Excluded   map[string]int `json:"excluded,omitempty"`
}

type GPUPendingExplanation struct {
	Machine   string           `json:"machine"`
	Request   string           `json:"request"`
	Pending   bool             `json:"pending"`
	Summary   string           `json:"summary"`
	Scheduler []NodeFit        `json:"schedulerReasons,omitempty"`
	Nodes     []GPUNodeVerdict `json:"nodes,omitempty"`
	Hints     []string         `json:"hints,omitempty"`
	Apply     bool             `json:"apply"`
}

func describeGPUReq(r model.MachineDevice) string {
	s := fmt.Sprintf("%d gpu", r.DeviceCount())
	if r.Profile != "" {
		s += " profile " + r.Profile
	}
	if r.Vendor != "" {
		s += " vendor " + r.Vendor
	}
	if r.Model != "" {
		s += " model " + r.Model
	}
	if r.MinMemory != "" {
		s += " min " + r.MinMemory
	}
	return s
}

// ExplainGPUPending checks each GPU request of a Machine (spec.devices of
// class gpu) against every NodeTopology and counts what excluded devices.
// sched are the scheduler's own reasons, repeated as given. The filters
// mirror the scheduler's (class, vendor, model, VRAM, allowlist, held,
// Unhealthy, free profile instances) but it does not run the scheduler:
// NUMA alignment and other Machines' pending picks are not modeled, and
// each request is checked on its own.
func ExplainGPUPending(machine string, reqs []model.MachineDevice, topos []model.NodeTopology, sched []NodeFit) GPUPendingExplanation {
	ex := GPUPendingExplanation{Machine: machine, Scheduler: sched}
	var gpuReqs []model.MachineDevice
	for _, r := range reqs {
		if r.Class == model.DeviceClassGPU {
			gpuReqs = append(gpuReqs, r)
		}
	}
	if len(gpuReqs) == 0 {
		ex.Summary = machine + " requests no GPU device; use explain_pending"
		return ex
	}
	descs := make([]string, len(gpuReqs))
	for i, r := range gpuReqs {
		descs[i] = describeGPUReq(r)
	}
	ex.Request = strings.Join(descs, "; ")
	if len(topos) == 0 {
		ex.Pending = true
		ex.Summary = "no NodeTopology reported; kairon-node has not published a hardware graph"
		ex.Hints = []string{"check that kairon-node runs on the GPU hosts and FluxVM answers /v1/host/gpus/health"}
		return ex
	}
	tally := map[string]int{}
	anyFit := false
	for _, nt := range topos {
		// A node must satisfy every GPU request; report the first it fails.
		var failed *GPUNodeVerdict
		for _, r := range gpuReqs {
			if v := nodeVerdict(nt, r); !v.Fits {
				failed = &v
				break
			}
		}
		if failed == nil {
			anyFit = true
			ex.Nodes = append(ex.Nodes, GPUNodeVerdict{Node: nt.Metadata.Name, Fits: true})
			continue
		}
		ex.Nodes = append(ex.Nodes, *failed)
		for k, n := range failed.Excluded {
			tally[k] += n
		}
	}
	sort.Slice(ex.Nodes, func(i, j int) bool { return ex.Nodes[i].Node < ex.Nodes[j].Node })
	if anyFit {
		ex.Summary = "at least one node has enough free matching GPUs; if the Machine is still Pending, the block is outside GPU inventory (CPU, memory, NUMA policy, storage); read schedulerReasons"
		return ex
	}
	ex.Pending = true
	ex.Summary = fmt.Sprintf("%s is pending: no node has %s free", machine, ex.Request)
	keys := make([]string, 0, len(tally))
	for k := range tally {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ex.Hints = append(ex.Hints, fmt.Sprintf("%d device(s) excluded: %s", tally[k], k))
	}
	if tally["unhealthy"] > 0 {
		ex.Hints = append(ex.Hints, "run gpu_health; an Unhealthy GPU is excluded until FluxVM reports it healthy")
	}
	ex.Hints = append(ex.Hints, "do not widen the request or the allowlist to force a fit; ask an operator")
	return ex
}

func nodeVerdict(nt model.NodeTopology, r model.MachineDevice) GPUNodeVerdict {
	v := GPUNodeVerdict{Node: nt.Metadata.Name, Need: r.DeviceCount(), Excluded: map[string]int{}}
	st := nt.Status
	idMismatch := func(vendor, device string) string {
		if r.Vendor != "" && !strings.EqualFold(vendor, model.PCIVendorID(r.Vendor)) {
			return "vendor mismatch"
		}
		if r.Model != "" && !strings.EqualFold(device, r.Model) {
			return "model mismatch"
		}
		return ""
	}
	var minMiB uint64
	if r.MinMemory != "" {
		minMiB, _ = model.ParseMemoryMiB(r.MinMemory)
	}
	if r.Profile != "" {
		for _, p := range st.MediatedDevices {
			if p.Class != model.DeviceClassGPU {
				continue
			}
			if why := idMismatch(p.Vendor, p.Device); why != "" {
				v.Excluded[why]++
				continue
			}
			switch {
			case p.Health == model.DeviceUnhealthy:
				v.Excluded["unhealthy"]++
				continue
			case !p.Allocatable:
				v.Excluded["not in allowlist"]++
				continue
			}
			found := false
			for _, t := range p.Types {
				if !t.Matches(r.Profile) {
					continue
				}
				found = true
				switch {
				case minMiB > 0 && uint64(t.FramebufferMiB) < minMiB:
					v.Excluded["profile framebuffer below minMemory"]++
				case t.Available <= 0:
					v.Excluded["no free profile instances"]++
				default:
					v.Candidates += t.Available
				}
			}
			if !found {
				v.Excluded["profile not offered"]++
			}
		}
	} else {
		skip := mediatedBDFs(st)
		for _, d := range st.Devices {
			if d.Class != model.DeviceClassGPU || d.PhysFn != "" {
				continue
			}
			if skip[d.BDF] {
				v.Excluded["vGPU parent (request a profile)"]++
				continue
			}
			if why := idMismatch(d.Vendor, d.Device); why != "" {
				v.Excluded[why]++
				continue
			}
			switch {
			case minMiB > 0 && uint64(d.VRAMGiB)*1024 < minMiB:
				v.Excluded["VRAM below minMemory"]++
			case d.Health == model.DeviceUnhealthy:
				v.Excluded["unhealthy"]++
			case !d.Allocatable:
				v.Excluded["not in allowlist"]++
			case d.Allocated:
				v.Excluded["held by another VM"]++
			default:
				v.Candidates++
			}
		}
	}
	v.Fits = v.Candidates >= v.Need
	if len(v.Excluded) == 0 {
		v.Excluded = nil
	}
	return v
}

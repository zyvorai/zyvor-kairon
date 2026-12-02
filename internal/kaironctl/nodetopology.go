// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/topology"
)

func newNodeTopologyCmd() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "topology NODE",
		Short: "Show a node's NUMA nodes, devices and which Machines hold them",
		Long: `Prints the node's NodeTopology as a tree: each NUMA node with its CPUs,
memory and hugepages, the PCI devices attached to it, and the Machines whose
spec.topologyAllocation uses them. kairon-node publishes NodeTopology from
FluxVM's GET /v1/host/topology. Each NUMA node also shows the CPUs no Machine
holds (free cpus) and how many SR-IOV virtual functions sit on it. -o json|yaml
prints the NodeTopology object as stored.`,
		Example: `  $ kaironctl node topology worker-1
  $ kaironctl node topology worker-1 -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			kc, err := newKubeClient()
			if err != nil {
				return err
			}
			nt, err := kc.GetNodeTopology(cmd.Context(), args[0])
			if err != nil {
				return fmt.Errorf("NodeTopology %s: %w", args[0], err)
			}
			if output != "" {
				return printStructured(os.Stdout, nt, output)
			}
			machines, err := kc.ListMachines(cmd.Context())
			if err != nil {
				return err
			}
			printNodeTopology(os.Stdout, nt, machines)
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "output format: json|yaml (default: tree)")
	return cmd
}

// freeCPUsByNUMA returns, per NUMA node, the CPUs of the NodeTopology that no
// Machine's spec.topologyAllocation on that node holds. NodeTopology does not
// publish free CPUs itself, so this is derived from the Machines.
func freeCPUsByNUMA(nt model.NodeTopology, machines []model.Machine) map[int][]uint32 {
	held := map[int]map[uint32]bool{}
	for _, m := range machines {
		a := m.Spec.TopologyAllocation
		if m.Spec.NodeName != nt.Metadata.Name || a == nil {
			continue
		}
		for _, n := range a.NUMANodes {
			list, err := model.ParseCPUList(n.CPUs)
			if err != nil {
				continue
			}
			if held[n.ID] == nil {
				held[n.ID] = map[uint32]bool{}
			}
			for _, c := range list {
				held[n.ID][c] = true
			}
		}
	}
	out := make(map[int][]uint32, len(nt.Status.NUMANodes))
	for _, n := range nt.Status.NUMANodes {
		list, err := model.ParseCPUList(n.CPUs)
		if err != nil {
			continue
		}
		free := make([]uint32, 0, len(list))
		for _, c := range list {
			if !held[n.ID][c] {
				free = append(free, c)
			}
		}
		out[n.ID] = free
	}
	return out
}

// vfsByNUMA counts the SR-IOV virtual functions on each NUMA node; -1 keys
// the VFs with no known node.
func vfsByNUMA(nt model.NodeTopology) map[int]int {
	out := map[int]int{}
	for _, d := range nt.Status.Devices {
		if d.PhysFn == "" {
			continue
		}
		node := -1
		if d.NUMANode != nil {
			node = *d.NUMANode
		}
		out[node]++
	}
	return out
}

// vfNUMASummary renders vfsByNUMA as "0:4 1:2", "-" when there are none.
func vfNUMASummary(nt model.NodeTopology) string {
	by := vfsByNUMA(nt)
	if len(by) == 0 {
		return "-"
	}
	ids := make([]int, 0, len(by))
	for id := range by {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		if id < 0 {
			parts = append(parts, fmt.Sprintf("?:%d", by[id]))
			continue
		}
		parts = append(parts, fmt.Sprintf("%d:%d", id, by[id]))
	}
	return strings.Join(parts, " ")
}

// hugepageTotals sums free/total pages across NUMA nodes per page size,
// rendered "1Gi 12/16", "-" when the node reports none.
func hugepageTotals(nt model.NodeTopology) string {
	type pair struct{ free, total int64 }
	sums := map[string]pair{}
	for _, n := range nt.Status.NUMANodes {
		for _, h := range n.Hugepages {
			p := sums[h.Size]
			p.free += h.Free
			p.total += h.Total
			sums[h.Size] = p
		}
	}
	if len(sums) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(sums))
	for size, p := range sums {
		parts = append(parts, fmt.Sprintf("%s %d/%d", size, p.free, p.total))
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// printNodeTopologyTable is the `get nodetopologies` table. machines may be
// nil (FREE-CPUS then shows "-" because it is derived from them).
func printNodeTopologyTable(w io.Writer, items []model.NodeTopology, machines []model.Machine, machinesKnown bool) {
	_, _ = fmt.Fprintf(w, "NAME\tNUMA\tCPUS\tFREE-CPUS\tHUGEPAGES(FREE/TOTAL)\tDEVICES\tALLOCATABLE\tVFS(NUMA:N)\tBINDING\n")
	for _, t := range items {
		cpus, allocatable := 0, 0
		for _, n := range t.Status.NUMANodes {
			if list, err := model.ParseCPUList(n.CPUs); err == nil {
				cpus += len(list)
			}
		}
		for _, d := range t.Status.Devices {
			if d.Allocatable {
				allocatable++
			}
		}
		free := "-"
		if machinesKnown {
			n := 0
			for _, c := range freeCPUsByNUMA(t, machines) {
				n += len(c)
			}
			free = fmt.Sprint(n)
		}
		_, _ = fmt.Fprintf(w, "%s\t%d\t%d\t%s\t%s\t%d\t%d\t%s\t%t\n", t.Metadata.Name, len(t.Status.NUMANodes), cpus, free, hugepageTotals(t), len(t.Status.Devices), allocatable, vfNUMASummary(t), t.Status.NUMABinding)
	}
}

func printNodeTopology(w io.Writer, nt model.NodeTopology, machines []model.Machine) {
	cpuOwner := map[int][]string{}
	devOwner := map[string]string{}
	for _, m := range machines {
		a := m.Spec.TopologyAllocation
		if m.Spec.NodeName != nt.Metadata.Name || a == nil {
			continue
		}
		ref := m.Namespace() + "/" + m.Metadata.Name
		for _, n := range a.NUMANodes {
			cpuOwner[n.ID] = append(cpuOwner[n.ID], fmt.Sprintf("%s cpus=%s mem=%dMiB", ref, n.CPUs, n.MemoryMiB))
		}
		for _, d := range a.Devices {
			if d.Mediated() {
				devOwner[strings.ToLower(d.UUID)] = ref
				continue
			}
			devOwner[d.BDF] = ref
		}
	}
	binding := "no"
	if nt.Status.NUMABinding {
		binding = "yes"
	}
	_, _ = fmt.Fprintf(w, "%s (numa binding: %s)\n", nt.Metadata.Name, binding)
	byNUMA := map[int][]model.TopologyDevice{}
	var remote []model.TopologyDevice
	for _, d := range nt.Status.Devices {
		if d.NUMANode == nil {
			remote = append(remote, d)
			continue
		}
		byNUMA[*d.NUMANode] = append(byNUMA[*d.NUMANode], d)
	}
	free := freeCPUsByNUMA(nt, machines)
	vfs := vfsByNUMA(nt)
	for i, n := range nt.Status.NUMANodes {
		last := i == len(nt.Status.NUMANodes)-1 && len(remote) == 0
		branch, pad := treeBranch(last)
		vfNote := ""
		if vfs[n.ID] > 0 {
			vfNote = fmt.Sprintf("  vfs %d", vfs[n.ID])
		}
		freeList := model.FormatCPUList(free[n.ID])
		if freeList == "" {
			freeList = "none"
		}
		_, _ = fmt.Fprintf(w, "%snuma%d  cpus %s (free %s)  mem %dMiB (%dMiB free)%s%s\n", branch, n.ID, n.CPUs, freeList, n.MemoryMiB, n.FreeMemoryMiB, hugepageSummary(n.Hugepages), vfNote)
		var lines []string
		for _, d := range byNUMA[n.ID] {
			lines = append(lines, deviceLine(d, devOwner[d.BDF]))
		}
		for _, o := range cpuOwner[n.ID] {
			lines = append(lines, "machine "+o)
		}
		for j, l := range lines {
			b, _ := treeBranch(j == len(lines)-1)
			_, _ = fmt.Fprintf(w, "%s%s%s\n", pad, b, l)
		}
	}
	if len(remote) > 0 {
		_, _ = fmt.Fprintf(w, "└── no NUMA node\n")
		for j, d := range remote {
			b, _ := treeBranch(j == len(remote)-1)
			_, _ = fmt.Fprintf(w, "    %s%s\n", b, deviceLine(d, devOwner[d.BDF]))
		}
	}
	printMediated(w, nt, devOwner)
	if v := topology.VRAMUsage(nt, nt.Metadata.Name, machines); v.TotalMiB > 0 || v.AllocatedMiB > 0 {
		_, _ = fmt.Fprintf(w, "GPU memory: %dMiB allocated of %dMiB\n", v.AllocatedMiB, v.TotalMiB)
	}
}

func printMediated(w io.Writer, nt model.NodeTopology, owner map[string]string) {
	if len(nt.Status.MediatedDevices) == 0 {
		return
	}
	_, _ = fmt.Fprintln(w, "vGPU parents")
	for i, p := range nt.Status.MediatedDevices {
		branch, pad := treeBranch(i == len(nt.Status.MediatedDevices)-1)
		head := p.Parent
		if p.Vendor != "" {
			head += fmt.Sprintf(" %s:%s", p.Vendor, p.Device)
		} else {
			head += " (virtual)"
		}
		if p.VRAMMiB > 0 {
			head += fmt.Sprintf(" %dMiB", p.VRAMMiB)
		}
		head += healthSuffix(p.Health, p.HealthReasons)
		if !p.Allocatable {
			head += " [not in --mdev-parents]"
		}
		_, _ = fmt.Fprintf(w, "%s%s\n", branch, head)
		var lines []string
		for _, t := range p.Types {
			l := t.ID
			if t.Name != "" && t.Name != t.ID {
				l += fmt.Sprintf(" %q", t.Name)
			}
			if t.FramebufferMiB > 0 {
				l += fmt.Sprintf(" %dMiB", t.FramebufferMiB)
			}
			if t.MIGSlices > 0 {
				l += fmt.Sprintf(" MIG %d slices/%dGiB", t.MIGSlices, t.MIGMemoryGiB)
			}
			lines = append(lines, l+fmt.Sprintf(" available %d", t.Available))
		}
		for _, u := range p.Instances {
			l := "instance " + u
			if o := owner[strings.ToLower(u)]; o != "" {
				l += " -> " + o
			}
			lines = append(lines, l)
		}
		for j, l := range lines {
			b, _ := treeBranch(j == len(lines)-1)
			_, _ = fmt.Fprintf(w, "%s%s%s\n", pad, b, l)
		}
	}
}

func healthSuffix(h string, reasons []string) string {
	if h == "" || h == model.DeviceHealthy {
		return ""
	}
	if len(reasons) == 0 {
		return " [" + h + "]"
	}
	return " [" + h + ": " + strings.Join(reasons, "; ") + "]"
}

func treeBranch(last bool) (string, string) {
	if last {
		return "└── ", "    "
	}
	return "├── ", "│   "
}

func hugepageSummary(hp []model.TopologyHugepages) string {
	if len(hp) == 0 {
		return ""
	}
	parts := make([]string, 0, len(hp))
	for _, h := range hp {
		parts = append(parts, fmt.Sprintf("%s %d/%d free", h.Size, h.Free, h.Total))
	}
	sort.Strings(parts)
	return "  hugepages " + strings.Join(parts, ", ")
}

func deviceLine(d model.TopologyDevice, owner string) string {
	s := fmt.Sprintf("%s %s %s:%s root %s", d.Class, d.BDF, d.Vendor, d.Device, d.PCIeRoot)
	if d.PhysFn != "" {
		s += " vf-of " + d.PhysFn
	}
	if d.TotalVFs > 0 {
		s += fmt.Sprintf(" vfs %d", d.TotalVFs)
	}
	if d.VRAMGiB > 0 {
		s += fmt.Sprintf(" %dGiB", d.VRAMGiB)
	}
	s += healthSuffix(d.Health, d.HealthReasons)
	switch {
	case owner != "":
		s += " -> " + owner
	case d.Allocated:
		s += " [in use outside Kairon]"
	case !d.Allocatable:
		s += " [not in VFIO allowlist]"
	}
	return s
}

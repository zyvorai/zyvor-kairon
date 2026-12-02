// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

const telecomDoc = "docs/telecom-qualification.md"

// telecomNode is the slice of a Kubernetes Node the telecom checks read.
type telecomNode struct {
	Metadata struct {
		Name   string            `json:"name"`
		Labels map[string]string `json:"labels"`
	} `json:"metadata"`
}

// runTelecomChecks adds the opt-in `doctor --telecom` group. It reads only
// what the Kubernetes API already has: capable Nodes and their labels,
// NodeTopology objects and Machines. It cannot see the host kernel; with host
// set it also reads the node's host over ssh (telecomHostChecks).
func runTelecomChecks(ctx context.Context, kc *kube.Client, rep *doctorReport, host *telecomHostOpts) {
	var nl struct {
		Items []telecomNode `json:"items"`
	}
	path := "/api/v1/nodes?labelSelector=" + url.QueryEscape(model.CapableLabel+"=true")
	if err := kubeGetJSON(ctx, kc, path, &nl); err != nil {
		rep.add(doctorCheck{Name: "Telecom: nodes", Status: checkWarn, Detail: err.Error(),
			Hint: "the current identity cannot list nodes; check RBAC"})
		addTelecomLimits(rep, host)
		return
	}
	if len(nl.Items) == 0 {
		rep.add(doctorCheck{Name: "Telecom: nodes", Status: checkWarn, Detail: "no capable node to check",
			Hint: "kubectl label node <name> " + model.CapableLabel + "=true"})
		addTelecomLimits(rep, host)
		return
	}
	topos := map[string]model.NodeTopology{}
	if list, err := kc.ListNodeTopologies(ctx); err != nil {
		rep.add(doctorCheck{Name: "Telecom: NodeTopology", Status: checkWarn, Detail: err.Error(),
			Hint: "the NodeTopology CRD or read access is missing; check RBAC and kaironctl doctor CRDs"})
	} else {
		for _, t := range list {
			topos[t.Metadata.Name] = t
		}
	}
	machines, merr := kc.ListMachines(ctx)
	if merr != nil {
		rep.add(doctorCheck{Name: "Telecom: Machines", Status: checkWarn, Detail: merr.Error(),
			Hint: "the current identity cannot list Machines; check RBAC"})
	}
	sort.Slice(nl.Items, func(i, j int) bool { return nl.Items[i].Metadata.Name < nl.Items[j].Metadata.Name })
	for _, n := range nl.Items {
		var topo *model.NodeTopology
		if t, ok := topos[n.Metadata.Name]; ok {
			topo = &t
		}
		telecomNodeChecks(rep, n, topo, machines, merr == nil)
	}
	if host != nil {
		telecomHostFor(ctx, rep, nl.Items, host)
	}
	addTelecomLimits(rep, host)
}

// telecomHostOpts selects the host to read: Target is an ssh target or
// "local", Node the capable node it is (optional when only one exists).
type telecomHostOpts struct{ Target, Node string }

func addTelecomLimits(rep *doctorReport, host *telecomHostOpts) {
	if host != nil {
		return
	}
	rep.add(doctorCheck{Name: "Telecom: not checked", Status: checkInfo,
		Detail: "the API cannot show the kernel command line (isolcpus, nohz_full, IOMMU), a real-time kernel or PTP; verify those on the host or pass --node-ssh TARGET (or local)",
		Hint:   "see " + telecomDoc})
}

// telecomNodeChecks evaluates one capable node. topo is nil when no
// NodeTopology is published for it; machinesKnown is false when Machines
// could not be listed.
func telecomNodeChecks(rep *doctorReport, n telecomNode, topo *model.NodeTopology, machines []model.Machine, machinesKnown bool) {
	node := n.Metadata.Name
	name := func(aspect string) string { return "Telecom " + node + ": " + aspect }

	if topo == nil {
		rep.add(doctorCheck{Name: name("topology"), Status: checkFail, Detail: "no NodeTopology published",
			Hint: "kairon-node publishes it; check kaironctl logs node --node " + node + " and kaironctl get nodetopologies"})
		return
	}
	st := topo.Status
	if st.NUMABinding {
		rep.add(doctorCheck{Name: name("numaBinding"), Status: checkOK, Detail: "FluxVM binds guest memory and pins vCPUs"})
	} else {
		rep.add(doctorCheck{Name: name("numaBinding"), Status: checkFail, Detail: "numaBinding is false; the scheduler refuses topology policies here",
			Hint: "needs a FluxVM that reports NUMA binding (see docs/guides/machine-topology.md)"})
	}
	rep.add(doctorCheck{Name: name("NUMA nodes"), Status: checkInfo, Detail: fmt.Sprintf("%d NUMA node(s)", len(st.NUMANodes))})

	telecomPinnable(rep, name("pinnable CPUs"), n.Metadata.Labels, st.NUMANodes)
	telecomHugepages(rep, name("hugepages"), st.NUMANodes)
	telecomDevices(rep, name("devices"), st.Devices)

	if !machinesKnown {
		return
	}
	var users []string
	for _, m := range machines {
		onNode := m.Status.NodeName
		if onNode == "" {
			onNode = m.Spec.NodeName
		}
		if onNode == node && (len(m.Spec.Devices) > 0 || m.Spec.Topology != nil) {
			users = append(users, m.Metadata.Namespace+"/"+m.Metadata.Name)
		}
	}
	sort.Strings(users)
	detail := "no Machine uses spec.devices or spec.topology"
	if len(users) > 0 {
		detail = fmt.Sprintf("%d Machine(s) use spec.devices or spec.topology: %s", len(users), strings.Join(users, ", "))
	}
	rep.add(doctorCheck{Name: name("machines"), Status: checkInfo, Detail: detail})
}

func telecomPinnable(rep *doctorReport, name string, labels map[string]string, numa []model.TopologyNUMANode) {
	raw, ok := labels[model.PinnableCPUsLabel]
	if !ok {
		rep.add(doctorCheck{Name: name, Status: checkWarn, Detail: "label " + model.PinnableCPUsLabel + " is not set; spec.resources.cpuPinning cannot place here",
			Hint: "set the label or start kairon-node with --reserved-cpus (docs/guides/machine-cpu-pinning.md)"})
		return
	}
	cpus, err := model.ParseCPUList(raw)
	if err != nil {
		rep.add(doctorCheck{Name: name, Status: checkFail, Detail: fmt.Sprintf("label %s=%q does not parse: %v", model.PinnableCPUsLabel, raw, err),
			Hint: "use a CPU list such as 2-15 or the label form 2_3_4-8_20 (docs/guides/machine-cpu-pinning.md)"})
		return
	}
	if len(cpus) == 0 {
		rep.add(doctorCheck{Name: name, Status: checkWarn, Detail: "label is set but lists no CPU; nothing can be pinned",
			Hint: "docs/guides/machine-cpu-pinning.md"})
		return
	}
	owner := map[uint32]int{}
	for _, nn := range numa {
		list, err := model.ParseCPUList(nn.CPUs)
		if err != nil {
			continue
		}
		for _, c := range list {
			owner[c] = nn.ID
		}
	}
	perNUMA := map[int]int{}
	var outside []string
	for _, c := range cpus {
		if id, ok := owner[c]; ok {
			perNUMA[id]++
		} else {
			outside = append(outside, fmt.Sprint(c))
		}
	}
	ids := make([]int, 0, len(perNUMA))
	for id := range perNUMA {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, fmt.Sprintf("numa%d=%d", id, perNUMA[id]))
	}
	detail := fmt.Sprintf("%d pinnable CPU(s)", len(cpus))
	if len(parts) > 0 {
		detail += ": " + strings.Join(parts, " ")
	}
	if len(outside) > 0 {
		rep.add(doctorCheck{Name: name, Status: checkFail, Detail: detail + "; not on any NUMA node of this node's topology: " + strings.Join(outside, ","),
			Hint: "the label names CPUs the host does not have; fix the label or --reserved-cpus"})
		return
	}
	rep.add(doctorCheck{Name: name, Status: checkOK, Detail: detail})
}

func telecomHugepages(rep *doctorReport, name string, numa []model.TopologyNUMANode) {
	type pool struct{ total, free int64 }
	parts := make([]string, 0, len(numa))
	var total1Gi int64
	for _, nn := range numa {
		p := map[string]pool{}
		for _, h := range nn.Hugepages {
			cur := p[h.Size]
			cur.total += h.Total
			cur.free += h.Free
			p[h.Size] = cur
		}
		parts = append(parts, fmt.Sprintf("numa%d 2Mi %d/%d free, 1Gi %d/%d free", nn.ID,
			p["2Mi"].free, p["2Mi"].total, p["1Gi"].free, p["1Gi"].total))
		total1Gi += p["1Gi"].total
	}
	detail := strings.Join(parts, "; ")
	if len(numa) == 0 {
		detail = "no NUMA node reported"
	}
	if total1Gi == 0 {
		rep.add(doctorCheck{Name: name, Status: checkWarn, Detail: detail + "; no 1Gi pages",
			Hint: "telecom data planes usually need 1Gi pages; reserve them at boot (default_hugepagesz=1G hugepagesz=1G hugepages=N) or at runtime on each NUMA node"})
		return
	}
	rep.add(doctorCheck{Name: name, Status: checkOK, Detail: detail})
}

func telecomDevices(rep *doctorReport, name string, devs []model.TopologyDevice) {
	var vfs, nics, gpus, unknown int
	var unknownBDF []string
	for _, d := range devs {
		if !d.Allocatable {
			continue
		}
		switch {
		case d.PhysFn != "":
			vfs++
		case d.Class == model.DeviceClassNIC:
			nics++
		case d.Class == model.DeviceClassGPU:
			gpus++
		default:
			continue
		}
		if d.NUMANode == nil {
			unknown++
			unknownBDF = append(unknownBDF, d.BDF)
		}
	}
	detail := fmt.Sprintf("allocatable: %d SR-IOV VF(s), %d whole NIC(s), %d GPU(s)", vfs, nics, gpus)
	switch {
	case vfs+nics+gpus == 0:
		rep.add(doctorCheck{Name: name, Status: checkWarn, Detail: detail,
			Hint: "create VFs and list the devices in kairon-node --vfio-allowlist (docs/guides/machine-topology.md)"})
	case unknown > 0:
		sort.Strings(unknownBDF)
		rep.add(doctorCheck{Name: name, Status: checkWarn, Detail: fmt.Sprintf("%s; %d with an unknown NUMA node: %s", detail, unknown, strings.Join(unknownBDF, ", ")),
			Hint: "topology policies cannot place a device without a NUMA node; check the firmware/PCI numa_node value"})
	default:
		rep.add(doctorCheck{Name: name, Status: checkOK, Detail: detail})
	}
}

// telecomHostFor picks the node the --node-ssh host is and reads it.
func telecomHostFor(ctx context.Context, rep *doctorReport, nodes []telecomNode, host *telecomHostOpts) {
	var pick *telecomNode
	for i := range nodes {
		if host.Node == nodes[i].Metadata.Name || (host.Node == "" && len(nodes) == 1) {
			pick = &nodes[i]
		}
	}
	if pick == nil {
		detail := fmt.Sprintf("%d capable nodes and no --node to say which one %s is", len(nodes), host.Target)
		if host.Node != "" {
			detail = "node " + host.Node + " is not a capable node"
		}
		rep.add(doctorCheck{Name: "Telecom: host", Status: checkWarn, Detail: detail,
			Hint: "pass --node NAME with --node-ssh"})
		return
	}
	telecomHostChecks(ctx, rep, pick.Metadata.Name, pick.Metadata.Labels, newHostRunner(host.Target))
}

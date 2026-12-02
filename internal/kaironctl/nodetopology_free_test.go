// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func TestFreeCPUsAndVFSummary(t *testing.T) {
	zero, one := 0, 1
	nt := model.NodeTopology{Metadata: model.ObjectMeta{Name: "w1"}}
	nt.Status.NUMANodes = []model.TopologyNUMANode{
		{ID: 0, CPUs: "0-7", Hugepages: []model.TopologyHugepages{{Size: "1Gi", Total: 8, Free: 6}}},
		{ID: 1, CPUs: "8-15", Hugepages: []model.TopologyHugepages{{Size: "1Gi", Total: 8, Free: 8}, {Size: "2Mi", Total: 100, Free: 90}}},
	}
	nt.Status.Devices = []model.TopologyDevice{
		{BDF: "0000:3c:00.2", Class: "nic", NUMANode: &zero, PhysFn: "0000:3c:00.0"},
		{BDF: "0000:3c:00.3", Class: "nic", NUMANode: &zero, PhysFn: "0000:3c:00.0"},
		{BDF: "0000:5e:00.2", Class: "nic", NUMANode: &one, PhysFn: "0000:5e:00.0"},
		{BDF: "0000:3c:00.0", Class: "nic", NUMANode: &zero, TotalVFs: 8},
	}
	m := model.Machine{Metadata: model.ObjectMeta{Name: "du", Namespace: "ran"}}
	m.Spec.NodeName = "w1"
	m.Spec.TopologyAllocation = &model.TopologyAllocation{NUMANodes: []model.AllocatedNUMANode{{ID: 0, CPUs: "2-5", MemoryMiB: 1}}}
	other := m
	other.Spec.NodeName = "w2"
	other.Spec.TopologyAllocation = &model.TopologyAllocation{NUMANodes: []model.AllocatedNUMANode{{ID: 1, CPUs: "8-15"}}}

	free := freeCPUsByNUMA(nt, []model.Machine{m, other})
	if got := model.FormatCPUList(free[0]); got != "0-1,6-7" {
		t.Fatalf("numa0 free %q", got)
	}
	if got := model.FormatCPUList(free[1]); got != "8-15" {
		t.Fatalf("numa1 free %q (a Machine on another node must not count)", got)
	}
	if got := vfNUMASummary(nt); got != "0:2 1:1" {
		t.Fatalf("vf summary %q", got)
	}
	if got := hugepageTotals(nt); got != "1Gi 14/16,2Mi 90/100" {
		t.Fatalf("hugepages %q", got)
	}

	var b bytes.Buffer
	printNodeTopologyTable(&b, []model.NodeTopology{nt}, []model.Machine{m}, true)
	out := b.String()
	for _, want := range []string{"FREE-CPUS", "VFS(NUMA:N)", "w1\t2\t16\t12\t1Gi 14/16,2Mi 90/100\t4\t0\t0:2 1:1\tfalse"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	b.Reset()
	printNodeTopologyTable(&b, []model.NodeTopology{nt}, nil, false)
	if !strings.Contains(b.String(), "w1\t2\t16\t-\t") {
		t.Fatalf("free CPUs should be - without Machines:\n%s", b.String())
	}
	b.Reset()
	printNodeTopology(&b, nt, []model.Machine{m})
	if !strings.Contains(b.String(), "numa0  cpus 0-7 (free 0-1,6-7)") || !strings.Contains(b.String(), "vfs 2") {
		t.Fatalf("tree:\n%s", b.String())
	}
}

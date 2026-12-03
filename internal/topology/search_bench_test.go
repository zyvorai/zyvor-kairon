// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package topology

import (
	"fmt"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

// BenchmarkAllocate times one Allocate on one node: placed greedily, placed
// by the joint search, refused with proof, and refused at the search limit.
func BenchmarkAllocate(b *testing.B) {
	whole := func(n int) Graph {
		var g Graph
		for i := range n {
			g.Devices = append(g.Devices, Device{NUMA: i % 2, TopologyDevice: model.TopologyDevice{
				BDF: fmt.Sprintf("0000:%02x:00.0", i+1), Class: "gpu", PCIeRoot: fmt.Sprintf("r%d", i/4), VRAMGiB: 24 + 56*(i%2),
			}})
		}
		return g
	}
	anyAndLarge := func(large int) []model.MachineDevice {
		return []model.MachineDevice{{Name: "any", Class: "gpu", Count: 8}, {Name: "large", Class: "gpu", MinMemory: "80Gi", Count: large}}
	}
	aligned := make([]model.MachineDevice, 0, 8)
	for i := range 8 {
		d := model.MachineDevice{Name: fmt.Sprintf("d%d", i), Class: "gpu", Count: 2, Alignment: []string{model.AlignSameNUMA}}
		if i < 2 {
			d.Alignment = append(d.Alignment, model.AlignSamePCIeRoot)
		}
		if i%2 == 0 {
			d.MinMemory = "80Gi"
		}
		aligned = append(aligned, d)
	}
	hard16, hardReqs16 := hardGraph(16)
	hard40, hardReqs40 := hardGraph(40)
	numa := hard16
	numa.Binding = true
	for i := range 4 {
		numa.NUMANodes = append(numa.NUMANodes, NUMANode{ID: i, FreeCPUs: []uint32{uint32(i)}, FreeMemoryMiB: 4096})
	}
	for i := range numa.Mediated {
		numa.Mediated[i].NUMA = i % 4
	}
	cases := []struct {
		name string
		g    Graph
		r    Request
		want string // "" placed, else part of the reason
	}{
		{name: "greedy/16-gpus", g: whole(16), r: Request{Devices: anyAndLarge(0)[:1]}},
		{name: "joint/16-gpus", g: whole(16), r: Request{Devices: anyAndLarge(8)}},
		{name: "refused/16-gpus", g: whole(16), r: Request{Devices: anyAndLarge(9)}, want: "needs"},
		{name: "aligned/16-gpus-8-requests", g: whole(16), r: Request{Devices: aligned}},
		{name: "limit/16-parents", g: hard16, r: Request{Devices: hardReqs16}, want: "limit"},
		{name: "limit/40-parents", g: hard40, r: Request{Devices: hardReqs40}, want: "limit"},
		{name: "limit/best-effort-4-numa", g: numa, r: Request{Devices: hardReqs16, Policy: model.TopologyPolicyBestEffort, VCPUs: 4, MemoryMiB: 4096}, want: "limit"},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_, _, reason := Allocate(tc.g, tc.r)
				if (tc.want == "") != (reason == "") || !strings.Contains(reason, tc.want) {
					b.Fatalf("reason %q, want %q", reason, tc.want)
				}
			}
		})
	}
}

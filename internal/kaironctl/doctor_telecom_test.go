// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func fakeTelecomNode(name, pinnable string, hasLabel bool) telecomNode {
	var n telecomNode
	n.Metadata.Name = name
	n.Metadata.Labels = map[string]string{model.CapableLabel: "true"}
	if hasLabel {
		n.Metadata.Labels[model.PinnableCPUsLabel] = pinnable
	}
	return n
}

func intp(i int) *int { return &i }

func fakeTopo(binding bool, oneGi int64, devs []model.TopologyDevice) *model.NodeTopology {
	hp := func(total int64) []model.TopologyHugepages {
		return []model.TopologyHugepages{
			{Size: "2Mi", Total: 512, Free: 500},
			{Size: "1Gi", Total: total, Free: total},
		}
	}
	return &model.NodeTopology{
		Metadata: model.ObjectMeta{Name: "w1"},
		Status: model.NodeTopologyStatus{
			NUMABinding: binding,
			NUMANodes: []model.TopologyNUMANode{
				{ID: 0, CPUs: "0-7", Hugepages: hp(oneGi)},
				{ID: 1, CPUs: "8-15", Hugepages: hp(oneGi)},
			},
			Devices: devs,
		},
	}
}

func goodDevs() []model.TopologyDevice {
	return []model.TopologyDevice{
		{BDF: "0000:3b:00.2", Class: model.DeviceClassNIC, PhysFn: "0000:3b:00.0", NUMANode: intp(0), Allocatable: true},
		{BDF: "0000:3b:00.3", Class: model.DeviceClassNIC, PhysFn: "0000:3b:00.0", NUMANode: intp(0), Allocatable: true},
		{BDF: "0000:5e:00.0", Class: model.DeviceClassGPU, NUMANode: intp(1), Allocatable: true},
		{BDF: "0000:3b:00.4", Class: model.DeviceClassNIC, PhysFn: "0000:3b:00.0", Allocatable: false}, // not allowlisted: ignored
	}
}

func TestTelecomNodeChecks(t *testing.T) {
	telecomMachine := model.Machine{Metadata: model.ObjectMeta{Name: "upf", Namespace: "ns"}}
	telecomMachine.Status.NodeName = "w1"
	telecomMachine.Spec.Topology = &model.TopologySpec{Policy: model.TopologyPolicySingleNUMANode}

	tests := []struct {
		name      string
		node      telecomNode
		topo      *model.NodeTopology
		machines  []model.Machine
		want      map[string]checkStatus // aspect -> status
		wantInOut map[string]string      // aspect -> detail substring
	}{
		{
			name: "missing topology",
			node: fakeTelecomNode("w1", "2-15", true),
			topo: nil,
			want: map[string]checkStatus{"topology": checkFail},
		},
		{
			name: "no numa binding",
			node: fakeTelecomNode("w1", "2-15", true),
			topo: fakeTopo(false, 4, goodDevs()),
			want: map[string]checkStatus{"numaBinding": checkFail, "pinnable CPUs": checkOK},
		},
		{
			name: "label missing",
			node: fakeTelecomNode("w1", "", false),
			topo: fakeTopo(true, 4, goodDevs()),
			want: map[string]checkStatus{"pinnable CPUs": checkWarn},
		},
		{
			name: "bad label",
			node: fakeTelecomNode("w1", "2-x", true),
			topo: fakeTopo(true, 4, goodDevs()),
			want: map[string]checkStatus{"pinnable CPUs": checkFail},
		},
		{
			name:      "cpus outside any numa node",
			node:      fakeTelecomNode("w1", "2-7,40-41", true),
			topo:      fakeTopo(true, 4, goodDevs()),
			want:      map[string]checkStatus{"pinnable CPUs": checkFail},
			wantInOut: map[string]string{"pinnable CPUs": "40,41"},
		},
		{
			name: "no 1Gi pages",
			node: fakeTelecomNode("w1", "2-15", true),
			topo: fakeTopo(true, 0, goodDevs()),
			want: map[string]checkStatus{"hugepages": checkWarn, "numaBinding": checkOK},
		},
		{
			name: "no VFs",
			node: fakeTelecomNode("w1", "2-15", true),
			topo: fakeTopo(true, 4, []model.TopologyDevice{
				{BDF: "0000:3b:00.2", Class: model.DeviceClassNIC, PhysFn: "0000:3b:00.0", NUMANode: intp(0), Allocatable: false},
			}),
			want: map[string]checkStatus{"devices": checkWarn},
		},
		{
			name: "allocatable device with unknown NUMA node",
			node: fakeTelecomNode("w1", "2-15", true),
			topo: fakeTopo(true, 4, []model.TopologyDevice{
				{BDF: "0000:3b:00.2", Class: model.DeviceClassNIC, PhysFn: "0000:3b:00.0", Allocatable: true},
			}),
			want:      map[string]checkStatus{"devices": checkWarn},
			wantInOut: map[string]string{"devices": "0000:3b:00.2"},
		},
		{
			name:     "healthy node",
			node:     fakeTelecomNode("w1", "2-15", true),
			topo:     fakeTopo(true, 4, goodDevs()),
			machines: []model.Machine{telecomMachine},
			want: map[string]checkStatus{
				"numaBinding": checkOK, "NUMA nodes": checkInfo, "pinnable CPUs": checkOK,
				"hugepages": checkOK, "devices": checkOK, "machines": checkInfo,
			},
			wantInOut: map[string]string{
				"NUMA nodes":    "2 NUMA",
				"pinnable CPUs": "numa0=6 numa1=8",
				"hugepages":     "numa1 2Mi 500/512 free, 1Gi 4/4 free",
				"devices":       "2 SR-IOV VF(s), 0 whole NIC(s), 1 GPU(s)",
				"machines":      "ns/upf",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var rep doctorReport
			telecomNodeChecks(&rep, tc.node, tc.topo, tc.machines, true)
			got := map[string]doctorCheck{}
			for _, c := range rep.Checks {
				if !strings.HasPrefix(c.Name, "Telecom w1: ") {
					t.Fatalf("unexpected check name %q", c.Name)
				}
				got[strings.TrimPrefix(c.Name, "Telecom w1: ")] = c
			}
			for aspect, st := range tc.want {
				c, ok := got[aspect]
				if !ok {
					t.Errorf("no %q check in %+v", aspect, rep.Checks)
					continue
				}
				if c.Status != st {
					t.Errorf("%s: status %s, want %s (%s)", aspect, c.Status, st, c.Detail)
				}
				if (c.Status == checkWarn || c.Status == checkFail) && c.Hint == "" {
					t.Errorf("%s: warn/fail without a hint", aspect)
				}
			}
			for aspect, sub := range tc.wantInOut {
				if !strings.Contains(got[aspect].Detail, sub) {
					t.Errorf("%s: detail %q lacks %q", aspect, got[aspect].Detail, sub)
				}
			}
		})
	}
}

func TestTelecomReportCountsInfoAndLimits(t *testing.T) {
	var rep doctorReport
	telecomNodeChecks(&rep, fakeTelecomNode("w1", "2-15", true), fakeTopo(true, 4, goodDevs()), nil, true)
	addTelecomLimits(&rep, nil)
	if rep.Fail != 0 || rep.Warn != 0 || rep.Info < 2 {
		t.Fatalf("healthy node must not warn or fail: %+v", rep)
	}
	last := rep.Checks[len(rep.Checks)-1]
	if last.Status != checkInfo || !strings.Contains(last.Detail, "isolcpus") || !strings.Contains(last.Hint, "telecom-qualification.md") {
		t.Fatalf("limits line: %+v", last)
	}
	b, err := json.Marshal(rep)
	if err != nil || !strings.Contains(string(b), `"info"`) {
		t.Fatalf("json: %s %v", b, err)
	}
	var sb strings.Builder
	writeDoctor(&sb, rep)
	if !strings.Contains(sb.String(), "informational") {
		t.Fatalf("table output:\n%s", sb.String())
	}
}

func TestDoctorTelecomRejectsPreInstall(t *testing.T) {
	c := newFakeCluster()
	c.start(t)
	if _, err := runRoot(t, "doctor", "--telecom", "--pre-install"); err == nil {
		t.Fatal("--telecom with --pre-install must be refused")
	}
}

func TestDoctorTelecomAgainstFakeCluster(t *testing.T) {
	c := newFakeCluster()
	c.start(t)
	out, err := runRoot(t, "doctor", "--telecom", "-o", "json")
	var rep doctorReport
	if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil {
		t.Fatalf("%v\n%s (err %v)", jerr, out, err)
	}
	last := rep.Checks[len(rep.Checks)-1]
	if last.Name != "Telecom: not checked" {
		t.Fatalf("telecom group must end with the limits line: %+v", last)
	}
}

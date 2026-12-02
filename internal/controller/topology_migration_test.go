// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/scheduler"
)

// topoServer serves NodeTopology objects by name; any other name is a 404,
// as on a node whose kairon-node has not published its hardware graph.
func topoServer(t *testing.T, topos map[string]model.NodeTopology, listStatus int) *Controller {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const one = "/apis/kairon.zyvor.dev/v1/nodetopologies/"
		switch {
		case r.URL.Path == "/apis/kairon.zyvor.dev/v1/nodetopologies":
			if listStatus != 0 {
				http.Error(w, "boom", listStatus)
				return
			}
			var items []model.NodeTopology
			for _, nt := range topos {
				items = append(items, nt)
			}
			_ = json.NewEncoder(w).Encode(model.NodeTopologyList{Items: items})
		case strings.HasPrefix(r.URL.Path, one):
			nt, ok := topos[strings.TrimPrefix(r.URL.Path, one)]
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(nt)
		default:
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	kc, err := kube.New(srv.URL, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	kc.HTTP = srv.Client()
	return &Controller{Kube: kc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func twoNUMATopology(name string, binding bool) model.NodeTopology {
	nt := model.NodeTopology{Metadata: model.ObjectMeta{Name: name}}
	nt.Status.NUMABinding = binding
	nt.Status.NUMANodes = []model.TopologyNUMANode{
		{ID: 0, CPUs: "0-7", MemoryMiB: 8192},
		{ID: 1, CPUs: "8-15", MemoryMiB: 8192},
	}
	return nt
}

func topoNode(name string) model.Node {
	var n model.Node
	n.Metadata.Name = name
	n.Metadata.Labels = map[string]string{model.CapableLabel: "true", model.PinnableCPUsLabel: "0-15"}
	return n
}

func pinnedMachine(policy string) model.Machine {
	return model.Machine{
		Metadata: model.ObjectMeta{Name: "vm", Namespace: "prod"},
		Spec: model.MachineSpec{
			PowerState: "Running",
			Resources:  model.ResourceSpec{CPU: "4", Memory: "2Gi", CPUPinning: true},
			Topology:   &model.TopologySpec{Policy: policy},
		},
	}
}

func TestNodeTopologiesMissingCRDIsEmptyAndErrorsPropagate(t *testing.T) {
	ctl := topoServer(t, nil, http.StatusNotFound)
	got, err := ctl.nodeTopologies(context.Background(), nil, nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("a cluster without the CRD must yield an empty map, got %v, %v", got, err)
	}
	ctl = topoServer(t, nil, http.StatusInternalServerError)
	if _, err := ctl.nodeTopologies(context.Background(), nil, nil); err == nil {
		t.Fatal("a server error must propagate")
	}
	ctl = topoServer(t, map[string]model.NodeTopology{"w1": twoNUMATopology("w1", true)}, 0)
	got, err = ctl.nodeTopologies(context.Background(), []model.Node{topoNode("w1")}, nil)
	if err != nil || len(got) != 1 || len(got["w1"].Status.NUMANodes) != 2 {
		t.Fatalf("want the w1 topology keyed by node name, got %v, %v", got, err)
	}
}

func TestTargetTopologyErrors(t *testing.T) {
	ctl := topoServer(t, map[string]model.NodeTopology{"w1": twoNUMATopology("w1", true)}, 0)
	ctx := context.Background()
	if _, _, err := ctl.targetTopology(ctx, "ghost", []model.Node{topoNode("w1")}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown target node: %v", err)
	}
	_, _, err := ctl.targetTopology(ctx, "w2", []model.Node{topoNode("w2")})
	if err == nil || !strings.Contains(err.Error(), "TopologyShapeUnavailable") || !kube.IsNotFound(errors.Unwrap(err)) {
		t.Fatalf("a node without NodeTopology must say TopologyShapeUnavailable and wrap the 404, got %v", err)
	}
	nt, n, err := ctl.targetTopology(ctx, "w1", []model.Node{topoNode("w1")})
	if err != nil || nt.Metadata.Name != "w1" || n.Metadata.Name != "w1" {
		t.Fatalf("happy path: %v %v %v", nt.Metadata.Name, n.Metadata.Name, err)
	}
}

func TestLiveTopologyTarget(t *testing.T) {
	ctx := context.Background()
	nodes := []model.Node{topoNode("w1"), topoNode("w2")}
	ctl := topoServer(t, map[string]model.NodeTopology{
		"w1": twoNUMATopology("w1", true),
		"w2": twoNUMATopology("w2", false),
	}, 0)

	m := pinnedMachine(model.TopologyPolicySingleNUMANode)
	if alloc, err := ctl.liveTopologyTarget(ctx, m, "w1", nodes, nil); alloc != nil || err != nil {
		t.Fatalf("no allocation to preserve must give nil, nil; got %v, %v", alloc, err)
	}
	m.Spec.TopologyAllocation = &model.TopologyAllocation{NUMANodes: []model.AllocatedNUMANode{{ID: 1, CPUs: "8-11", MemoryMiB: 2048}}}

	alloc, err := ctl.liveTopologyTarget(ctx, m, "w1", nodes, nil)
	if err != nil || alloc == nil || len(alloc.NUMANodes) != 1 {
		t.Fatalf("an empty target must hold the guest shape: %v, %v", alloc, err)
	}
	// A target whose FluxVM cannot bind guest NUMA memory refuses the shape.
	if _, err := ctl.liveTopologyTarget(ctx, m, "w2", nodes, nil); err == nil || !strings.Contains(err.Error(), "TopologyShapeUnavailable") {
		t.Fatalf("a non-binding target must fail preflight, got %v", err)
	}
	// A target with no NodeTopology at all fails preflight as well.
	if _, err := ctl.liveTopologyTarget(ctx, m, "w3", append(nodes, topoNode("w3")), nil); err == nil {
		t.Fatal("a target without NodeTopology must fail preflight")
	}
	// A shape larger than the target's NUMA node cannot be placed.
	m.Spec.TopologyAllocation = &model.TopologyAllocation{NUMANodes: []model.AllocatedNUMANode{{ID: 0, CPUs: "0-11", MemoryMiB: 99999}}}
	if _, err := ctl.liveTopologyTarget(ctx, m, "w1", nodes, nil); err == nil || !strings.Contains(err.Error(), "TopologyShapeUnavailable") {
		t.Fatalf("an oversized shape must fail preflight, got %v", err)
	}
}

func TestColdTopologyTarget(t *testing.T) {
	ctx := context.Background()
	nodes := []model.Node{topoNode("w1"), topoNode("bare")}
	ctl := topoServer(t, map[string]model.NodeTopology{"w1": twoNUMATopology("w1", true)}, 0)

	t.Run("allocates on the target", func(t *testing.T) {
		spec := map[string]any{}
		m := pinnedMachine(model.TopologyPolicySingleNUMANode)
		if err := ctl.coldTopologyTarget(ctx, m, "w1", nodes, nil, spec); err != nil {
			t.Fatal(err)
		}
		alloc, _ := spec["topologyAllocation"].(*model.TopologyAllocation)
		if alloc == nil || len(alloc.NUMANodes) != 1 {
			t.Fatalf("want a one-node topologyAllocation, got %#v", spec["topologyAllocation"])
		}
		res, _ := spec["resources"].(map[string]any)
		if cpus, _ := res["allocatedCpuSet"].([]uint32); len(cpus) != 4 {
			t.Fatalf("want 4 pinned CPUs, got %#v", res)
		}
	})
	t.Run("unsatisfiable", func(t *testing.T) {
		m := pinnedMachine(model.TopologyPolicySingleNUMANode)
		m.Spec.Resources.CPU = "12" // no single NUMA node has 12 cores
		err := ctl.coldTopologyTarget(ctx, m, "w1", nodes, nil, map[string]any{})
		if err == nil || !strings.Contains(err.Error(), scheduler.TopologyUnsatisfiable) {
			t.Fatalf("want %s, got %v", scheduler.TopologyUnsatisfiable, err)
		}
	})
	t.Run("best-effort tolerates a missing NodeTopology", func(t *testing.T) {
		spec := map[string]any{}
		m := pinnedMachine(model.TopologyPolicyBestEffort)
		if err := ctl.coldTopologyTarget(ctx, m, "bare", nodes, nil, spec); err != nil {
			t.Fatal(err)
		}
		if v, ok := spec["topologyAllocation"]; !ok || v != nil {
			t.Fatalf("topologyAllocation must be cleared, got %#v", spec)
		}
		res, _ := spec["resources"].(map[string]any)
		if cpus, _ := res["allocatedCpuSet"].([]uint32); len(cpus) != 4 {
			t.Fatalf("pinned machine must still get CPUs, got %#v", res)
		}
	})
	t.Run("strict policy or devices need the NodeTopology", func(t *testing.T) {
		if err := ctl.coldTopologyTarget(ctx, pinnedMachine(model.TopologyPolicySingleNUMANode), "bare", nodes, nil, map[string]any{}); err == nil {
			t.Fatal("single-numa-node must not fall back")
		}
		m := pinnedMachine(model.TopologyPolicyBestEffort)
		m.Spec.Devices = []model.MachineDevice{{Name: "nic", Class: model.DeviceClassNIC}}
		if err := ctl.coldTopologyTarget(ctx, m, "bare", nodes, nil, map[string]any{}); err == nil {
			t.Fatal("a Machine with devices must not fall back")
		}
	})
	t.Run("best-effort fallback reports CPU exhaustion", func(t *testing.T) {
		m := pinnedMachine(model.TopologyPolicyBestEffort)
		m.Spec.Resources.CPU = "64"
		err := ctl.coldTopologyTarget(ctx, m, "bare", nodes, nil, map[string]any{})
		if err == nil || !strings.Contains(err.Error(), "retrying") {
			t.Fatalf("want a retryable error, got %v", err)
		}
	})
}

func TestUnschedulableReasonAndTopologyFailureMetric(t *testing.T) {
	plain := model.Machine{}
	topo := pinnedMachine(model.TopologyPolicySingleNUMANode)
	cases := []struct {
		m    model.Machine
		err  string
		want string
	}{
		{plain, "DRAAllocationPending: waiting", "DRAAllocationPending"},
		{topo, "node w1: " + scheduler.TopologyUnsatisfiable + ": no NUMA node fits", scheduler.TopologyUnsatisfiable},
		{plain, scheduler.TopologyUnsatisfiable, "Unschedulable"}, // not a topology Machine
		{topo, "no node has enough memory", "Unschedulable"},
	}
	for _, c := range cases {
		if got := unschedulableReason(c.m, errors.New(c.err)); got != c.want {
			t.Errorf("unschedulableReason(%q) = %q, want %q", c.err, got, c.want)
		}
	}
	// Without a metrics sink the observation is a no-op, not a panic.
	(&Controller{}).observeTopologyFailure(topo, scheduler.TopologyUnsatisfiable)
}

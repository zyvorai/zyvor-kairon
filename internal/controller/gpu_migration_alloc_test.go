// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/scheduler"
)

// A GPU handed to a cold migration's target must be taken for the rest of
// the same reconcile tick: neither a second migration nor a pending Machine
// may get it too.
func TestReconcileColdMigrationHoldsTargetGPUForTheRestOfTheTick(t *testing.T) {
	gpu := []model.MachineDevice{{Name: "gpu", Class: model.DeviceClassGPU}}
	machine := func(name, node, bdf string) model.Machine {
		m := model.Machine{
			Metadata: model.ObjectMeta{Name: name, Namespace: "prod"},
			Spec: model.MachineSpec{
				PowerState: "Stopped", NodeName: node, Devices: gpu,
				Resources: model.ResourceSpec{CPU: "1", Memory: "1Gi"},
			},
			Status: model.MachineStatus{Phase: "Stopped", NodeName: node},
		}
		if node == "" {
			m.Spec.PowerState, m.Status = "Running", model.MachineStatus{}
		} else {
			m.Spec.TopologyAllocation = &model.TopologyAllocation{Devices: []model.AllocatedDevice{{Name: "gpu", BDF: bdf}}}
		}
		return m
	}
	migration := func(name, machine, source string) model.MachineMigration {
		return model.MachineMigration{
			Metadata: model.ObjectMeta{Name: name, Namespace: "prod"},
			Spec:     model.MachineMigrationSpec{MachineName: machine, TargetNode: "w3", Strategy: "cold"},
			Status:   model.MachineMigrationStatus{Phase: "Stopping", EffectiveStrategy: "cold", SourceNode: source, TargetNode: "w3"},
		}
	}
	names := []string{"w1", "w2", "w3"}
	nodes := make([]model.Node, 0, len(names))
	topologies := make([]model.NodeTopology, 0, len(names))
	for _, name := range names {
		n := model.Node{}
		n.Metadata.Name = name
		n.Metadata.Labels = map[string]string{model.CapableLabel: "true"}
		n.Status.Conditions = []model.NodeCondition{{Type: "Ready", Status: "True"}}
		nodes = append(nodes, n)
		nt := model.NodeTopology{Metadata: model.ObjectMeta{Name: name}}
		if name == "w3" {
			nt.Status.Devices = []model.TopologyDevice{{BDF: "0000:3b:00.0", Class: "gpu", PCIeRoot: "r0", Allocatable: true}}
		}
		topologies = append(topologies, nt)
	}

	var mu sync.Mutex
	assigned := map[string]string{} // Machine -> GPU on w3
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		const machines = "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{
				machine("a", "w1", "0000:01:00.0"), machine("b", "w2", "0000:02:00.0"), machine("c", "", ""),
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinemigrations":
			_ = json.NewEncoder(w).Encode(model.MachineMigrationList{Items: []model.MachineMigration{
				migration("ma", "a", "w1"), migration("mb", "b", "w2"),
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/nodes":
			_ = json.NewEncoder(w).Encode(model.NodeList{Items: nodes})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/nodetopologies":
			_ = json.NewEncoder(w).Encode(model.NodeTopologyList{Items: topologies})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/nodetopologies/w3":
			_ = json.NewEncoder(w).Encode(topologies[2])
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, machines) && !strings.HasSuffix(r.URL.Path, "/status"):
			var p struct {
				Spec struct {
					NodeName           string                    `json:"nodeName"`
					TopologyAllocation *model.TopologyAllocation `json:"topologyAllocation"`
				} `json:"spec"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			if p.Spec.NodeName == "w3" && p.Spec.TopologyAllocation != nil {
				for _, d := range p.Spec.TopologyAllocation.Devices {
					assigned[strings.TrimPrefix(r.URL.Path, machines)] = d.BDF
				}
			}
		case r.Method == http.MethodPatch:
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	kc, err := kube.New(srv.URL, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	kc.HTTP = srv.Client()
	ctl := &Controller{Kube: kc, Scheduler: scheduler.Scheduler{RequireCapableLabel: true}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := ctl.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	holders := make([]string, 0, len(assigned))
	for name := range assigned {
		holders = append(holders, name)
	}
	sort.Strings(holders)
	if len(holders) != 1 {
		t.Fatalf("one GPU on w3, handed to %v", holders)
	}
}

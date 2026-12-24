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
	"path"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/scheduler"
)

// drainAPI is a stateful fake holding the guard Pods and budgets.
type drainAPI struct {
	pods, pdbs map[string]map[string]any
	podPhase   string
	migrations []model.MachineMigration
	events     int
	ops        []string
}

func newDrainController(t *testing.T, def string) (*Controller, *drainAPI) {
	t.Helper()
	f := &drainAPI{pods: map[string]map[string]any{}, pdbs: map[string]map[string]any{}, podPhase: "Running"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		var store map[string]map[string]any
		switch {
		case strings.Contains(r.URL.Path, "/poddisruptionbudgets"):
			store = f.pdbs
		case strings.Contains(r.URL.Path, "/pods"):
			store = f.pods
		}
		if store != nil {
			switch r.Method {
			case http.MethodGet:
				items := make([]any, 0, len(store))
				for _, o := range store {
					items = append(items, o)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
			case http.MethodPost:
				name := dig(body, "metadata", "name").(string)
				if _, isPod := body["spec"].(map[string]any)["containers"]; isPod {
					body["status"] = map[string]any{"phase": f.podPhase}
				}
				store[name] = body
				f.ops = append(f.ops, "create "+body["kind"].(string))
			case http.MethodDelete:
				kind := "Pod"
				if strings.Contains(r.URL.Path, "/poddisruptionbudgets/") {
					kind = "PodDisruptionBudget"
				}
				delete(store, path.Base(r.URL.Path))
				f.ops = append(f.ops, "delete "+kind)
			case http.MethodPatch:
				ann := store[path.Base(r.URL.Path)]["metadata"].(map[string]any)["annotations"].(map[string]any)
				for k, v := range dig(body, "metadata", "annotations").(map[string]any) {
					if v == nil {
						delete(ann, k)
					} else {
						ann[k] = v
					}
				}
			}
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/configmaps/"+DrainGuardOwnerName):
			_, _ = w.Write([]byte(`{"metadata":{"name":"kairon-drain-guard","uid":"owner-uid"}}`))
		case strings.HasSuffix(r.URL.Path, "/machinedisruptionbudgets"):
			_, _ = w.Write([]byte(`{"items":[]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/machinemigrations"):
			var m model.MachineMigration
			_ = json.Unmarshal(raw, &m)
			f.migrations = append(f.migrations, m)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/events"):
			f.events++
		case r.Method == http.MethodPatch:
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	kc, err := kube.New(srv.URL, "", "", false)
	if err != nil {
		t.Fatalf("kube.New: %v", err)
	}
	kc.HTTP = srv.Client()
	return &Controller{Kube: kc, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		DrainProtection: DrainProtection{Enabled: true, Namespace: "kairon-system", DefaultStrategy: def}}, f
}

func (c *Controller) drainTick(machines []model.Machine, nodes []model.Node, migrations []model.MachineMigration) {
	c.reconcileDrainProtection(context.Background(), machines, nodes, migrations, scheduler.BuildNodeLoad(machines, nil))
}

func evictable(name, node, strategy string) model.Machine {
	m := maintMachine(name, node)
	if strategy != "" {
		m.Metadata.Annotations = map[string]string{model.AnnotationEvictionStrategy: strategy}
	}
	return m
}

func drainNodes(cordoned bool) []model.Node {
	a, b := maintNode("a", nil), maintNode("b", nil)
	a.Spec.Unschedulable = cordoned
	return []model.Node{a, b}
}

func guardStatus(f *drainAPI) string {
	for _, p := range f.pods {
		s, _ := dig(p, "metadata", "annotations", model.AnnotationDrainStatus).(string)
		return s
	}
	return ""
}

func TestDrainProtectionUnsetStrategyIsUnguarded(t *testing.T) {
	ctl, f := newDrainController(t, "none")
	ctl.drainTick([]model.Machine{evictable("vm1", "a", "")}, drainNodes(true), nil)
	if len(f.pods)+len(f.pdbs)+len(f.migrations) != 0 {
		t.Fatalf("ops=%v", f.ops)
	}
	ctl.DrainProtection.Enabled = false
	ctl.drainTick([]model.Machine{evictable("vm1", "a", "block")}, drainNodes(true), nil)
	if len(f.ops) != 0 {
		t.Fatalf("disabled ops=%v", f.ops)
	}
}

func TestDrainProtectionGuardsAndReleases(t *testing.T) {
	ctl, f := newDrainController(t, "none")
	m := evictable("vm1", "a", "block")
	ctl.drainTick([]model.Machine{m}, drainNodes(false), nil)
	if len(f.pods) != 1 || len(f.pdbs) != 1 || f.ops[0] != "create PodDisruptionBudget" {
		t.Fatalf("ops=%v, want budget then pod", f.ops)
	}
	name := drainGuardPrefix + drainGuardID("a")
	pod, pdb := f.pods[name], f.pdbs[name]
	owner := dig(pod, "metadata", "ownerReferences").([]any)[0].(map[string]any)
	if owner["uid"] != "owner-uid" || owner["controller"] != true || dig(pod, "spec", "nodeName") != "a" {
		t.Fatalf("pod=%v", pod)
	}
	if dig(pdb, "spec", "minAvailable") != float64(1) ||
		dig(pdb, "spec", "selector", "matchLabels", model.LabelDrainGuard) != dig(pod, "metadata", "labels", model.LabelDrainGuard) {
		t.Fatalf("pdb=%v", pdb)
	}
	if len(f.migrations) != 0 || f.events != 0 {
		t.Fatal("an uncordoned node must not migrate or warn")
	}

	ctl.drainTick([]model.Machine{m}, drainNodes(true), nil)
	ctl.drainTick([]model.Machine{m}, drainNodes(true), nil)
	if len(f.migrations) != 0 || !strings.Contains(guardStatus(f), "prod/vm1: eviction strategy block") || f.events != 1 {
		t.Fatalf("status=%q events=%d migrations=%v", guardStatus(f), f.events, f.migrations)
	}

	m.Spec.PowerState, m.Status.RuntimeID = "Stopped", "rt"
	ctl.drainTick([]model.Machine{m}, drainNodes(true), nil)
	if len(f.pods) != 1 {
		t.Fatal("still stopping: the guard must stay")
	}
	m.Status.Phase = "Stopped"
	f.ops = nil
	ctl.drainTick([]model.Machine{m}, drainNodes(true), nil)
	if len(f.pods)+len(f.pdbs) != 0 || f.ops[0] != "delete PodDisruptionBudget" {
		t.Fatalf("ops=%v, want release, budget first", f.ops)
	}
}

func TestDrainProtectionColdMigratesAndHoldsUntilMoved(t *testing.T) {
	ctl, f := newDrainController(t, "cold")
	m := evictable("vm1", "a", "")
	ctl.drainTick([]model.Machine{m}, drainNodes(true), nil)
	ctl.drainTick([]model.Machine{m}, drainNodes(true), nil)
	if len(f.migrations) != 1 || f.migrations[0].Spec.Strategy != "cold" || !strings.HasPrefix(f.migrations[0].Metadata.Name, "drain-a-vm1-") {
		t.Fatalf("migrations=%+v", f.migrations)
	}
	// nodeName already moved, migration still in flight: both ends held.
	mig := f.migrations[0]
	mig.Status = model.MachineMigrationStatus{Phase: "Adopting", SourceNode: "a", TargetNode: "b"}
	m.Spec.NodeName = "b"
	ctl.drainTick([]model.Machine{m}, drainNodes(true), []model.MachineMigration{mig})
	ctl.drainTick([]model.Machine{m}, drainNodes(true), []model.MachineMigration{mig})
	if len(f.pods) != 2 {
		t.Fatalf("pods=%d, want source and target guarded", len(f.pods))
	}
	mig.Status.Phase = "Succeeded"
	ctl.drainTick([]model.Machine{m}, drainNodes(true), []model.MachineMigration{mig})
	if _, ok := f.pods[drainGuardPrefix+drainGuardID("a")]; ok || len(f.pods) != 1 {
		t.Fatalf("pods=%v, want only b guarded", f.pods)
	}
}

func TestDrainProtectionNeverDowngradesLiveAndNeedsATarget(t *testing.T) {
	ctl, f := newDrainController(t, "none")
	m := evictable("vm1", "a", "live")
	m.Spec.Runtime.Backend = "firecracker"
	for range 2 {
		ctl.drainTick([]model.Machine{m}, drainNodes(true), nil)
	}
	if len(f.migrations) != 0 || !strings.Contains(guardStatus(f), "cannot live migrate") {
		t.Fatalf("migrations=%v status=%q", f.migrations, guardStatus(f))
	}
	// Single node.
	cold := []model.Machine{evictable("vm1", "a", "cold")}
	ctl.drainTick(cold, drainNodes(true)[:1], nil)
	if len(f.migrations) != 0 || !strings.Contains(guardStatus(f), "no eligible target node") {
		t.Fatalf("migrations=%v status=%q", f.migrations, guardStatus(f))
	}
}

func TestDrainProtectionNodeOptOutAndBadValues(t *testing.T) {
	ctl, f := newDrainController(t, "none")
	labelled := evictable("vm1", "a", "")
	labelled.Metadata.Labels = map[string]string{model.AnnotationEvictionStrategy: "LiveMigrate"}
	if got := labelled.EvictionStrategy("none"); got != model.EvictionBlock {
		t.Fatalf("unknown value = %q, want block", got)
	}
	ctl.drainTick([]model.Machine{labelled}, drainNodes(true), nil)
	if len(f.pods) != 1 {
		t.Fatal("want a guard")
	}
	nodes := drainNodes(true)
	nodes[0].Metadata.Annotations = map[string]string{model.AnnotationDrainProtection: model.DrainProtectionDisabled}
	ctl.drainTick([]model.Machine{labelled}, nodes, nil)
	if len(f.pods)+len(f.pdbs) != 0 {
		t.Fatalf("ops=%v, want released", f.ops)
	}
}

func TestDrainProtectionReplacesFinishedPodAndFlagsPending(t *testing.T) {
	ctl, f := newDrainController(t, "block")
	f.podPhase = "Failed"
	m := []model.Machine{evictable("vm1", "a", "")}
	ctl.drainTick(m, drainNodes(false), nil)
	ctl.drainTick(m, drainNodes(false), nil)
	if len(f.pods) != 0 || len(f.pdbs) != 1 {
		t.Fatalf("ops=%v, want the Failed pod deleted and the budget kept", f.ops)
	}
	f.podPhase = "Pending"
	ctl.drainTick(m, drainNodes(false), nil)
	for _, p := range f.pods {
		p["metadata"].(map[string]any)["creationTimestamp"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	}
	ctl.drainTick(m, drainNodes(false), nil)
	if !strings.Contains(guardStatus(f), "NOT protected") {
		t.Fatalf("status=%q", guardStatus(f))
	}
}

func TestCordonEvacuationLeavesStrategyMachinesToDrainProtection(t *testing.T) {
	ctl, f := newDrainController(t, "none")
	ctl.CordonEvacuation = CordonEvacuation{Enabled: true, Strategy: "cold"}
	ctl.reconcileCordonEvacuation(context.Background(), []model.Machine{evictable("vm1", "a", "block")}, drainNodes(true), nil)
	if len(f.migrations) != 0 {
		t.Fatalf("migrations=%+v, block must not be evacuated", f.migrations)
	}
}

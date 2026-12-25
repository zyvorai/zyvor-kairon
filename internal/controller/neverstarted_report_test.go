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
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/scheduler"
)

// statusAPI serves one Machine and applies the merge patches it receives, so
// consecutive reconciles see what the previous one wrote.
type statusAPI struct {
	t          *testing.T
	machine    map[string]any
	statuses   int
	scheduled  string
	quotaUsage []string
}

func newStatusAPI(t *testing.T, m model.Machine) (*statusAPI, *Controller) {
	t.Helper()
	b, _ := json.Marshal(m)
	api := &statusAPI{t: t}
	if err := json.Unmarshal(b, &api.machine); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	kc, _ := kube.New(srv.URL, "", "", false)
	kc.HTTP = srv.Client()
	return api, &Controller{Kube: kc, Scheduler: scheduler.Scheduler{RequireCapableLabel: true}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func (a *statusAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	five := 5
	const path = "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db"
	var body map[string]any
	if r.Method == http.MethodPatch {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{a.machine}})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/nodes":
		_ = json.NewEncoder(w).Encode(model.NodeList{Items: []model.Node{readyCapableNode("worker-1")}})
	case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinequotas":
		_ = json.NewEncoder(w).Encode(model.MachineQuotaList{Items: []model.MachineQuota{{
			Metadata: model.ObjectMeta{Name: "q", Namespace: "prod"},
			Spec:     model.MachineQuotaSpec{MaxMachines: &five},
		}}})
	case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machinequotas/q/status":
		b, _ := json.Marshal(body["status"])
		var used model.MachineQuotaStatus
		_ = json.Unmarshal(b, &used)
		used.Conditions = nil
		b, _ = json.Marshal(used)
		a.quotaUsage = append(a.quotaUsage, string(b))
	case r.Method == http.MethodPatch && r.URL.Path == path+"/status":
		a.statuses++
		applyPatch(a.machine, body)
	case r.Method == http.MethodPatch && r.URL.Path == path:
		applyPatch(a.machine, body)
		if spec, ok := body["spec"].(map[string]any); ok {
			if node, ok := spec["nodeName"].(string); ok {
				a.scheduled = node
			}
		}
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

func applyPatch(dst, patch map[string]any) {
	for k, v := range patch {
		sub, isMap := v.(map[string]any)
		cur, curIsMap := dst[k].(map[string]any)
		switch {
		case v == nil:
			delete(dst, k)
		case isMap && curIsMap:
			applyPatch(cur, sub)
		default:
			dst[k] = v
		}
	}
}

func (a *statusAPI) status() model.MachineStatus {
	b, _ := json.Marshal(a.machine["status"])
	var s model.MachineStatus
	_ = json.Unmarshal(b, &s)
	return s
}

func (a *statusAPI) reconcile(c *Controller, times int) {
	a.t.Helper()
	for range times {
		if err := c.Reconcile(context.Background()); err != nil {
			a.t.Fatal(err)
		}
	}
}

func offMachine(power string) model.Machine {
	return model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "prod", Generation: 2},
		Spec:     model.MachineSpec{PowerState: power, Resources: model.ResourceSpec{CPU: "1", Memory: "1Gi"}},
	}
}

func TestReconcileReportsNeverPlacedMachineStopped(t *testing.T) {
	for _, power := range []string{"Stopped", "Halted", model.PowerStateHibernated} {
		m := offMachine(power)
		// What an unschedulable attempt before it was switched off leaves.
		m.Status = model.MachineStatus{Phase: "Pending", Message: "no eligible node", Conditions: []model.Condition{{Type: "Scheduled", Status: "False", Reason: "QuotaBlocked"}}}
		api, c := newStatusAPI(t, m)
		api.reconcile(c, 3)
		s := api.status()
		ready, _ := model.FindCondition(s.Conditions, "Ready")
		if s.Phase != "Stopped" || s.Message != "" || s.ObservedGeneration != 2 || ready.Status != "False" || ready.Reason != "PoweredOff" {
			t.Fatalf("%s: status = %+v", power, s)
		}
		if _, found := model.FindCondition(s.Conditions, "Scheduled"); found {
			t.Fatalf("%s: stale Scheduled condition kept: %+v", power, s.Conditions)
		}
		if api.statuses != 1 || api.scheduled != "" {
			t.Fatalf("%s: %d status writes, scheduled %q", power, api.statuses, api.scheduled)
		}
		if len(api.quotaUsage) != 3 || api.quotaUsage[0] != api.quotaUsage[2] {
			t.Fatalf("%s: quota usage changed once the phase was written: %q", power, api.quotaUsage)
		}

		applyPatch(api.machine, map[string]any{"spec": map[string]any{"powerState": "Running"}})
		api.reconcile(c, 1)
		// The second write admits the new placement for kairon-node.
		if api.scheduled != "worker-1" || api.statuses != 2 {
			t.Fatalf("%s then Running: scheduled %q, %d status writes", power, api.scheduled, api.statuses)
		}
	}
}

// A Machine still waiting on a dependency keeps Pending and the reason; the
// two writers must not take turns overwriting each other.
func TestReconcileNeverPlacedMachineWaitingStaysPending(t *testing.T) {
	image := offMachine("Stopped")
	image.Spec.Image.ImageRef = "missing"
	instanceType := offMachine("Stopped")
	instanceType.Spec.Resources = model.ResourceSpec{}
	instanceType.Spec.InstanceTypeName = "missing"
	accelerator := offMachine("Stopped")
	accelerator.Spec.Accelerators = []model.MachineAccelerator{{Name: "gpu", Profile: "missing"}}
	for name, m := range map[string]model.Machine{"image": image, "instance type": instanceType, "accelerator": accelerator} {
		api, c := newStatusAPI(t, m)
		api.reconcile(c, 3)
		if s := api.status(); s.Phase != "Pending" || s.Message == "" || api.statuses != 1 {
			t.Errorf("%s: %d status writes, status = %+v", name, api.statuses, s)
		}
	}
}

func TestReconcileLeavesOtherMachinesStatusAlone(t *testing.T) {
	placed := offMachine("Stopped")
	placed.Spec.NodeName = "worker-1"
	runtime := offMachine("Stopped")
	runtime.Status.RuntimeID = "r1"
	running := offMachine("Running")
	running.Spec.NodeName = "worker-1"
	deleting := offMachine("Stopped")
	now := time.Now()
	deleting.Metadata.DeletionTimestamp = &now
	for name, m := range map[string]model.Machine{"placed": placed, "runtime": runtime, "running": running, "deleting": deleting} {
		api, c := newStatusAPI(t, m)
		api.reconcile(c, 1)
		if s := api.status(); s.Phase != "" {
			t.Errorf("%s: status = %+v", name, s)
		}
	}
}

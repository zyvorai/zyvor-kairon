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

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/scheduler"
)

// A Machine stays quota-blocked for many ticks; the Event is recorded when it
// becomes blocked, or when the reason changes, not on every tick.
func TestQuotaBlockedEventRecordedOncePerTransition(t *testing.T) {
	limit, events := 0, []string{}
	machine := model.Machine{
		Metadata: model.ObjectMeta{Name: "web", Namespace: "prod"},
		Spec:     model.MachineSpec{Resources: model.ResourceSpec{CPU: "2", Memory: "1Gi"}},
	}
	quota := model.MachineQuota{Metadata: model.ObjectMeta{Name: "q", Namespace: "prod"}, Spec: model.MachineQuotaSpec{MaxMachines: &limit}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/nodes":
			_ = json.NewEncoder(w).Encode(model.NodeList{Items: []model.Node{readyCapableNode("worker-1")}})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machinequotas":
			_ = json.NewEncoder(w).Encode(model.MachineQuotaList{Items: []model.MachineQuota{quota}})
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/web/status":
			var p struct{ Status model.MachineStatus }
			_ = json.NewDecoder(r.Body).Decode(&p)
			machine.Status = p.Status
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/namespaces/prod/events":
			var ev model.Event
			_ = json.NewDecoder(r.Body).Decode(&ev)
			events = append(events, ev.Message)
		case r.Method == http.MethodPatch:
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	kc, _ := kube.New(srv.URL, "", "", false)
	kc.HTTP = srv.Client()
	c := &Controller{Kube: kc, Scheduler: scheduler.Scheduler{RequireCapableLabel: true}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	tick := func() {
		t.Helper()
		if err := c.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	tick()
	tick()
	if len(events) != 1 {
		t.Fatalf("events = %q", events)
	}
	quota.Spec = model.MachineQuotaSpec{MaxTotalCPU: "1"}
	tick()
	tick()
	if len(events) != 2 || events[0] == events[1] {
		t.Fatalf("events = %q", events)
	}
}

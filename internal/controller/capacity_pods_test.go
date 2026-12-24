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

// A node whose Pods already request most of its CPU cannot take a Machine
// that needs more than what is left.
func TestReconcileCountsPodRequestsAgainstNode(t *testing.T) {
	var scheduledOn string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{{
				Metadata: model.ObjectMeta{Name: "db", Namespace: "prod"},
				Spec:     model.MachineSpec{PowerState: "Running", Resources: model.ResourceSpec{CPU: "4", Memory: "4Gi"}},
			}}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/nodes":
			var n model.Node
			n.Metadata.Name = "worker-1"
			n.Status.Conditions = []model.NodeCondition{{Type: "Ready", Status: "True"}}
			n.Status.Allocatable = map[string]string{"cpu": "8", "memory": "16Gi"}
			_ = json.NewEncoder(w).Encode(model.NodeList{Items: []model.Node{n}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pods":
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"web","namespace":"default"},
				"spec":{"nodeName":"worker-1","containers":[{"name":"c","resources":{"requests":{"cpu":"6","memory":"1Gi"}}}]},
				"status":{"phase":"Running"}}]}`)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
			var p struct {
				Spec struct {
					NodeName string `json:"nodeName"`
				} `json:"spec"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			scheduledOn = p.Spec.NodeName
		case r.Method == http.MethodPatch:
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	kc, _ := kube.New(srv.URL, "", "", false)
	kc.HTTP = srv.Client()
	ctl := &Controller{Kube: kc, Scheduler: scheduler.Scheduler{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := ctl.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if scheduledOn != "" {
		t.Fatalf("Machine needing 4 CPUs was placed on %s, where Pods already request 6 of 8", scheduledOn)
	}
}

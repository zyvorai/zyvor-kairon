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
)

func TestReconcileMachineServicesWritesSlice(t *testing.T) {
	svc := kube.Service{
		Metadata: kube.ObjectMeta{Name: "web", Namespace: "prod", UID: "u",
			Labels:      map[string]string{kube.LabelMachineService: "true"},
			Annotations: map[string]string{kube.AnnotationMachineSelector: "app=web"}},
		Spec: kube.ServiceSpec{Ports: []kube.ServicePort{{Name: "tcp-80", Protocol: "TCP", Port: 80}}},
	}
	nodesFail := false
	var created []kube.EndpointSlice
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/services":
			_ = json.NewEncoder(w).Encode(kube.ServiceList{Items: []kube.Service{svc}})
		case r.URL.Path == "/api/v1/nodes":
			if nodesFail {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"status":{"addresses":[{"type":"InternalIP","address":"192.0.2.10"}]}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/discovery.k8s.io/v1/namespaces/prod/endpointslices/web-kairon":
			http.Error(w, `{"reason":"NotFound"}`, http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/apis/discovery.k8s.io/v1/namespaces/prod/endpointslices":
			var s kube.EndpointSlice
			_ = json.NewDecoder(r.Body).Decode(&s)
			created = append(created, s)
			_ = json.NewEncoder(w).Encode(s)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	c := &Controller{Kube: &kube.Client{BaseURL: srv.URL, HTTP: srv.Client()}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	machine := func(name, ip string) model.Machine {
		return model.Machine{
			Metadata: model.ObjectMeta{Name: name, Namespace: "prod", Labels: map[string]string{"app": "web"}},
			Spec:     model.MachineSpec{Network: model.NetworkSpec{Mode: "tap"}},
			Status:   model.MachineStatus{Phase: "Running", GuestIP: ip},
		}
	}
	machines := []model.Machine{machine("web-1", "10.0.0.7"), machine("evil", "192.0.2.10")}
	c.reconcileMachineServices(context.Background(), machines)
	if len(created) != 1 || len(created[0].Endpoints) != 1 || created[0].Endpoints[0].Addresses[0] != "10.0.0.7" {
		t.Fatalf("created %+v", created)
	}
	nodesFail, created = true, nil
	c.reconcileMachineServices(context.Background(), machines)
	if len(created) != 0 {
		t.Fatalf("published without the node list: %+v", created)
	}
}

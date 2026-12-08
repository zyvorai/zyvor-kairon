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

// A Machine created powered off is left unplaced, and is scheduled once
// spec.powerState becomes Running (what the dashboard's Start writes).
func TestReconcileSchedulesNeverStartedMachineOnStart(t *testing.T) {
	for _, off := range []string{"Stopped", "Halted", model.PowerStateHibernated} {
		power, patchedNode := off, ""
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
				_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{{
					Metadata: model.ObjectMeta{Name: "db", Namespace: "prod"},
					Spec:     model.MachineSpec{PowerState: power},
				}}})
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/nodes":
				_ = json.NewEncoder(w).Encode(model.NodeList{Items: []model.Node{readyCapableNode("worker-1")}})
			case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db":
				var p map[string]map[string]string
				_ = json.NewDecoder(r.Body).Decode(&p)
				patchedNode = p["spec"]["nodeName"]
			default:
				http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
			}
		}))
		kc, _ := kube.New(srv.URL, "", "", false)
		kc.HTTP = srv.Client()
		ctl := &Controller{Kube: kc, Scheduler: scheduler.Scheduler{RequireCapableLabel: true}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		if err := ctl.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		if patchedNode != "" {
			t.Fatalf("%s: scheduled to %q", off, patchedNode)
		}
		power = "Running"
		if err := ctl.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		if patchedNode != "worker-1" {
			t.Fatalf("%s then Running: scheduled node = %q", off, patchedNode)
		}
		srv.Close()
	}
}

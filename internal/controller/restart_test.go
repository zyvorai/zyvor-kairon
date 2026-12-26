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

// A node with room for one of two restarting Machines admits only the first.
func TestReconcileRestartsStopsAtNodeCapacity(t *testing.T) {
	got := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Status struct {
				Restart model.RestartStatus `json:"restart"`
			} `json:"status"`
		}
		_ = json.NewDecoder(r.Body).Decode(&p)
		got[r.URL.Path] = p.Status.Restart.Admitted
	}))
	defer srv.Close()
	kc, _ := kube.New(srv.URL, "", "", false)
	kc.HTTP = srv.Client()
	ctl := &Controller{Kube: kc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	var n model.Node
	n.Metadata.Name = "worker-1"
	n.Status.Allocatable = map[string]string{"cpu": "2", "memory": "8Gi"}
	machines := []model.Machine{scheduledMachine("a", "worker-1"), restarting("c"), restarting("b")}
	load := scheduler.BuildNodeLoad(machines, nil)
	ctl.reconcileRestarts(context.Background(), machines, []model.Node{n}, load, nil)
	const base = "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/"
	if !got[base+"b/status"] || got[base+"c/status"] || len(got) != 2 {
		t.Fatalf("want b admitted and c refused, got %v", got)
	}
	if load["worker-1"].CPUMilli != 2000 {
		t.Fatalf("load = %dm, want 2000m", load["worker-1"].CPUMilli)
	}
}

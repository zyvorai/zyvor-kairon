// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

func TestRuntimeConfigConditionSurfacesFailureOnce(t *testing.T) {
	var events atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/events") {
			events.Add(1)
		}
	}))
	defer srv.Close()
	kc, err := kube.New(srv.URL, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	kc.HTTP = srv.Client()
	a := &Agent{Kube: kc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	m := model.Machine{Metadata: model.ObjectMeta{Name: "vm", Namespace: "ns"}}

	status := m.Status
	a.recordRuntimeConfigCondition(context.Background(), m, &status, errors.New("spec.network.egress: bad rule"))
	c, ok := model.FindCondition(status.Conditions, model.ConditionRuntimeConfigReady)
	if !ok || c.Status != "False" || c.Reason != "ReconcileFailed" || !strings.Contains(c.Message, "bad rule") {
		t.Fatalf("want RuntimeConfigReady=False with the reason, got %+v", c)
	}
	if events.Load() != 1 {
		t.Fatalf("want one Warning event, got %d", events.Load())
	}

	// Same failure on the next tick: no second event.
	m.Status = status
	a.recordRuntimeConfigCondition(context.Background(), m, &status, errors.New("spec.network.egress: bad rule"))
	if events.Load() != 1 {
		t.Fatalf("repeated failure must not repeat the event, got %d", events.Load())
	}

	// Recovery flips it back to True.
	a.recordRuntimeConfigCondition(context.Background(), m, &status, nil)
	if c, _ := model.FindCondition(status.Conditions, model.ConditionRuntimeConfigReady); c.Status != "True" {
		t.Fatalf("want True after recovery, got %+v", c)
	}
}

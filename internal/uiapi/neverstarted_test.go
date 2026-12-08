// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

func TestComputeInsightsIgnoresNeverStartedUnschedulable(t *testing.T) {
	now := time.Now()
	machine := func(name, power string) model.Machine {
		return model.Machine{
			Metadata: model.ObjectMeta{Name: name, Namespace: "prod"},
			Spec:     model.MachineSpec{PowerState: power},
			Status: model.MachineStatus{Phase: "Pending", Conditions: []model.Condition{
				{Type: "Scheduled", Status: "False", LastTransitionTime: now.Add(-time.Hour)},
			}},
		}
	}
	// The same one once kairon-controller has written Stopped.
	reported := machine("reported", "Halted")
	reported.Status.Phase = "Stopped"
	got := computeInsights(insightInput{Machines: []model.Machine{machine("off", "Stopped"), reported, machine("on", "Running")}}, now)
	if _, ok := findInsight(got, "unschedulable/prod/on"); !ok || len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
}

func TestNeverStartedMachineCountsStoppedAndStarts(t *testing.T) {
	fk := newFakeKube()
	fk.machines["db"] = model.Machine{Metadata: model.ObjectMeta{Name: "db", Namespace: "default"}, Spec: model.MachineSpec{PowerState: "Stopped"}}
	h := newTestServer(t, fk, "").Handler()

	var out overviewResponse
	rr := doJSON(t, h, http.MethodGet, "/api/v1/overview", "", nil)
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || out.Machines.ByPhase["Stopped"] != 1 {
		t.Fatalf("overview %v: %s", err, rr.Body.String())
	}
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/db/start", "", nil); rr.Code >= 300 {
		t.Fatalf("start: %d %s", rr.Code, rr.Body.String())
	}
	got := fk.patches["/apis/kairon.zyvor.dev/v1/namespaces/default/machines/db"]
	if len(got) != 1 || got[0] != `{"spec":{"powerState":"Running"}}` {
		t.Fatalf("patches = %q", got)
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// A VM FluxVM still lists as running but can no longer control must not read
// as plain Running, and the condition must clear once the error is gone.
func TestRecordRuntimeControlCondition(t *testing.T) {
	kc, _ := kube.New("http://127.0.0.1:1", "", "", false)
	a := restartAgent(kc, nil)
	lost := model.ControlSocketMissingPrefix + ": /run/x was deleted. Power-cycle it"
	m := model.Machine{Metadata: model.ObjectMeta{Name: "db", Namespace: "prod"}}
	status := model.MachineStatus{Phase: "Running"}

	a.recordRuntimeControlCondition(context.Background(), m, &status, &fluxvm.Record{})
	if len(status.Conditions) != 0 {
		t.Fatalf("a healthy runtime gets no condition, got %+v", status.Conditions)
	}

	a.recordRuntimeControlCondition(context.Background(), m, &status, &fluxvm.Record{Error: lost})
	c, ok := model.FindCondition(status.Conditions, model.ConditionRuntimeControllable)
	if !ok || c.Status != "False" || c.Reason != model.ReasonControlSocketMissing || c.Message != lost || status.Message != lost {
		t.Fatalf("condition %+v message %q", c, status.Message)
	}

	m.Status = status
	status.Message = ""
	a.recordRuntimeControlCondition(context.Background(), m, &status, &fluxvm.Record{})
	if c, _ := model.FindCondition(status.Conditions, model.ConditionRuntimeControllable); c.Status != "True" {
		t.Fatalf("expected the condition to clear, got %+v", c)
	}

	other := model.MachineStatus{Phase: "Paused", Message: "keep me"}
	a.recordRuntimeControlCondition(context.Background(), model.Machine{}, &other, &fluxvm.Record{Error: "snapshot restore failed: boom"})
	if c, _ := model.FindCondition(other.Conditions, model.ConditionRuntimeControllable); c.Reason != model.ReasonRuntimeError || other.Message != "keep me" {
		t.Fatalf("condition %+v message %q", c, other.Message)
	}

	stopped := model.MachineStatus{Phase: "Stopped"}
	a.recordRuntimeControlCondition(context.Background(), model.Machine{}, &stopped, &fluxvm.Record{Error: lost})
	if len(stopped.Conditions) != 0 {
		t.Fatalf("only a live runtime is flagged, got %+v", stopped.Conditions)
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"testing"

	"github.com/zyvorai/kairon/internal/admission"
	"github.com/zyvorai/kairon/internal/model"
)

func TestValidateMachineRestartChecksQuota(t *testing.T) {
	for _, state := range []string{"Stopped", "Halted", model.PowerStateHibernated} {
		for max, want := range map[int]bool{1: false, 2: true} {
			running := scheduledMachine("a", "worker-1")
			off := scheduledMachine("b", "worker-1")
			off.Spec.PowerState, off.Status.Phase = state, state
			ctl := newWebhookTestController(t, "prod", oneMoreQuota(max), []model.Machine{running, off}, nil, nil)
			on := off
			on.Spec.PowerState = "Running"
			r, req := admissionReqWithOld(t, "machines", "prod", admission.OperationUpdate, on, off)
			if d := ctl.validateMachine(r, req); d.Allowed != want {
				t.Errorf("%s -> Running with maxMachines %d: allowed=%v, want %v (%s)", state, max, d.Allowed, want, d.Reason)
			}
		}
	}
}

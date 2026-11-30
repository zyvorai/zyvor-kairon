// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"slices"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func pauseEventReasons(fake *mdbScaleDownServer) []string {
	var out []string
	for _, ev := range fake.events {
		if ev.Reason == "Paused" || ev.Reason == "Resumed" {
			out = append(out, ev.Reason)
		}
	}
	return out
}

// One event per flip of spec.paused, however many reconciles pass in between.
func TestMachineSetPauseEventsOncePerChange(t *testing.T) {
	ctl, fake := newMDBScaleDownController(t)
	ms, owned := scaleDownFixture(1, "Running")
	for _, paused := range []bool{false, true, true, true, false, false} {
		ms.Spec.Paused = paused
		ctl.reconcileMachineSets(context.Background(), []model.MachineSet{ms}, owned)
		ms.Status = fake.patched
	}
	if got := pauseEventReasons(fake); !slices.Equal(got, []string{"Paused", "Resumed"}) {
		t.Fatalf("events = %q", got)
	}
}

// The first step after resuming may fail; the resume is still announced, once.
func TestMachineSetResumedEventWhenTheStepFails(t *testing.T) {
	ctl, fake := newMDBScaleDownController(t)
	fake.failDeletes = true
	ms, owned := scaleDownFixture(0, "Running")
	ms.Status.Paused = true
	for range 2 {
		ctl.reconcileMachineSets(context.Background(), []model.MachineSet{ms}, owned)
		ms.Status = fake.patched
	}
	if ms.Status.Message == "" {
		t.Fatal("want the step to have failed")
	}
	if got := pauseEventReasons(fake); !slices.Equal(got, []string{"Resumed"}) {
		t.Fatalf("events = %q", got)
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

func TestLastWarningSince(t *testing.T) {
	start := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	evs := []model.Event{
		{Type: "Warning", Message: "from an earlier run", LastTimestamp: start.Add(-time.Hour)},
		{Type: "Normal", Message: "frozen", LastTimestamp: start.Add(5 * time.Second)},
		{Type: "Warning", Message: "guest freeze failed: no agent", LastTimestamp: start.Add(10 * time.Second)},
		{Type: "Warning", Message: "newer", FirstTimestamp: start.Add(20 * time.Second)},
	}
	if got := lastWarningSince(evs, start); got != "newer" {
		t.Fatalf("got %q, want the newest Warning since the wait began", got)
	}
	if got := lastWarningSince(evs[:2], start); got != "" {
		t.Fatalf("got %q, want none: the only Warning predates the wait", got)
	}
}

func TestShortMessage(t *testing.T) {
	if got := shortMessage("a\n  b   c", 20); got != "a b c" {
		t.Fatalf("got %q", got)
	}
	if got := shortMessage("abcdefghij", 5); got != "abcd…" {
		t.Fatalf("got %q", got)
	}
}

func TestFreezeFailureSinceOnlyCountsFreezeFailed(t *testing.T) {
	start := time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC)
	evs := []model.Event{
		{Type: "Warning", Reason: "FreezeFailed", Message: "old attempt", LastTimestamp: start.Add(-time.Hour)},
		{Type: "Warning", Reason: "SomethingElse", Message: "unrelated", LastTimestamp: start.Add(3 * time.Second)},
		{Type: "Warning", Reason: "FreezeFailed", Message: "guest freeze failed: QGA not available", LastTimestamp: start.Add(4 * time.Second)},
	}
	if got := freezeFailureSince(evs, start); got != "guest freeze failed: QGA not available" {
		t.Fatalf("got %q", got)
	}
	if got := freezeFailureSince(evs[:2], start); got != "" {
		t.Fatalf("got %q, want none: the only FreezeFailed predates this attempt and the other warning is unrelated", got)
	}
}

func TestWaitPhaseDetailShowsWhyAMachineIsInError(t *testing.T) {
	if got := waitPhaseDetail("Error", "fluxvm POST /v1/vms: HTTP 400: base image does not exist"); got != "phase Error: fluxvm POST /v1/vms: HTTP 400: base image does not exist" {
		t.Fatalf("got %q", got)
	}
	if got := waitPhaseDetail("Starting", "ignored"); got != "phase Starting" {
		t.Fatalf("got %q", got)
	}
	if got := waitPhaseDetail("", ""); got != "phase -" {
		t.Fatalf("got %q", got)
	}
}

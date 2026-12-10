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

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import "testing"

func TestLastEventsKeepsNewest(t *testing.T) {
	evs := []eventSummary{{Reason: "a"}, {Reason: "b"}, {Reason: "c"}}
	if got := lastEvents(evs, 2); len(got) != 2 || got[0].Reason != "b" || got[1].Reason != "c" {
		t.Fatalf("lastEvents(2) = %+v", got)
	}
	if got := lastEvents(evs, 0); len(got) != 3 {
		t.Fatalf("lastEvents(0) must keep all, got %d", len(got))
	}
	if got := lastEvents(evs, 10); len(got) != 3 {
		t.Fatalf("lastEvents(10) must keep all, got %d", len(got))
	}
}

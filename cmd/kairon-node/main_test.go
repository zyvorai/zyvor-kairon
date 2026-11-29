// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import (
	"os"
	"regexp"
	"testing"
	"time"
)

// Only Machine and migration changes wake reconcile; everything else waits for
// the resync, so it must stay short, in the binary and in the chart alike.
func TestResyncIntervalIsShortAndMatchesChart(t *testing.T) {
	if defaultResyncInterval > 30*time.Second {
		t.Fatalf("default resync interval = %s, want at most 30s", defaultResyncInterval)
	}
	values, err := os.ReadFile("../../charts/kairon/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	// The first "interval:" inside the top-level node block.
	found := regexp.MustCompile(`(?ms)^node:\n(?:(?:  .*)?\n)*?  interval: (\S+)`).FindSubmatch(values)
	if found == nil {
		t.Fatal("node.interval not found in the chart values")
	}
	chart, err := time.ParseDuration(string(found[1]))
	if err != nil || chart != defaultResyncInterval {
		t.Fatalf("chart node.interval = %q, binary default = %s", found[1], defaultResyncInterval)
	}
}

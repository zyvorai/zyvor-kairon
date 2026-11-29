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
	// The first "interval:" inside the top-level node block.
	node := regexp.MustCompile(`(?ms)^node:\n(?:(?:  .*)?\n)*?  interval: (\S+)`)
	for _, file := range []string{"values.yaml", "values-production.yaml"} {
		values, err := os.ReadFile("../../charts/kairon/" + file)
		if err != nil {
			t.Fatal(err)
		}
		found := node.FindSubmatch(values)
		if found == nil {
			t.Fatalf("node.interval not found in %s", file)
		}
		chart, err := time.ParseDuration(string(found[1]))
		if err != nil || chart != defaultResyncInterval {
			t.Fatalf("%s node.interval = %q, binary default = %s", file, found[1], defaultResyncInterval)
		}
	}
}

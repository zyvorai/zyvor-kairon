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
// the resync, so it must stay short, in the binary and in the chart. The
// production values trade some delay for less apiserver load.
func TestResyncIntervalIsShortAndMatchesChart(t *testing.T) {
	const longest = 30 * time.Second
	if defaultResyncInterval > longest {
		t.Fatalf("default resync interval = %s, want at most %s", defaultResyncInterval, longest)
	}
	// The first "interval:" inside the top-level node block.
	node := regexp.MustCompile(`(?ms)^node:\n(?:(?:  .*)?\n)*?  interval: (\S+)`)
	for file, want := range map[string]time.Duration{"values.yaml": defaultResyncInterval, "values-production.yaml": longest} {
		values, err := os.ReadFile("../../charts/kairon/" + file)
		if err != nil {
			t.Fatal(err)
		}
		found := node.FindSubmatch(values)
		if found == nil {
			t.Fatalf("node.interval not found in %s", file)
		}
		if got, err := time.ParseDuration(string(found[1])); err != nil || got != want {
			t.Fatalf("%s node.interval = %q, want %s", file, found[1], want)
		}
	}
}

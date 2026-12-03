// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import (
	"math"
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

func TestEnvInt64AndPortRejectOutOfRange(t *testing.T) {
	for v, want := range map[string]int64{"": 7, "x": 7, "-1": 7, "0": 0, "9223372036854775807": math.MaxInt64, "9223372036854775808": 7, "18446744073709551615": 7} {
		t.Setenv("KAIRON_TEST_ENV", v)
		if got := envInt64("KAIRON_TEST_ENV", 7); got != want {
			t.Errorf("envInt64(%q) = %d, want %d", v, got, want)
		}
	}
	for v, want := range map[string]int{"": 9443, "x": 9443, "-1": 9443, "0": 0, "8443": 8443, "65535": 65535, "65536": 9443, "4294967296": 9443} {
		t.Setenv("KAIRON_TEST_ENV", v)
		if got := envPort("KAIRON_TEST_ENV", 9443); got != want {
			t.Errorf("envPort(%q) = %d, want %d", v, got, want)
		}
	}
}

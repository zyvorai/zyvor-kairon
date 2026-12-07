// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import "testing"

func TestParsePortRange(t *testing.T) {
	lo, hi, err := parsePortRange("20000-29999")
	if err != nil || lo != 20000 || hi != 29999 {
		t.Fatalf("got %d %d %v", lo, hi, err)
	}
	for _, bad := range []string{"", "20000", "0-5", "9-3", "a-b", "1-70000"} {
		if _, _, err := parsePortRange(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

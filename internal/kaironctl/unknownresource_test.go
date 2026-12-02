// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"strings"
	"testing"
)

func TestUnknownResourceSuggests(t *testing.T) {
	cases := map[string]string{
		"machin":      `did you mean "machine"`,
		"snapshtos":   `did you mean "snapshot"`,
		"machinesets": `did you mean "machineset"`,
	}
	for in, want := range cases {
		got := unknownResource(in).Error()
		if !strings.Contains(got, want) || !strings.Contains(got, "kaironctl explain") {
			t.Errorf("unknownResource(%q) = %q, want it to contain %q and the explain hint", in, got, want)
		}
	}
	if got := unknownResource("zzzzzzzz").Error(); strings.Contains(got, "did you mean") {
		t.Errorf("no suggestion expected for gibberish, got %q", got)
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import "testing"

func TestValidateForkIdentity(t *testing.T) {
	for _, ok := range []string{"", "unique", "best-effort", "preserve"} {
		if err := ValidateForkIdentity(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"Unique", "best_effort", "none", " preserve"} {
		if err := ValidateForkIdentity(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

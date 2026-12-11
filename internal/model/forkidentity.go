// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"fmt"
	"strings"
)

// ForkIdentityModes are the identity modes FluxVM's fork API accepts.
var ForkIdentityModes = []string{"unique", "best-effort", "preserve"}

// ValidateForkIdentity returns nil for "" (FluxVM's default, unique) and for
// each of ForkIdentityModes.
func ValidateForkIdentity(mode string) error {
	if mode == "" {
		return nil
	}
	for _, m := range ForkIdentityModes {
		if mode == m {
			return nil
		}
	}
	return fmt.Errorf("identity must be one of %s, got %q", strings.Join(ForkIdentityModes, ", "), mode)
}

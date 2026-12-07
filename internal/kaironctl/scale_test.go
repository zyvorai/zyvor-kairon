// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"strings"
	"testing"
)

func TestCheckReplicas(t *testing.T) {
	if err := checkReplicas(0); err != nil {
		t.Fatalf("0 is a valid replica count: %v", err)
	}
	if err := checkReplicas(-1); err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("unset flag: %v", err)
	}
	if err := checkReplicas(-2); err == nil || !strings.Contains(err.Error(), "0 or greater") {
		t.Fatalf("negative flag: %v", err)
	}
}

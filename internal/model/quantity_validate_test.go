// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import "testing"

func TestValidateQuantities(t *testing.T) {
	for _, ok := range []ResourceSpec{{}, {CPU: "2", Memory: "4Gi"}, {CPU: "500m", Memory: "512Mi"}} {
		if err := ValidateQuantities(ok); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	for _, bad := range []ResourceSpec{{CPU: "abc"}, {CPU: "0"}, {Memory: "-1Gi"}, {Memory: "lots"}} {
		if err := ValidateQuantities(bad); err == nil {
			t.Errorf("%+v: want an error", bad)
		}
	}
}

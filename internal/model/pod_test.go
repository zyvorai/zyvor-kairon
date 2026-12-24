// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"encoding/json"
	"testing"
)

func TestPodEffectiveRequests(t *testing.T) {
	c := func(cpu, mem string) string {
		return `{"name":"c","resources":{"requests":{"cpu":"` + cpu + `","memory":"` + mem + `"}}}`
	}
	sidecar := `{"name":"s","restartPolicy":"Always","resources":{"requests":{"cpu":"200m","memory":"100Mi"}}}`
	for _, tc := range []struct {
		name, pod string
		cpu, mib  int64
	}{
		{"containers sum", `{"spec":{"containers":[` + c("250m", "64Mi") + `,` + c("1", "1Gi") + `]}}`, 1250, 1088},
		{"bigger init wins", `{"spec":{"initContainers":[` + c("3", "32Mi") + `],"containers":[` + c("1", "64Mi") + `]}}`, 3000, 64},
		{"sidecar adds to containers", `{"spec":{"initContainers":[` + sidecar + `],"containers":[` + c("1", "64Mi") + `]}}`, 1200, 164},
		{"init runs beside earlier sidecars only", `{"spec":{"initContainers":[` + c("2", "1Mi") + `,` + sidecar + `,` + c("2", "1Mi") + `],"containers":[` + c("100m", "1Mi") + `]}}`, 2200, 101},
		{"pod level replaces containers", `{"spec":{"resources":{"requests":{"cpu":"4"}},"containers":[` + c("1", "64Mi") + `]}}`, 4000, 64},
		{"overhead", `{"spec":{"overhead":{"cpu":"100m","memory":"120Mi"},"containers":[` + c("1", "64Mi") + `]}}`, 1100, 184},
		{"resize not yet applied", `{"spec":{"containers":[` + c("1", "64Mi") + `]},"status":{"containerStatuses":[{"name":"c","allocatedResources":{"cpu":"2"}}]}}`, 2000, 64},
		{"infeasible resize", `{"spec":{"containers":[` + c("64", "64Mi") + `]},"status":{"conditions":[{"type":"PodResizePending","reason":"Infeasible"}],"containerStatuses":[{"name":"c","allocatedResources":{"cpu":"2","memory":"64Mi"}}]}}`, 2000, 64},
		{"decimal and milli-byte forms", `{"spec":{"containers":[` + c("0.5", "134217728000m") + `]}}`, 500, 128},
		{"none", `{"spec":{"containers":[{"name":"c"}]}}`, 0, 0},
	} {
		var p Pod
		if err := json.Unmarshal([]byte(tc.pod), &p); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		cpu, bytes := p.EffectiveRequests()
		if cpu != tc.cpu || bytes>>20 != tc.mib {
			t.Errorf("%s: got %dm %dMi, want %dm %dMi", tc.name, cpu, bytes>>20, tc.cpu, tc.mib)
		}
	}
}

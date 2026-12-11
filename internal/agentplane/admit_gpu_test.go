// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agentplane

import (
	"strings"
	"testing"
)

func agentPoolGPUMachine(extra map[string]string, deviceClaims int) MachineAdmission {
	ann := map[string]string{
		AnnAgentPool: "true",
		AnnImageSign: "cosign:sha256:" + strings.Repeat("cd", 32),
		AnnEgress:    "registry.internal",
	}
	for k, v := range extra {
		ann[k] = v
	}
	return MachineAdmission{
		Namespace: "ml", Name: "gpu-agent", Tenant: "acme",
		ImageDigest:   "sha256:" + strings.Repeat("ab", 32),
		DataplaneMode: "ebpf", DeviceClaims: deviceClaims, Annotations: ann,
	}
}

// An agent-pool Machine (signed image, egress allowlist, eBPF) combined
// with a GPU request is admitted, and the live-migrate refusal still
// applies on top of the agent-pool rules.
func TestAdmitMachineAgentPoolWithGPU(t *testing.T) {
	cases := []struct {
		name    string
		extra   map[string]string
		claims  int
		wantErr string
	}{
		{"gpu count accepted", map[string]string{AnnGPUCount: "2"}, 0, ""},
		{"gpu count zero accepted", map[string]string{AnnGPUCount: "0"}, 0, ""},
		{"device claims alone accepted", nil, 1, ""},
		{"gpu count with live migrate refused", map[string]string{AnnGPUCount: "1", AnnLiveMigrate: "true"}, 0, "live migration"},
		{"device claims with live migrate refused", map[string]string{AnnLiveMigrate: "true"}, 1, "live migration"},
		{"live migrate without any device accepted", map[string]string{AnnLiveMigrate: "true"}, 0, ""},
		{"negative gpu count refused", map[string]string{AnnGPUCount: "-1"}, 0, "negative"},
		{"malformed gpu count refused", map[string]string{AnnGPUCount: "two"}, 0, AnnGPUCount},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := AdmitMachine(agentPoolGPUMachine(tc.extra, tc.claims))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("want accepted, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

// The GPU request must not weaken the agent-pool rules.
func TestAdmitMachineAgentPoolWithGPUKeepsPoolRules(t *testing.T) {
	gpu := map[string]string{AnnGPUCount: "1"}
	m := agentPoolGPUMachine(gpu, 0)
	m.Annotations[AnnEgress] = ""
	if err := AdmitMachine(m); err == nil {
		t.Fatal("agent pool GPU Machine without egress allowlist must fail")
	}
	m = agentPoolGPUMachine(gpu, 0)
	m.DataplaneMode = "iptables"
	if err := AdmitMachine(m); err == nil {
		t.Fatal("agent pool GPU Machine off the ebpf dataplane must fail")
	}
	m = agentPoolGPUMachine(gpu, 0)
	m.Annotations[AnnImageSign] = "nope"
	if err := AdmitMachine(m); err == nil {
		t.Fatal("agent pool GPU Machine with unsigned image must fail")
	}
	m = agentPoolGPUMachine(gpu, 0)
	m.Tenant = ""
	if err := AdmitMachine(m); err == nil {
		t.Fatal("agent pool GPU Machine without tenant must fail")
	}
}

func TestAdmitGPUMIGRequiresCount(t *testing.T) {
	if err := AdmitGPU(GPUClaim{MIG: "1g.10gb"}); err == nil {
		t.Fatal("mig without count must fail")
	}
	if err := AdmitGPU(GPUClaim{Count: 1, MIG: "1g.10gb"}); err != nil {
		t.Fatal(err)
	}
	if err := AdmitGPU(GPUClaim{Count: -1}); err == nil {
		t.Fatal("negative count must fail")
	}
}

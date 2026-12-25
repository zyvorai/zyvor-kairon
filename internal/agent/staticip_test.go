// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func withStaticIP(m *model.Machine) {
	m.Spec.Network = model.NetworkSpec{Mode: "tap", Bridge: "br0", StaticIP: &model.StaticIP{Address: "192.168.10.50/24", Gateway: "192.168.10.1"}}
}

func TestAgentCreatesStaticIPMachineAlongsideSecretCloudInit(t *testing.T) {
	out := runWithSecret(t, secretCase{secret: boundSecret(), machine: withStaticIP})
	for _, want := range []string{model.StaticIPGuestFile, "systemctl try-restart systemd-networkd", `"mac":"` + model.DefaultMAC("prod", "cp-0")} {
		if !strings.Contains(out.createBody, want) {
			t.Fatalf("create request lacks %q: %s", want, out.createBody)
		}
	}
}

func TestAgentRefusesStaticIPAnotherMachineHolds(t *testing.T) {
	holder := model.Machine{
		Metadata: model.ObjectMeta{Name: "db", Namespace: "other"},
		Status:   model.MachineStatus{RuntimeID: "vm-9"},
	}
	withStaticIP(&holder)
	out := runWithSecret(t, secretCase{secret: boundSecret(), machine: withStaticIP, others: []model.Machine{holder}})
	if out.createBody != "" {
		t.Fatalf("created a VM with a taken address: %s", out.createBody)
	}
	ready, _ := model.FindCondition(out.status.Conditions, "Ready")
	if out.status.Phase != "Pending" || ready.Reason != "StaticIPConflict" || !strings.Contains(ready.Message, "other/db") {
		t.Fatalf("status %+v", out.status)
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"fmt"

	"github.com/zyvorai/kairon/internal/model"
)

// staticIPHeldBy says why m must not be created with its static address, or "".
// It lists every Machine, not only this node's: the address is shared by the
// whole network, and the admission webhook that also checks it is optional.
func (a *Agent) staticIPHeldBy(ctx context.Context, m model.Machine) (string, error) {
	if m.Spec.Network.StaticIP == nil {
		return "", nil
	}
	machines, err := a.Kube.ListMachines(ctx)
	if err != nil {
		return "", fmt.Errorf("check spec.network.staticIP against other Machines: %w", err)
	}
	o, taken := model.StaticIPHolder(m, machines)
	if !taken {
		return "", nil
	}
	return fmt.Sprintf("spec.network.staticIP.address %s is already used by Machine %s/%s", m.Spec.Network.StaticIP.Address, o.Namespace(), o.Metadata.Name), nil
}

// reportStaticIPConflict leaves the Machine Pending; the next pass retries.
func (a *Agent) reportStaticIPConflict(ctx context.Context, m model.Machine, why string) error {
	status := m.Status
	status.Phase = "Pending"
	status.NodeName = a.NodeName
	status.Message = why
	status.Conditions = model.SetCondition(status.Conditions, model.Condition{
		Type: "Ready", Status: "False", Reason: "StaticIPConflict", Message: why,
	})
	return a.patchMachineStatusIfChanged(ctx, m, status)
}

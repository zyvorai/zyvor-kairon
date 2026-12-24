// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// reconcileMachineServices keeps the EndpointSlice of every Machine Service
// (see kube.LabelMachineService) on the guest IPs of the Machines it selects.
// A failed list is already reported by reconcileExposedServices, which needs
// the same RBAC, so it is only logged at debug level here.
func (c *Controller) reconcileMachineServices(ctx context.Context, machines []model.Machine) {
	svcs, err := c.Kube.ListMachineServices(ctx)
	if err != nil {
		c.Log.Debug("cannot list Machine Services", "error", err)
		return
	}
	if len(svcs) == 0 {
		return
	}
	// Without the node list a guest could claim a node address, so leave
	// the slices as they are rather than publish unchecked.
	nodes, err := c.Kube.ListNodes(ctx)
	if err != nil {
		c.Log.Error("list nodes for Machine Services failed", "error", err)
		return
	}
	nodeAddresses := map[string]bool{}
	for _, n := range nodes {
		for _, a := range n.Status.Addresses {
			nodeAddresses[a.Address] = true
		}
	}
	for _, svc := range svcs {
		if _, ok := svc.Metadata.Labels[kube.LabelExposeMachine]; ok {
			continue // same slice name; `kaironctl expose MACHINE` owns it
		}
		want, err := kube.DesiredMachineSlice(svc, machines, nodeAddresses)
		if err != nil {
			c.Log.Warn("Machine Service has no endpoints", "namespace", svc.Metadata.Namespace, "service", svc.Metadata.Name, "error", err)
		}
		if _, err := c.Kube.SyncSlice(ctx, svc.Metadata.Namespace, want); err != nil {
			c.Log.Error("Machine Service endpoint sync failed", "namespace", svc.Metadata.Namespace, "service", svc.Metadata.Name, "error", err)
			if c.Metrics != nil {
				c.Metrics.ObserveReconcileItemError("machineservice")
			}
		}
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"

	"github.com/zyvorai/kairon/internal/model"
)

// reportNeverStarted reports Stopped for Machines that are wanted off and
// have no node: kairon-controller never schedules them, so no kairon-node
// would ever write a status and anything waiting for Stopped would wait
// forever. One still waiting on a dependency (notReady, or an unresolved
// instance type) keeps the Pending and reason its resolver wrote, so the two
// never overwrite each other. machines is updated in place, so later status
// writers in the same tick start from what was written here.
func (c *Controller) reportNeverStarted(ctx context.Context, machines []model.Machine, notReady ...map[string]string) {
next:
	for i := range machines {
		m := &machines[i]
		if m.Metadata.DeletionTimestamp != nil || !m.NeverStarted() || machineNeedsInstanceType(*m) {
			continue
		}
		for _, waiting := range notReady {
			if _, ok := waiting[m.Namespace()+"/"+m.Metadata.Name]; ok {
				continue next
			}
		}
		status := m.Status
		status.Phase = "Stopped"
		status.Message = ""
		status.ObservedGeneration = m.Metadata.Generation
		// Nothing is trying to place it, so an earlier attempt's verdict no
		// longer holds; keeping it would also date the next attempt's from
		// then.
		status.Conditions = model.SetCondition(dropCondition(status.Conditions, "Scheduled"), model.Condition{
			Type: "Ready", Status: "False", Reason: "PoweredOff",
		})
		if m.Status.Phase == status.Phase && m.Status.Message == status.Message &&
			m.Status.ObservedGeneration == status.ObservedGeneration && conditionsEqual(m.Status.Conditions, status.Conditions) {
			continue
		}
		// Only the fields owned here; message is nulled explicitly because
		// an omitted field survives a merge patch.
		if err := c.Kube.PatchMachineStatusFields(ctx, m.Namespace(), m.Metadata.Name, map[string]any{
			"phase":              status.Phase,
			"message":            nil,
			"observedGeneration": status.ObservedGeneration,
			"conditions":         status.Conditions,
		}); err != nil {
			c.Log.Error("machine status patch failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", err)
			continue
		}
		m.Status = status
	}
}

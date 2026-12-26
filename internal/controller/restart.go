// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"fmt"
	"sort"

	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/scheduler"
)

// reconcileRestarts admits Machines waiting to start again on the node they
// kept while powered off, by priority, then age, then name, while the node
// has room. Admitted ones are reserved in load and marked in machines, so
// scheduling later in the same pass sees them.
func (c *Controller) reconcileRestarts(ctx context.Context, machines []model.Machine, nodes []model.Node, load map[string]scheduler.NodeLoad, quotaBlocked map[string]string) {
	var waiting []int
	for i, m := range machines {
		switch {
		case m.AwaitingRestart() && !m.RestartAdmitted():
			waiting = append(waiting, i)
		case m.Status.Restart != nil && model.PowerStateFreesCapacity(m.DesiredPowerState()):
			// Powered off again before it started: the answer is stale.
			c.patchRestart(ctx, m, nil)
		}
	}
	sort.Slice(waiting, func(i, j int) bool { return restartsBefore(machines[waiting[i]], machines[waiting[j]]) })
	byName := map[string]model.Node{}
	for _, n := range nodes {
		byName[n.Metadata.Name] = n
	}
	for _, i := range waiting {
		m := machines[i]
		// kairon-node reports a quota block itself; do not hold capacity.
		if quotaBlocked[m.Namespace()+"/"+m.Metadata.Name] != "" {
			continue
		}
		n, found := byName[m.Spec.NodeName]
		ok, why := false, "node is gone"
		if found {
			ok, why = scheduler.Fits(n, m, load[m.Spec.NodeName])
		}
		if !ok {
			message := fmt.Sprintf("node %s: %s", m.Spec.NodeName, why)
			if m.Status.Restart == nil || m.Status.Restart.Message != message {
				c.patchRestart(ctx, m, map[string]any{"admitted": false, "message": message})
			}
			continue
		}
		if !c.patchRestart(ctx, m, map[string]any{"admitted": true, "message": nil}) {
			continue
		}
		scheduler.Reserve(load, m.Spec.NodeName, m)
		machines[i].Status.Restart = &model.RestartStatus{Admitted: true}
	}
}

func (c *Controller) patchRestart(ctx context.Context, m model.Machine, restart any) bool {
	err := c.Kube.PatchMachineStatusFields(ctx, m.Namespace(), m.Metadata.Name, map[string]any{"restart": restart})
	if err != nil {
		c.Log.Error("machine status patch failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", err)
	}
	return err == nil
}

// restartsBefore is the order in which waiting Machines are admitted.
func restartsBefore(a, b model.Machine) bool {
	if a.Spec.Priority != b.Spec.Priority {
		return a.Spec.Priority > b.Spec.Priority
	}
	if !a.Metadata.CreationTimestamp.Equal(b.Metadata.CreationTimestamp) {
		return a.Metadata.CreationTimestamp.Before(b.Metadata.CreationTimestamp)
	}
	return a.Namespace()+"/"+a.Metadata.Name < b.Namespace()+"/"+b.Metadata.Name
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// EvacuationStep is what an operator-invoked evacuation does with one Machine
// assigned to the node.
type EvacuationStep struct {
	Machine model.Machine
	// Held says why the Machine is left where it is. Empty means migrate it.
	Held string
	// Budget is the MachineDisruptionBudget holding it, when one is.
	Budget *model.MachineDisruptionBudget
}

// EvacuationInFlight is the Held reason of an already migrating Machine.
const EvacuationInFlight = "already has a MachineMigration in flight"

// PlanEvacuation decides, for every Machine on node that is not being
// deleted, whether `kaironctl evacuate` and the dashboard may migrate it: one
// that is already migrating, or that a MachineDisruptionBudget protects, is
// held. It does no I/O. There is no override.
func PlanEvacuation(node string, machines []model.Machine, migrations []model.MachineMigration, budgets []model.MachineDisruptionBudget) ([]EvacuationStep, error) {
	// A migration kairon-controller has not picked up yet (no phase) counts:
	// otherwise evacuating twice in a row would exceed a budget.
	pending := make([]model.MachineMigration, len(migrations))
	inFlight := map[string]bool{}
	for i, mig := range migrations {
		if mig.Status.Phase == "" {
			mig.Status.Phase = "Pending"
		}
		pending[i] = mig
		if !isTerminalMigrationPhase(mig.Status.Phase) {
			inFlight[mig.Namespace()+"/"+mig.Spec.MachineName] = true
		}
	}
	states, err := LoadBudgetStates(budgets, machines, pending)
	if err != nil {
		return nil, err
	}
	var steps []EvacuationStep
	for _, m := range machines {
		if m.Spec.NodeName != node || m.Metadata.DeletionTimestamp != nil {
			continue
		}
		step := EvacuationStep{Machine: m}
		if inFlight[m.Namespace()+"/"+m.Metadata.Name] {
			step.Held = EvacuationInFlight
		} else if blocking := admitDisruption(states, m); blocking != nil {
			b := blocking.Budget()
			step.Held, step.Budget = blocking.refusal(), &b
		}
		steps = append(steps, step)
	}
	return steps, nil
}

// LoadEvacuationPlan lists what PlanEvacuation needs, cluster-wide. A list
// that fails is an error: the budgets are never assumed to be empty. A CRD
// that is not installed (not found) has no objects.
func LoadEvacuationPlan(ctx context.Context, kc *kube.Client, node string) ([]EvacuationStep, error) {
	machines, err := kc.ListMachines(ctx)
	if err != nil {
		return nil, err
	}
	migrations, err := kc.ListMachineMigrations(ctx)
	if err != nil && !kube.IsNotFound(err) {
		return nil, err
	}
	budgets, err := kc.ListMachineDisruptionBudgets(ctx)
	if err != nil && !kube.IsNotFound(err) {
		return nil, err
	}
	return PlanEvacuation(node, machines, migrations, budgets)
}

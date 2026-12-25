// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// Ready condition reasons while the runtime is left alone.
const (
	heldRestoring     = "Restoring"
	heldByOperation   = "OperationInProgress"
	heldBackupRestore = "BackupRestoreInProgress"
	heldQuota         = "QuotaBlocked"
	heldCapacity      = "RestartNotAdmitted"
)

// reportHeld says why this tick leaves the runtime alone. The phase is left as
// last observed.
func (a *Agent) reportHeld(ctx context.Context, m model.Machine, reason, message string) error {
	status := m.Status
	status.Message = message
	status.Conditions = model.SetCondition(status.Conditions, model.Condition{
		Type: "Ready", Status: "False", Reason: reason, Message: message,
	})
	return a.patchMachineStatusIfChanged(ctx, m, status)
}

func (a *Agent) reportRuntimeHold(ctx context.Context, m model.Machine, hold model.RuntimeHold) error {
	reason := heldByOperation
	if hold.Operation == model.RuntimeHoldRestore {
		reason = heldRestoring
	}
	return a.reportHeld(ctx, m, reason, fmt.Sprintf("%s in progress; leaving the runtime alone until it finishes, or until %s at the latest",
		hold.Operation, hold.ExpiresAt.UTC().Format(time.RFC3339)))
}

// mayStart is asked once a runtime was seen not running, before starting it.
// The Machine in hand was listed at the start of the tick, so a hold set since
// then, by whoever has just stopped the runtime, is only on a fresh read. A
// disk restore from a backup holds the runtime too: it overwrites the disks
// the VM would boot from.
func (a *Agent) mayStart(ctx context.Context, m model.Machine, seen *fluxvm.Record) (bool, error) {
	fresh, err := a.Kube.GetMachine(ctx, m.Namespace(), m.Metadata.Name)
	if err != nil {
		return false, fmt.Errorf("check for an operation in progress before starting: %w", err)
	}
	if hold, ok := model.ActiveRuntimeHold(fresh.Metadata, time.Now()); ok {
		return false, a.reportRuntimeHold(ctx, m, hold)
	}
	restore, err := a.runningDiskRestore(ctx, m)
	if err != nil {
		return false, fmt.Errorf("check for a backup restore before starting: %w", err)
	}
	if restore != "" {
		return false, a.reportHeld(ctx, m, heldBackupRestore, "not starting: MachineBackupRestore "+restore+" is writing this Machine's disks")
	}
	// Whoever held it may have finished, and started it, since it was seen.
	now, err := a.Flux.Get(ctx, seen.ID())
	if err != nil {
		return false, err
	}
	return now.Status == seen.Status, nil
}

// runningDiskRestore names the MachineBackupRestore copying into m's disks on
// this node, if any. reconcileBackups ends one whose copy is gone, so this
// cannot hold a Machine down for good.
func (a *Agent) runningDiskRestore(ctx context.Context, m model.Machine) (string, error) {
	restores, err := a.Kube.ListMachineBackupRestores(ctx)
	if kube.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, r := range restores {
		if r.Namespace() == m.Namespace() && r.Status.MachineName == m.Metadata.Name && r.Status.NodeName == a.NodeName &&
			r.Status.Disk != nil && r.Status.Disk.Phase == model.BackupRunning {
			return r.Metadata.Name, nil
		}
	}
	return "", nil
}

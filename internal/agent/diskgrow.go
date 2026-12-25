// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"fmt"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/model"
)

// reconcileRootDiskGrowth grows a running Machine's root disk when
// spec.image.diskSize is raised past it, through FluxVM's disk resize. Only
// the qemu backend resizes a running VM's root disk, and only a node-local
// one: a spec.volumes disk belongs to its volume. Data disks (spec.disks)
// are attached from existing volumes, which FluxVM refuses to resize, so
// they are not handled here. The guest grows its own partition and file
// system. status.rootDiskSizeGiB remembers the size so FluxVM is not asked
// on every pass.
func (a *Agent) reconcileRootDiskGrowth(ctx context.Context, m model.Machine, rec *fluxvm.Record, status *model.MachineStatus, freshlyCreated bool) error {
	if freshlyCreated {
		// A new disk: what was recorded belongs to an earlier one.
		status.RootDiskSizeGiB = 0
		return nil
	}
	if m.Spec.Image.DiskSize == "" || m.Spec.Sandbox != nil || normalizePhase(rec.Status) != "Running" {
		return nil
	}
	want, err := model.ParseDiskSizeGiB(m.Spec.Image.DiskSize)
	if err != nil {
		return fmt.Errorf("spec.image.diskSize: %w", err)
	}
	if status.RootDiskSizeGiB >= want {
		if _, ok := model.FindCondition(status.Conditions, model.ConditionRootDiskResized); ok {
			setRootDiskCondition(status, "True", "Grown", fmt.Sprintf("the root disk is %d GiB", status.RootDiskSizeGiB))
		}
		return nil
	}
	var unsupported string
	switch {
	case len(m.Spec.Volumes) > 0:
		unsupported = "the root disk is a spec.volumes volume, which Kairon does not grow"
	case rec.Backend != "" && rec.Backend != "qemu":
		unsupported = fmt.Sprintf("the %s backend cannot grow the root disk of a running VM", rec.Backend)
	}
	// An unsupported disk is measured once, to tell whether it is already
	// big enough.
	if unsupported == "" || status.RootDiskSizeGiB == 0 {
		disks, err := a.Flux.ListDisks(ctx, rec.ID())
		if err != nil {
			if unsupported != "" {
				setRootDiskCondition(status, "False", "GrowthNotSupported", unsupported)
				return nil
			}
			return fmt.Errorf("root disk size: list disks: %w", err)
		}
		for _, d := range disks {
			if d.Name == "root" {
				status.RootDiskSizeGiB = d.SizeBytes >> 30
			}
		}
		if status.RootDiskSizeGiB >= want {
			return nil
		}
	}
	if unsupported != "" {
		setRootDiskCondition(status, "False", "GrowthNotSupported", unsupported)
		return nil
	}
	// A refusal is not retried every pass; asking for another size is.
	key := fmt.Sprintf("rootdisk/%s/%d", rec.ID(), want)
	if err := a.recentFailure(key, startRetryDelay); err != nil {
		return err
	}
	disk, err := a.Flux.ResizeDisk(ctx, rec.ID(), "root", want)
	if err != nil {
		err = fmt.Errorf("grow root disk to %d GiB: %w", want, err)
		a.rememberFailure(key, err)
		setRootDiskCondition(status, "False", "ResizeFailed", err.Error())
		return err
	}
	status.RootDiskSizeGiB = max(disk.SizeBytes>>30, want)
	setRootDiskCondition(status, "True", "Grown",
		fmt.Sprintf("the root disk is %d GiB; grow the partition and file system inside the guest", status.RootDiskSizeGiB))
	a.Log.Info("grew root disk", "machine", m.Metadata.Name, "namespace", m.Namespace(), "sizeGiB", status.RootDiskSizeGiB)
	return nil
}

func setRootDiskCondition(status *model.MachineStatus, state, reason, message string) {
	status.Conditions = model.SetCondition(status.Conditions, model.Condition{
		Type: model.ConditionRootDiskResized, Status: state, Reason: reason, Message: message,
	})
}

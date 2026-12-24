// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// A Machine booted from spec.image has its disk inside the FluxVM VM record,
// which FluxVM deletes with the VM. So keeping the disk across Stop means
// keeping the record: Stop powers it off, and only deleting the Machine (or
// spec.image.onStop: Discard) deletes it.

// keepsRuntime reports whether Stop must power rec off rather than delete it.
func keepsRuntime(m model.Machine, rec *fluxvm.Record) bool {
	if !m.KeepsRootDisk() || rec == nil || rec.ID() == "" || isCreating(rec) {
		return false
	}
	// A create that never succeeded wrote nothing worth keeping.
	return m.Status.RootDisk != nil || !strings.EqualFold(rec.Status, "failed")
}

// recordRootDisk notes which node holds m's disk and what it was made from.
func (a *Agent) recordRootDisk(m model.Machine, status *model.MachineStatus, rec *fluxvm.Record, imageKey string) {
	if !m.KeepsRootDisk() {
		if d := status.RootDisk; d != nil && d.NodeName == a.NodeName {
			status.RootDisk = nil
		}
		return
	}
	if status.RootDisk != nil {
		// Keep the image the disk was made from, not the one spec names now.
		status.RootDisk = &model.RootDiskStatus{NodeName: a.NodeName, Image: status.RootDisk.Image}
		return
	}
	switch normalizePhase(rec.Status) {
	case "Running", "Paused", "Stopped":
		status.RootDisk = &model.RootDiskStatus{NodeName: a.NodeName, Image: imageKey}
	}
}

// rootDiskGate stops a create or start that would silently lose or replace a
// kept disk. It reports true when it has set the Machine to Blocked.
func (a *Agent) rootDiskGate(ctx context.Context, m model.Machine, rec *fluxvm.Record, imageKey string) (bool, error) {
	d := m.Status.RootDisk
	if d == nil || !m.KeepsRootDisk() {
		return false, nil
	}
	const discard = "set spec.image.onStop: Discard to boot a new disk from spec.image"
	var reason, msg string
	switch {
	case rec == nil && d.NodeName != a.NodeName:
		reason = "RootDiskOnAnotherNode"
		msg = fmt.Sprintf("the root disk is on node %s; move the Machine back, or %s", d.NodeName, discard)
	case rec == nil:
		reason = "RootDiskMissing"
		msg = "the FluxVM VM holding the root disk is gone from this node; " + discard
	case d.Image != imageKey && normalizePhase(rec.Status) != "Running" && normalizePhase(rec.Status) != "Paused":
		reason = "RootImageChanged"
		msg = "spec.image changed since the root disk was made; restore it to start the existing disk, or set powerState Stopped with spec.image.onStop: Discard, then Running"
	default:
		return false, nil
	}
	status := m.Status
	status.Phase = "Blocked"
	status.NodeName = a.NodeName
	status.Message = msg
	status.Conditions = model.SetCondition(status.Conditions, model.Condition{
		Type: "Ready", Status: "False", Reason: reason, Message: msg,
	})
	return true, a.patchMachineStatusIfChanged(ctx, m, status)
}

// awaitForeignDisk holds the deletion of a Machine whose disk is on another
// node until that node has removed it (see sweepRootDisks), or is gone.
func (a *Agent) awaitForeignDisk(ctx context.Context, m model.Machine) error {
	d := m.Status.RootDisk
	if d == nil || d.NodeName == "" || d.NodeName == a.NodeName {
		return nil
	}
	if _, err := a.Kube.GetNode(ctx, d.NodeName); kube.IsNotFound(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("check node %s holding the root disk: %w", d.NodeName, err)
	}
	return fmt.Errorf("waiting for node %s to delete this Machine's root disk", d.NodeName)
}

const rootDiskSweepEvery = time.Minute

// sweepRootDisks removes disks this node keeps for Machines that have moved
// away and are now being deleted or set to Discard, and counts the powered-off
// VMs no Machine claims. Those orphans are reported, never deleted: a restored
// or recreated cluster looks exactly the same.
func (a *Agent) sweepRootDisks(ctx context.Context) {
	if a.Kube == nil || a.Flux == nil {
		return
	}
	if a.rootDiskSweptAt.IsZero() {
		a.rootDiskSweptAt = time.Now()
		return
	}
	if time.Since(a.rootDiskSweptAt) < rootDiskSweepEvery {
		return
	}
	a.rootDiskSweptAt = time.Now()
	recs, err := a.Flux.ListVMs(ctx)
	if err != nil {
		a.log().Debug("FluxVM VM list failed", "error", err)
		return
	}
	// Listed after the VMs, so a Machine created in between is not an orphan.
	machines, err := a.Kube.ListMachines(ctx)
	if err != nil {
		a.log().Warn("machine list for root disk sweep failed", "error", err)
		return
	}
	byRuntime := make(map[string]model.Machine, len(machines))
	for _, m := range machines {
		byRuntime[m.RuntimeName()] = m
	}
	kept, orphans := 0, 0
	for _, r := range recs {
		if !strings.HasPrefix(r.Name, "kairon-") || r.Hibernation != nil || normalizePhase(r.Status) != "Stopped" {
			continue
		}
		m, ok := byRuntime[r.Name]
		if !ok {
			orphans++
			a.log().Warn("powered-off FluxVM VM has no Machine; its disk uses space until removed", "runtime", r.Name, "runtimeID", r.ID(), "disk", r.Disk)
			continue
		}
		d := m.Status.RootDisk
		if d == nil || d.NodeName != a.NodeName {
			continue
		}
		if m.Spec.NodeName == a.NodeName || (m.Metadata.DeletionTimestamp == nil && m.Spec.Image.OnStop != model.DiskOnStopDiscard) {
			kept++
			continue
		}
		if err := a.Flux.Delete(ctx, r.ID()); err != nil {
			a.log().Warn("delete of a moved Machine's root disk failed", "runtimeID", r.ID(), "error", err)
			continue
		}
		if err := a.Kube.PatchMachineStatusFields(ctx, m.Namespace(), m.Metadata.Name, map[string]any{"rootDisk": nil}); err != nil {
			a.log().Warn("clearing status.rootDisk failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", err)
		}
	}
	// A disk already removed (a crash between the two writes above).
	for _, m := range machines {
		d := m.Status.RootDisk
		if d == nil || d.NodeName != a.NodeName || m.Spec.NodeName == a.NodeName || m.Metadata.DeletionTimestamp == nil {
			continue
		}
		if rec, err := a.Flux.LookupByName(ctx, m.RuntimeName()); err == nil && rec == nil {
			if err := a.Kube.PatchMachineStatusFields(ctx, m.Namespace(), m.Metadata.Name, map[string]any{"rootDisk": nil}); err != nil {
				a.log().Warn("clearing status.rootDisk failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", err)
			}
		}
	}
	if a.Metrics != nil {
		a.Metrics.ObserveRootDisks(kept, orphans)
	}
}

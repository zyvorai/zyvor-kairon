// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// Deleting a MachineSnapshot releases the CSI VolumeSnapshots Kairon created
// for it. This is a finalizer (model.FinalizerVolumeSnapshots), not an
// ownerReference on the VolumeSnapshots: garbage collection cannot wait for a
// restore that is still reading a VolumeSnapshot, cannot honour a retention
// annotation set after the VolumeSnapshot was created, and would delete
// backup data on any removal of the owner object (including a CRD removal
// while kairon-controller is not running). A finalizer fails the other way:
// without the controller the MachineSnapshot stays Terminating and the data
// stays.
//
// What the storage backend does when a VolumeSnapshot is deleted is still
// the VolumeSnapshotClass's deletionPolicy; VolumeSnapshotContents are never
// touched here.

// maxLabelValue is the Kubernetes label value limit.
const maxLabelValue = 63

func (c *Controller) retainsVolumeSnapshots(snapshot model.MachineSnapshot) bool {
	return c.RetainVolumeSnapshots || model.RetainsVolumeSnapshots(snapshot.Metadata.Annotations)
}

// ensureVolumeSnapshotFinalizer adds FinalizerVolumeSnapshots, both to new
// MachineSnapshots (before any VolumeSnapshot is created) and to ones that
// predate it. It reports whether the finalizer is in place or not wanted.
func (c *Controller) ensureVolumeSnapshotFinalizer(ctx context.Context, snapshot *model.MachineSnapshot) bool {
	if c.retainsVolumeSnapshots(*snapshot) || model.HasFinalizerList(snapshot.Metadata.Finalizers, model.FinalizerVolumeSnapshots) {
		return true
	}
	finals := append(append([]string{}, snapshot.Metadata.Finalizers...), model.FinalizerVolumeSnapshots)
	patch := map[string]any{"metadata": map[string]any{"finalizers": finals}}
	if err := c.Kube.PatchMachineSnapshot(ctx, snapshot.Namespace(), snapshot.Metadata.Name, patch); err != nil {
		// Not returned: that would mark a good snapshot Failed over a
		// transient patch error.
		c.Log.Warn("adding the volume snapshot finalizer failed; retrying next tick", "namespace", snapshot.Namespace(), "snapshot", snapshot.Metadata.Name, "error", err)
		return false
	}
	snapshot.Metadata.Finalizers = finals
	return true
}

// ownsVolumeSnapshot reports whether Kairon created vs for this
// MachineSnapshot. A VolumeSnapshot that merely has the expected name (the
// controller adopts such an object instead of creating one) is not owned.
func ownsVolumeSnapshot(snapshot model.MachineSnapshot, vs model.VolumeSnapshot) bool {
	if vs.Metadata.Labels[model.LabelSnapshot] != snapshot.Metadata.Name ||
		vs.Metadata.Labels[model.LabelSnapshotMachine] != snapshot.Spec.MachineName {
		return false
	}
	if uid := vs.Metadata.Annotations[model.AnnotationSnapshotUID]; uid != "" {
		return uid == snapshot.Metadata.UID
	}
	// Created before the UID was recorded: one older than this
	// MachineSnapshot belongs to an earlier object of the same name.
	return vs.Metadata.CreationTimestamp.IsZero() || !vs.Metadata.CreationTimestamp.Before(snapshot.Metadata.CreationTimestamp)
}

// ownedVolumeSnapshots finds the VolumeSnapshots Kairon created for
// snapshot, by label and by status (a failed snapshot may not list all of
// them in status). A cluster without the VolumeSnapshot API has none.
func (c *Controller) ownedVolumeSnapshots(ctx context.Context, snapshot model.MachineSnapshot) ([]model.VolumeSnapshot, error) {
	return OwnedVolumeSnapshots(ctx, c.Kube, snapshot)
}

// OwnedVolumeSnapshots is ownedVolumeSnapshots for any client.
func OwnedVolumeSnapshots(ctx context.Context, kc *kube.Client, snapshot model.MachineSnapshot) ([]model.VolumeSnapshot, error) {
	ns := snapshot.Namespace()
	found := map[string]model.VolumeSnapshot{}
	if len(snapshot.Metadata.Name) <= maxLabelValue {
		list, err := kc.ListVolumeSnapshots(ctx, ns, model.LabelSnapshot+"="+snapshot.Metadata.Name)
		if kube.IsNotFound(err) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("list VolumeSnapshots: %w", err)
		}
		for _, vs := range list {
			found[vs.Metadata.Name] = vs
		}
	}
	for _, ref := range snapshot.Status.VolumeSnapshots {
		if ref.AtlasJobID != "" || ref.AtlasSnapshotID != "" || ref.VolumeSnapshotName == "" {
			continue
		}
		if _, ok := found[ref.VolumeSnapshotName]; ok {
			continue
		}
		vs, err := kc.GetVolumeSnapshot(ctx, ns, ref.VolumeSnapshotName)
		if kube.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("get VolumeSnapshot %s: %w", ref.VolumeSnapshotName, err)
		}
		found[vs.Metadata.Name] = vs
	}
	var out []model.VolumeSnapshot
	for _, vs := range found {
		if vs.Metadata.DeletionTimestamp == nil && ownsVolumeSnapshot(snapshot, vs) {
			out = append(out, vs)
		}
	}
	slices.SortFunc(out, func(a, b model.VolumeSnapshot) int { return strings.Compare(a.Metadata.Name, b.Metadata.Name) })
	return out, nil
}

// restoreRequestedAfterDeletion reports a restore made once its
// MachineSnapshot was already being deleted. It is refused, and does not
// hold the deletion.
func restoreRequestedAfterDeletion(restore model.MachineSnapshotRestore, snapshot model.MachineSnapshot) bool {
	return snapshot.Metadata.DeletionTimestamp != nil && restore.Metadata.CreationTimestamp.After(*snapshot.Metadata.DeletionTimestamp)
}

// snapshotInUse names what still needs this MachineSnapshot's data: an
// unfinished MachineSnapshotRestore, or a PersistentVolumeClaim that is not
// yet provisioned from one of its VolumeSnapshots (a clone, a rehearsal, a
// claim waiting for its first consumer).
func (c *Controller) snapshotInUse(ctx context.Context, snapshot model.MachineSnapshot, owned []model.VolumeSnapshot) (string, error) {
	ns := snapshot.Namespace()
	// A snapshot that never became ready cannot be restored from; its
	// restores only wait, and must not pin it.
	if snapshot.Status.ReadyToUse {
		restores, err := c.Kube.ListMachineSnapshotRestoresNamespace(ctx, ns)
		if err != nil && !kube.IsNotFound(err) {
			return "", fmt.Errorf("list MachineSnapshotRestores: %w", err)
		}
		if held := RestoreHoldingSnapshot(snapshot, restores); held != "" {
			return held, nil
		}
	}
	if len(owned) == 0 {
		return "", nil
	}
	claims, err := c.Kube.ListPersistentVolumeClaims(ctx, ns)
	if err != nil {
		return "", fmt.Errorf("list PersistentVolumeClaims: %w", err)
	}
	return ClaimHoldingSnapshot(owned, claims), nil
}

// RestoreHoldingSnapshot names the unfinished restore that holds a ready
// snapshot's deletion, or "".
func RestoreHoldingSnapshot(snapshot model.MachineSnapshot, restores []model.MachineSnapshotRestore) string {
	for _, r := range restores {
		if r.Spec.SnapshotName != snapshot.Metadata.Name || r.Status.Phase == "Succeeded" || r.Status.Phase == "Failed" {
			continue
		}
		if !restoreRequestedAfterDeletion(r, snapshot) {
			return fmt.Sprintf("MachineSnapshotRestore %s has not finished", r.Metadata.Name)
		}
	}
	return ""
}

// ClaimHoldingSnapshot names the claim still to be provisioned from one of
// owned, or "".
func ClaimHoldingSnapshot(owned []model.VolumeSnapshot, claims []model.PersistentVolumeClaim) string {
	for _, pvc := range claims {
		if pvc.Status.Phase == "Bound" || pvc.Status.Phase == "Lost" {
			continue
		}
		for _, src := range []*model.TypedLocalObjectReference{pvc.Spec.DataSource, pvc.Spec.DataSourceRef} {
			if src == nil || src.Kind != "VolumeSnapshot" {
				continue
			}
			if slices.ContainsFunc(owned, func(vs model.VolumeSnapshot) bool { return vs.Metadata.Name == src.Name }) {
				return fmt.Sprintf("PersistentVolumeClaim %s is not yet provisioned from VolumeSnapshot %s", pvc.Metadata.Name, src.Name)
			}
		}
	}
	return ""
}

// releaseSnapshotData deletes what a deleted MachineSnapshot holds in
// storage and drops the matching finalizers. Safe to repeat.
func (c *Controller) releaseSnapshotData(ctx context.Context, snapshot *model.MachineSnapshot) error {
	hasCSI := model.HasFinalizerList(snapshot.Metadata.Finalizers, model.FinalizerVolumeSnapshots)
	hasAtlas := model.HasFinalizerList(snapshot.Metadata.Finalizers, model.FinalizerAtlasSnapshots)
	if !hasCSI && !hasAtlas {
		return nil
	}
	var owned []model.VolumeSnapshot
	retain := c.retainsVolumeSnapshots(*snapshot)
	if hasCSI && !retain {
		var err error
		if owned, err = c.ownedVolumeSnapshots(ctx, *snapshot); err != nil {
			return err
		}
	}
	if hasAtlas || len(owned) > 0 {
		inUse, err := c.snapshotInUse(ctx, *snapshot, owned)
		if err != nil {
			return err
		}
		if inUse != "" {
			return c.noteSnapshotDeletion(ctx, *snapshot, "deletion is waiting: "+inUse+"; let it finish, or delete it to proceed")
		}
	}
	if hasCSI {
		for _, vs := range owned {
			if err := c.Kube.DeleteVolumeSnapshot(ctx, snapshot.Namespace(), vs.Metadata.Name); err != nil && !kube.IsNotFound(err) {
				return fmt.Errorf("delete VolumeSnapshot %s: %w", vs.Metadata.Name, err)
			}
			c.Log.Info("released VolumeSnapshot", "namespace", snapshot.Namespace(), "snapshot", snapshot.Metadata.Name, "volumeSnapshot", vs.Metadata.Name)
		}
		if retain {
			c.Log.Info("retaining VolumeSnapshots of deleted MachineSnapshot", "namespace", snapshot.Namespace(), "snapshot", snapshot.Metadata.Name)
		}
		finals := model.RemoveFinalizer(snapshot.Metadata.Finalizers, model.FinalizerVolumeSnapshots)
		patch := map[string]any{"metadata": map[string]any{"finalizers": finals}}
		if err := c.Kube.PatchMachineSnapshot(ctx, snapshot.Namespace(), snapshot.Metadata.Name, patch); err != nil && !kube.IsNotFound(err) {
			return fmt.Errorf("remove volume snapshot finalizer: %w", err)
		}
		snapshot.Metadata.Finalizers = finals
	}
	if hasAtlas {
		return c.releaseAtlasSnapshots(ctx, snapshot)
	}
	return nil
}

// noteSnapshotDeletion says in status.message why a deletion has not
// finished. Phase and readyToUse are left alone: a restore holding the
// deletion still reads them.
func (c *Controller) noteSnapshotDeletion(ctx context.Context, snapshot model.MachineSnapshot, message string) error {
	if snapshot.Status.Message == message {
		return nil
	}
	c.Log.Warn("snapshot deletion held", "namespace", snapshot.Namespace(), "snapshot", snapshot.Metadata.Name, "reason", message)
	status := snapshot.Status
	status.Message = message
	return c.Kube.PatchMachineSnapshotStatus(ctx, snapshot.Namespace(), snapshot.Metadata.Name, status)
}

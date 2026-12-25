// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package blastradius

import (
	"context"
	"strings"

	"github.com/zyvorai/kairon/internal/controller"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// Evacuation previews moving every Machine off node, with the same plan
// `kaironctl evacuate` and the dashboard act on. The caller checks that it
// may see every Machine on the node.
func Evacuation(node string, steps []controller.EvacuationStep, o Options) *Report {
	r := newReport(Evacuate, "node/"+node)
	r.checked("Machines on the node")
	r.checked("migrations")
	r.checked("disruption budgets")
	for _, step := range steps {
		m := step.Machine
		name := m.Namespace() + "/" + m.Metadata.Name
		if step.Held != "" {
			why := step.Held
			if step.Budget != nil && !o.visible(step.Budget.Namespace()) {
				why = "a MachineDisruptionBudget in another namespace has 0 disruptions allowed"
			}
			r.add("Machine", name, Held, "stays on the node: "+why)
			continue
		}
		claims := claimNames(m)
		switch {
		case len(m.Spec.Volumes) == 0 && m.HasKeptDisk():
			r.add("Machine", name, Held, "a migration is created, but a cold move is refused: "+model.KeptDiskBlocksMove)
			continue
		case len(m.Spec.Volumes) == 0 && !m.KeepsRootDisk() && (m.Status.RootDisk != nil || m.Status.RuntimeID != ""):
			r.add("Machine", name, Lost, "stopped and started on another node; its local root disk is discarded and it boots from the image")
		case len(claims) > 0:
			r.add("Machine", name, Interrupted, "stopped, moved and started again; keeps PersistentVolumeClaim "+strings.Join(claims, ", "))
		default:
			r.add("Machine", name, Interrupted, "stopped, moved and started again")
		}
		if list := forwardList(m); list != "" {
			r.add("PortForwards", name, Changes, list+" move to the target node's address")
		}
	}
	return r
}

// EvacuationServices adds the Services that lose a backend while the moved
// Machines of steps are down.
func EvacuationServices(ctx context.Context, kc *kube.Client, r *Report, steps []controller.EvacuationStep) {
	byNamespace := map[string][]model.Machine{}
	var order []string
	for _, s := range steps {
		if s.Held != "" {
			continue
		}
		ns := s.Machine.Namespace()
		if byNamespace[ns] == nil {
			order = append(order, ns)
		}
		byNamespace[ns] = append(byNamespace[ns], s.Machine)
	}
	for _, ns := range order {
		services, err := kc.ListServicesNamespace(ctx, ns)
		if !r.read("Services in "+ns, err) {
			continue
		}
		for _, s := range services {
			var hit []string
			for _, m := range byNamespace[ns] {
				name := m.Metadata.Name
				selector, err := kube.ParseMachineSelector(s.Metadata.Annotations[kube.AnnotationMachineSelector])
				selected := s.Metadata.Labels[kube.LabelMachineService] != "" && err == nil && model.LabelsMatch(m.Metadata.Labels, selector)
				if selected || s.Metadata.Labels[kube.LabelExposeMachine] == name || s.Metadata.Labels[kube.LabelGatewayAccess] == name || ownedByMachine(s.Metadata.OwnerReferences, m) {
					hit = append(hit, name)
				}
			}
			if len(hit) > 0 {
				r.add("Service", ns+"/"+s.Metadata.Name, Interrupted, "loses "+strings.Join(hit, ", ")+" as a backend while down")
			}
		}
	}
}

// PreviewEvacuation reads the plan and builds the report. visibleMachines
// false means a Machine on the node is in a namespace the caller may not see,
// and ok is then false.
func PreviewEvacuation(ctx context.Context, kc *kube.Client, node string, o Options) (r *Report, ok bool) {
	steps, err := controller.LoadEvacuationPlan(ctx, kc, node)
	if err != nil {
		r = newReport(Evacuate, "node/"+node)
		r.unchecked("the Machines, migrations and disruption budgets an evacuation reads", err)
		return r, true
	}
	for _, s := range steps {
		if !o.visible(s.Machine.Namespace()) {
			return nil, false
		}
	}
	r = Evacuation(node, steps, o)
	EvacuationServices(ctx, kc, r, steps)
	return r, true
}

// Snapshot previews deleting a MachineSnapshot, which the caller has just
// read, by the rules kairon-controller releases its data by.
func Snapshot(ctx context.Context, kc *kube.Client, s model.MachineSnapshot) *Report {
	ns, name := s.Namespace(), s.Metadata.Name
	r := newReport(DeleteSnapshot, "snapshot/"+ns+"/"+name)
	r.add("MachineSnapshot", name, Deleted, "it can no longer be restored from; this cannot be undone")

	var restores []model.MachineSnapshotRestore
	restores, err := kc.ListMachineSnapshotRestoresNamespace(ctx, ns)
	if r.readCRD("restores", err) {
		for _, x := range restores {
			if x.Spec.SnapshotName == name && x.Status.Phase != "Succeeded" && x.Status.Phase != "Failed" {
				detail := "uses this snapshot and has not finished"
				if s.Status.ReadyToUse && controller.RestoreHoldingSnapshot(s, []model.MachineSnapshotRestore{x}) != "" {
					detail += "; the deletion waits for it"
				}
				r.add("MachineSnapshotRestore", x.Metadata.Name, Note, detail)
			}
		}
	}

	retain := model.RetainsVolumeSnapshots(s.Metadata.Annotations)
	releases := model.HasFinalizerList(s.Metadata.Finalizers, model.FinalizerVolumeSnapshots)
	owned, err := controller.OwnedVolumeSnapshots(ctx, kc, s)
	if r.read("VolumeSnapshots", err) {
		for _, vs := range owned {
			switch {
			case retain:
				r.add("VolumeSnapshot", vs.Metadata.Name, Kept, "the MachineSnapshot is set to retain")
			case !releases:
				r.add("VolumeSnapshot", vs.Metadata.Name, Kept, "the MachineSnapshot has no release finalizer")
			default:
				r.add("VolumeSnapshot", vs.Metadata.Name, Deleted, "unless kairon-controller is set to retain them; the stored data follows the VolumeSnapshotClass deletionPolicy (not checked)")
			}
		}
		if releases && !retain && len(owned) > 0 {
			claims, err := kc.ListPersistentVolumeClaims(ctx, ns)
			if r.read("claims still being provisioned from it", err) {
				if held := controller.ClaimHoldingSnapshot(owned, claims); held != "" {
					r.add("PersistentVolumeClaim", "", Note, "the deletion waits: "+held)
				}
			}
		}
	}
	if model.HasFinalizerList(s.Metadata.Finalizers, model.FinalizerAtlasSnapshots) {
		for _, ref := range s.Status.VolumeSnapshots {
			if ref.AtlasSnapshotID != "" {
				r.add("AtlasSnapshot", ref.AtlasSnapshotID, Deleted, "Kairon deletes its Atlas snapshot")
			}
		}
	}
	return r
}

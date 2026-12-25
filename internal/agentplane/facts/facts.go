// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package facts reads the cluster state agentplane.Diagnose needs. It
// only reads; agentplane itself stays free of apiserver calls.
package facts

import (
	"context"
	"fmt"
	"strings"

	"github.com/zyvorai/kairon/internal/agentplane"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// maxEvents keeps the newest events so one noisy object cannot flood a
// diagnosis or a model prompt.
const maxEvents = 50

const labelTenant = agentplane.LabelTenant

// Subject is what Gather read: the facts plus the owning tenant (the
// Machine's tenant label, also for a migration) for scoping callers.
type Subject struct {
	Facts  agentplane.DiagnoseFacts
	Tenant string
}

// Gather reads one Machine, MachineMigration or MachineSnapshot and its
// Events. An Events read that fails is recorded in Facts.Unread. It reads no
// Node: a caller allowed to see nodes adds that with AddNode.
func Gather(ctx context.Context, kc *kube.Client, kind, namespace, name string) (Subject, error) {
	var s Subject
	f := &s.Facts
	f.Namespace, f.Name = namespace, name
	var eventKind string
	switch strings.ToLower(kind) {
	case "machine", "machines", "vm":
		m, err := kc.GetMachine(ctx, namespace, name)
		if err != nil {
			return s, err
		}
		f.Kind, eventKind = "Machine", "Machine"
		f.Phase, f.Message = m.Status.Phase, m.Status.Message
		f.PowerState = m.DesiredPowerState()
		f.NodeName = m.Status.NodeName
		if f.NodeName == "" {
			f.NodeName = m.Spec.NodeName
		}
		setMeta(f, m.Metadata)
		for _, c := range m.Status.Conditions {
			f.Conditions = append(f.Conditions, agentplane.FactCondition{Type: c.Type, Status: c.Status, Reason: c.Reason, Message: c.Message, Since: c.LastTransitionTime})
		}
		s.Tenant = m.Metadata.Labels[labelTenant]
	case "migration", "migrations", "machinemigration":
		mig, err := kc.GetMachineMigration(ctx, namespace, name)
		if err != nil {
			return s, err
		}
		f.Kind, eventKind = "Migration", "MachineMigration"
		f.Phase, f.Message = mig.Status.Phase, mig.Status.Message
		f.Machine = mig.Spec.MachineName
		setMeta(f, mig.Metadata)
		s.Tenant = mig.Metadata.Labels[labelTenant]
		if s.Tenant == "" && mig.Spec.MachineName != "" {
			if m, err := kc.GetMachine(ctx, namespace, mig.Spec.MachineName); err == nil {
				s.Tenant = m.Metadata.Labels[labelTenant]
			}
		}
	case "snapshot", "snapshots", "machinesnapshot":
		snap, err := kc.GetMachineSnapshot(ctx, namespace, name)
		if err != nil {
			return s, err
		}
		f.Kind, eventKind = "Snapshot", "MachineSnapshot"
		f.Phase, f.Message = snap.Status.Phase, snap.Status.Message
		f.Machine = snap.Spec.MachineName
		setMeta(f, snap.Metadata)
		s.Tenant = snap.Metadata.Labels[labelTenant]
		if s.Tenant == "" && snap.Spec.MachineName != "" {
			if m, err := kc.GetMachine(ctx, namespace, snap.Spec.MachineName); err == nil {
				s.Tenant = m.Metadata.Labels[labelTenant]
			}
		}
	default:
		return s, fmt.Errorf("kind must be machine, migration or snapshot, not %q", kind)
	}
	events, err := kc.ListEventsFor(ctx, namespace, eventKind, name)
	if err != nil && !kube.IsNotFound(err) {
		f.Unread = append(f.Unread, "events"+denied(err))
	}
	if len(events) > maxEvents {
		events = events[len(events)-maxEvents:]
	}
	for _, e := range events {
		f.Events = append(f.Events, agentplane.FactEvent{Type: e.Type, Reason: e.Reason, Message: e.Message, Count: int(e.Count)})
	}
	return s, nil
}

func setMeta(f *agentplane.DiagnoseFacts, m model.ObjectMeta) {
	f.Created, f.Finalizers = m.CreationTimestamp, m.Finalizers
	if m.DeletionTimestamp != nil {
		f.DeletedAt = *m.DeletionTimestamp
	}
}

// denied says why a read failed without repeating the server's answer, which
// can name things the caller may not see.
func denied(err error) string {
	if kube.IsForbidden(err) {
		return " (not permitted)"
	}
	return ""
}

// AddNode reads the node a Machine is placed on. Call it only for a caller
// who may see nodes.
func AddNode(ctx context.Context, kc *kube.Client, f *agentplane.DiagnoseFacts) {
	if f.Kind != "Machine" || f.NodeName == "" {
		return
	}
	n, err := kc.GetNode(ctx, f.NodeName)
	switch {
	case kube.IsNotFound(err):
		f.Node = &agentplane.NodeFact{Name: f.NodeName}
	case err != nil:
		f.Unread = append(f.Unread, "the node"+denied(err))
	default:
		node := &agentplane.NodeFact{Name: f.NodeName, Found: true, Ready: "Unknown"}
		for _, c := range n.Status.Conditions {
			if c.Type == "Ready" {
				node.Ready, node.Reason, node.Message = c.Status, c.Reason, c.Message
			}
		}
		f.Node = node
	}
}

// ParseRef splits "machine/name", "migration/name" or "snapshot/name"; a bare
// name is a
// Machine.
func ParseRef(ref string) (kind, name string) {
	if k, n, ok := strings.Cut(ref, "/"); ok {
		return k, n
	}
	return "machine", ref
}

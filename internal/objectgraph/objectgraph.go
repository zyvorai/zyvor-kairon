// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package objectgraph finds the objects a Machine references or is
// referenced by, for `kaironctl objectgraph` and the blast radius preview.
package objectgraph

import (
	"sort"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// Node is one object related to a Machine. Relation says how the
// parent refers to it (spec field, label or owner link).
type Node struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
	Relation  string `json:"relation,omitempty"`
	Status    string `json:"status,omitempty"`
	Children  []Node `json:"children,omitempty"`
}

// Related is everything objectgraph lists around one Machine.
// Lists are namespace-scoped except Services, filtered here.
type Related struct {
	Claims      []model.MachineClaim
	Snapshots   []model.MachineSnapshot
	Backups     []model.MachineBackup
	Exports     []model.MachineExport
	Migrations  []model.MachineMigration
	NetPolicies []model.MachineNetworkPolicy
	Budgets     []model.MachineDisruptionBudget
	Services    []kube.Service
}

func labelsMatch(selector, labels map[string]string) bool {
	if len(selector) == 0 {
		return false
	}
	for k, v := range selector {
		if labels[k] != v {
			return false
		}
	}
	return true
}

// Build relates rel's objects to m. It does no I/O.
func Build(m model.Machine, rel Related) Node {
	ns := m.Metadata.Namespace
	root := Node{Kind: "Machine", Name: m.Metadata.Name, Namespace: ns, Status: m.Status.Phase}
	add := func(kind, name, namespace, relation, status string) {
		if name == "" {
			return
		}
		root.Children = append(root.Children, Node{Kind: kind, Name: name, Namespace: namespace, Relation: relation, Status: status})
	}
	labels := m.Metadata.Labels

	add("Node", m.Status.NodeName, "", "status.nodeName", "")
	add("MachineSet", labels[model.LabelMachineSet], ns, "label "+model.LabelMachineSet, "")
	add("MachinePool", labels[model.LabelMachinePool], ns, "label "+model.LabelMachinePool, labels[model.LabelPoolState])
	if claim := labels[model.LabelMachineClaim]; claim != "" {
		status := ""
		for _, c := range rel.Claims {
			if c.Metadata.Name == claim {
				status = c.Status.Phase
			}
		}
		add("MachineClaim", claim, ns, "label "+model.LabelMachineClaim, status)
	}
	if kind := m.Spec.InstanceTypeKind; m.Spec.InstanceTypeName != "" {
		scope := ns
		switch kind {
		case "":
			kind = "MachineInstanceType"
		case "MachineClusterInstanceType":
			scope = ""
		}
		add(kind, m.Spec.InstanceTypeName, scope, "spec.instanceTypeName", "")
	}
	if kind := m.Spec.PreferenceKind; m.Spec.PreferenceName != "" {
		scope := ns
		switch kind {
		case "":
			kind = "MachinePreference"
		case "MachineClusterPreference":
			scope = ""
		}
		add(kind, m.Spec.PreferenceName, scope, "spec.preferenceName", "")
	}
	for _, v := range m.Spec.Volumes {
		add("PersistentVolumeClaim", v.ClaimName, ns, "spec.volumes["+v.Name+"]", "")
	}
	for _, d := range m.Spec.Disks {
		add("PersistentVolumeClaim", d.ClaimName, ns, "spec.disks["+d.Name+"]", "")
	}
	for _, d := range m.Spec.DeviceClaims {
		add("ResourceClaim", d.Name, ns, "spec.deviceClaims", "")
	}
	name := m.Metadata.Name
	for _, s := range rel.Snapshots {
		if s.Spec.MachineName == name {
			add("MachineSnapshot", s.Metadata.Name, ns, "spec.machineName", s.Status.Phase)
		}
	}
	for _, b := range rel.Backups {
		if b.Spec.MachineName == name {
			add("MachineBackup", b.Metadata.Name, ns, "spec.machineName", b.Status.Phase)
		}
	}
	for _, e := range rel.Exports {
		if e.Spec.MachineName == name {
			add("MachineExport", e.Metadata.Name, ns, "spec.machineName", e.Status.Phase)
		}
	}
	for _, mig := range rel.Migrations {
		if mig.Spec.MachineName == name {
			add("MachineMigration", mig.Metadata.Name, ns, "spec.machineName", mig.Status.Phase)
		}
	}
	for _, p := range rel.NetPolicies {
		switch {
		case p.Spec.MachineName == name:
			add("MachineNetworkPolicy", p.Metadata.Name, ns, "spec.machineName", "")
		case p.Spec.MachineName == "" && labelsMatch(p.Spec.Selector, labels):
			add("MachineNetworkPolicy", p.Metadata.Name, ns, "spec.selector", "")
		}
	}
	for _, b := range rel.Budgets {
		if labelsMatch(b.Spec.Selector, labels) {
			add("MachineDisruptionBudget", b.Metadata.Name, ns, "spec.selector", "")
		}
	}
	for _, s := range rel.Services {
		if s.Metadata.Namespace == ns && s.Metadata.Labels[kube.LabelExposeMachine] == name {
			add("Service", s.Metadata.Name, ns, "label "+kube.LabelExposeMachine, s.Spec.Type)
		}
	}
	sort.SliceStable(root.Children, func(i, j int) bool {
		a, b := root.Children[i], root.Children[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Name < b.Name
	})
	return root
}

// Label is "Kind/name (status)".
func (n Node) Label() string {
	s := n.Kind + "/" + n.Name
	if n.Status != "" {
		s += " (" + n.Status + ")"
	}
	return s
}

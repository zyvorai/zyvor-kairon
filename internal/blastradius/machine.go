// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package blastradius

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/zyvorai/kairon/internal/controller"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/objectgraph"
)

type preview struct {
	ctx context.Context
	kc  *kube.Client
	r   *Report
	m   model.Machine
	ns  string
	o   Options
}

// Machine previews stop, halt, restart or delete of m, which the caller has
// just read.
func Machine(ctx context.Context, kc *kube.Client, m model.Machine, a Action, o Options) *Report {
	ns := m.Namespace()
	p := preview{ctx: ctx, kc: kc, r: newReport(a, "machine/"+ns+"/"+m.Metadata.Name), m: m, ns: ns, o: o}
	machines, err := kc.ListMachinesNamespace(ctx, ns)
	haveMachines := p.r.read("Machines in this namespace", err)
	p.power()
	p.rootDisk()
	if m.Status.Phase == model.PowerStateHibernated && a != Restart {
		p.r.add("HibernatedMemory", "", Lost, "the saved memory is discarded")
	}
	p.volumes(machines, haveMachines)
	p.forwards()
	p.services(machines, haveMachines)
	p.owners()
	p.budgets()
	p.references()
	return p.r
}

func (p preview) power() {
	name := p.m.Metadata.Name
	switch p.r.Action {
	case Stop, Halt:
		detail := "the guest is powered off and stays off"
		if p.r.Action == Halt {
			detail += "; there is no clean shutdown, so what is only in memory is lost"
		}
		p.r.add("Machine", name, Interrupted, detail)
	case Restart:
		p.r.add("Machine", name, Interrupted, "the VM is powered off without a clean shutdown and started again; what is only in memory is lost")
	case Delete:
		p.r.add("Machine", name, Deleted, "the Machine and its VM are removed; this cannot be undone")
	}
}

func (p preview) rootDisk() {
	m := p.m
	if len(m.Spec.Volumes) > 0 {
		return
	}
	node := m.Spec.NodeName
	if m.Status.RootDisk != nil && m.Status.RootDisk.NodeName != "" {
		node = m.Status.RootDisk.NodeName
	}
	if m.Status.RootDisk == nil && m.Status.RuntimeID == "" {
		p.r.add("RootDisk", "", Note, "status shows no local root disk yet")
		return
	}
	on := "on node " + node
	switch {
	case p.r.Action == Delete:
		p.r.add("RootDisk", "", Lost, "the local root disk "+on+" is removed with the VM")
	case p.r.Action == Stop && !m.KeepsRootDisk():
		p.r.add("RootDisk", "", Lost, "the local root disk "+on+" is discarded on stop; the next start boots from the image (halt keeps it)")
	default:
		p.r.add("RootDisk", "", Kept, "the local root disk "+on+" is kept")
	}
}

// ownedByMachine reports whether Kubernetes deletes an object with m.
func ownedByMachine(owners []kube.OwnerReference, m model.Machine) bool {
	return slices.ContainsFunc(owners, func(o kube.OwnerReference) bool {
		return o.Kind == model.KindMachine && o.Name == m.Metadata.Name && (o.UID == "" || m.Metadata.UID == "" || o.UID == m.Metadata.UID)
	})
}

func claimNames(m model.Machine) []string {
	out := make([]string, 0, len(m.Spec.Network.Forwards))
	add := func(c string) {
		if c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	for _, v := range m.Spec.Volumes {
		add(v.ClaimName)
	}
	for _, d := range m.Spec.Disks {
		add(d.ClaimName)
	}
	return out
}

func (p preview) volumes(machines []model.Machine, haveMachines bool) {
	atlasClaims := map[string]bool{}
	states := model.AtlasVolumeStates(p.m)
	for _, v := range p.m.Spec.Volumes {
		if v.Atlas == nil {
			continue
		}
		name := v.ClaimName
		if name == "" {
			name = v.Name
		} else {
			atlasClaims[name] = true
		}
		switch {
		case p.r.Action != Delete:
			p.r.add("AtlasVolume", name, Kept, "not touched")
		case v.Atlas.Retain:
			p.r.add("AtlasVolume", name, Kept, "spec.volumes["+v.Name+"].atlas.retain is set")
		case states[v.Name].VolumeID == "":
			p.r.add("AtlasVolume", name, Note, "no Atlas volume is recorded for spec.volumes["+v.Name+"] yet")
		default:
			p.r.add("AtlasVolume", name, Deleted, "Kairon deletes the Atlas volume and its data (atlas.retain is not set)")
		}
	}

	claims := claimNames(p.m)
	for _, claim := range claims {
		if !atlasClaims[claim] {
			p.claim(claim)
		}
	}
	if len(claims) == 0 {
		return
	}
	if haveMachines {
		for _, other := range machines {
			if other.Metadata.Name == p.m.Metadata.Name {
				continue
			}
			for _, claim := range claimNames(other) {
				if slices.Contains(claims, claim) {
					p.r.add("Machine", other.Metadata.Name, Note, "also uses PersistentVolumeClaim "+claim)
				}
			}
		}
	}
	pods, err := p.kc.ListPodClaims(p.ctx, p.ns)
	if p.r.read("Pods using the volumes", err) {
		for _, pod := range pods {
			if pod.Phase == "Succeeded" || pod.Phase == "Failed" {
				continue
			}
			for _, claim := range pod.Claims {
				if slices.Contains(claims, claim) {
					p.r.add("Pod", pod.Name, Note, "also mounts PersistentVolumeClaim "+claim)
				}
			}
		}
	}
}

func (p preview) claim(claim string) {
	// Kairon never deletes a claim when a Machine goes; only an owner
	// reference does, which takes a read.
	if p.r.Action != Delete {
		p.r.add("PersistentVolumeClaim", claim, Kept, "not touched")
		return
	}
	owners, err := p.kc.GetPersistentVolumeClaimOwners(p.ctx, p.ns, claim)
	what := "PersistentVolumeClaim " + claim
	switch {
	case kube.IsNotFound(err):
		p.r.checked(what)
		p.r.add("PersistentVolumeClaim", claim, Note, "named by the Machine but does not exist")
	case !p.r.read(what, err):
		p.r.add("PersistentVolumeClaim", claim, Unknown, "Kairon does not delete it, but could not check whether Kubernetes does (ownerReferences)")
	case ownedByMachine(owners, p.m):
		p.r.add("PersistentVolumeClaim", claim, Deleted, "it is owned by this Machine, so Kubernetes deletes it too")
	default:
		p.r.add("PersistentVolumeClaim", claim, Kept, "the claim and its data stay")
	}
}

func forwardList(m model.Machine) string {
	out := make([]string, 0, len(m.Spec.Network.Forwards))
	for _, f := range m.Spec.Network.Forwards {
		proto := strings.ToLower(f.Protocol)
		if proto == "" {
			proto = "tcp"
		}
		out = append(out, fmt.Sprintf("%d->%d/%s", f.HostPort, f.GuestPort, proto))
	}
	return strings.Join(out, ", ")
}

func (p preview) forwards() {
	p.r.checked("port forwards")
	list := forwardList(p.m)
	if list == "" {
		return
	}
	effect, detail := Interrupted, "stop answering while the guest is down"
	if p.r.Action == Delete {
		effect, detail = Deleted, "removed with the Machine"
	}
	p.r.add("PortForwards", "", effect, list+" "+detail)
}

func (p preview) services(machines []model.Machine, haveMachines bool) {
	services, err := p.kc.ListServicesNamespace(p.ctx, p.ns)
	if !p.r.read("Services", err) {
		return
	}
	name := p.m.Metadata.Name
	down := "has no working backend for this Machine while the guest is down"
	for _, s := range services {
		if expr := s.Metadata.Annotations[kube.AnnotationMachineSelector]; s.Metadata.Labels[kube.LabelMachineService] != "" && expr != "" {
			selector, err := kube.ParseMachineSelector(expr)
			if err != nil || !model.LabelsMatch(p.m.Metadata.Labels, selector) {
				continue
			}
			others := "could not check what other Machines back it"
			if haveMachines {
				n := 0
				for _, m := range machines {
					if m.Metadata.Name != name && m.Status.Phase == "Running" && model.LabelsMatch(m.Metadata.Labels, selector) {
						n++
					}
				}
				others = fmt.Sprintf("%d other selected Machine(s) are Running", n)
			}
			p.r.add("Service", s.Metadata.Name, Interrupted, "selects this Machine ("+expr+") and loses it as a backend; "+others)
			continue
		}
		owned := ownedByMachine(s.Metadata.OwnerReferences, p.m)
		exposes := s.Metadata.Labels[kube.LabelExposeMachine] == name || s.Metadata.Labels[kube.LabelGatewayAccess] == name
		switch {
		case p.r.Action == Delete && owned:
			p.r.add("Service", s.Metadata.Name, Deleted, "exposes this Machine and is owned by it")
		case p.r.Action == Delete && exposes:
			p.r.add("Service", s.Metadata.Name, Interrupted, "exposes this Machine; it stays, with no backend")
		case exposes || owned:
			p.r.add("Service", s.Metadata.Name, Interrupted, "exposes this Machine and "+down)
		}
	}
}

// owners covers the MachineSet, MachinePool and MachineClaim m belongs to.
func (p preview) owners() {
	labels := p.m.Metadata.Labels
	del := p.r.Action == Delete
	if name := labels[model.LabelMachineSet]; name != "" {
		set, err := p.kc.GetMachineSet(p.ctx, p.ns, name)
		switch {
		case kube.IsNotFound(err):
			p.r.checked("MachineSet " + name)
			p.r.add("MachineSet", name, Note, "named by the Machine's label but does not exist, so nothing recreates it")
		case !p.r.read("MachineSet "+name, err):
		case !del:
			p.r.add("MachineSet", name, Note, "owns this Machine and does not replace it while it exists")
		case set.Metadata.DeletionTimestamp != nil:
			p.r.add("MachineSet", name, Note, "is being deleted, so it does not recreate the Machine")
		case set.Spec.Paused:
			p.r.add("MachineSet", name, Note, "is paused; it creates a replacement with a new disk once resumed")
		default:
			p.r.add("MachineSet", name, Recreated, fmt.Sprintf("keeps %d replica(s), so it creates a new Machine with a new disk; scale it down to remove this one for good", set.Spec.Replicas))
		}
	}
	if name := labels[model.LabelMachinePool]; name != "" {
		pool, err := p.kc.GetMachinePool(p.ctx, p.ns, name)
		switch {
		case kube.IsNotFound(err):
			p.r.checked("MachinePool " + name)
			p.r.add("MachinePool", name, Note, "named by the Machine's label but does not exist")
		case !p.r.read("MachinePool "+name, err):
		case del && labels[model.LabelPoolState] == model.PoolStateWarm && pool.Metadata.DeletionTimestamp == nil:
			p.r.add("MachinePool", name, Recreated, "boots a new warm member in its place")
		default:
			p.r.add("MachinePool", name, Note, "this Machine is one of its members")
		}
	}
	if name := labels[model.LabelMachineClaim]; name != "" {
		claim, err := p.kc.GetMachineClaim(p.ctx, p.ns, name)
		switch {
		case kube.IsNotFound(err):
			p.r.checked("MachineClaim " + name)
			p.r.add("MachineClaim", name, Note, "named by the Machine's label but does not exist")
		case !p.r.read("MachineClaim "+name, err):
		case claim.Status.MachineName != p.m.Metadata.Name:
			p.r.add("MachineClaim", name, Note, "is named by the Machine's label but is bound to another Machine or none")
		case del:
			p.r.add("MachineClaim", name, Changes, "becomes Lost; it is not given another Machine")
		default:
			p.r.add("MachineClaim", name, Interrupted, "stays bound to this Machine, which is not usable while down")
		}
	}
}

// budgets reports the MachineDisruptionBudgets matching the Machine. They
// count Machines cluster-wide, so a namespaced read says it is partial.
func (p preview) budgets() {
	all, err := p.kc.ListMachineDisruptionBudgets(p.ctx)
	if kube.IsForbidden(err) {
		p.r.unchecked("disruption budgets in other namespaces", err)
		all, err = p.kc.ListMachineDisruptionBudgetsNamespace(p.ctx, p.ns)
	}
	if !p.r.readCRD("disruption budgets", err) {
		return
	}
	var matching []model.MachineDisruptionBudget
	for _, b := range all {
		if model.LabelsMatch(p.m.Metadata.Labels, b.Spec.Selector) {
			matching = append(matching, b)
		}
	}
	if len(matching) == 0 {
		return
	}
	// The allowance is only right when every Machine it counts was read.
	machines, merr := p.kc.ListMachines(p.ctx)
	migrations, gerr := p.kc.ListMachineMigrations(p.ctx)
	if kube.IsNotFound(gerr) {
		gerr = nil
	}
	allowance := map[string]string{}
	if merr != nil {
		p.r.unchecked("how many disruptions the budgets allow (Machines cluster-wide)", merr)
	} else if gerr != nil {
		p.r.unchecked("how many disruptions the budgets allow (migrations cluster-wide)", gerr)
	} else if states, err := controller.LoadBudgetStates(matching, machines, migrations); err == nil {
		for _, st := range states {
			b := st.Budget()
			allowance[b.Namespace()+"/"+b.Metadata.Name] = fmt.Sprintf("allows %d disruption(s) now", st.Status().DisruptionsAllowed)
		}
	}
	for _, b := range matching {
		key := b.Namespace() + "/" + b.Metadata.Name
		detail := allowance[key]
		if detail == "" {
			detail = "matches this Machine; its current allowance is not known"
		}
		if !p.o.visible(b.Namespace()) {
			key = "(in another namespace)"
		}
		p.r.add("MachineDisruptionBudget", key, Note, detail+"; "+string(p.r.Action)+" is not held back by budgets")
	}
}

// references lists what names the Machine, through objectgraph's relations.
func (p preview) references() {
	var rel objectgraph.Related
	var err error
	rel.Migrations, err = p.kc.ListMachineMigrationsNamespace(p.ctx, p.ns)
	p.r.readCRD("migrations", err)
	rel.Exports, err = p.kc.ListMachineExportsNamespace(p.ctx, p.ns)
	p.r.readCRD("exports", err)
	if p.r.Action == Delete {
		rel.Snapshots, err = p.kc.ListMachineSnapshotsNamespace(p.ctx, p.ns)
		p.r.readCRD("snapshots", err)
		rel.Backups, err = p.kc.ListMachineBackupsNamespace(p.ctx, p.ns)
		p.r.readCRD("backups", err)
		rel.NetPolicies, err = p.kc.ListMachineNetworkPoliciesNamespace(p.ctx, p.ns)
		p.r.readCRD("network policies", err)
	}
	for _, c := range objectgraph.Build(p.m, rel).Children {
		switch c.Kind {
		case "MachineMigration":
			if c.Status != "Succeeded" && c.Status != "Failed" && c.Status != "Blocked" && c.Status != "Cancelled" {
				p.r.add(c.Kind, c.Name, Note, "has not finished")
			}
		case "MachineExport":
			if c.Status != "Failed" {
				p.r.add(c.Kind, c.Name, Note, "exports this Machine's disk")
			}
		case "MachineSnapshot", "MachineBackup":
			p.r.add(c.Kind, c.Name, Kept, "not deleted with the Machine")
		case "MachineNetworkPolicy":
			if c.Relation == "spec.machineName" {
				p.r.add(c.Kind, c.Name, Kept, "stays, and applies to nothing")
			}
		}
	}
}

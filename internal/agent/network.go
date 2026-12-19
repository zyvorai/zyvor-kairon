// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/tenantfence"
)

func (a *Agent) reconcileNetworkResources(ctx context.Context) error {
	groups, err := a.Kube.ListNetworkSecurityGroups(ctx)
	if err != nil {
		if kube.IsNotFound(err) {
			return nil
		}
		return err
	}
	a.tenantDenies = tenantfence.DenyIndex(groups)
	for _, g := range groups {
		if err := a.reconcileSecurityGroup(ctx, g); err != nil {
			a.Log.Error("network security group reconcile failed", "namespace", g.Namespace(), "name", g.Metadata.Name, "error", err)
			status := g.Status
			status.Phase = "Error"
			status.Message = err.Error()
			_ = a.Kube.PatchNetworkSecurityGroupStatus(ctx, g.Namespace(), g.Metadata.Name, status)
		}
	}

	policies, err := a.Kube.ListMachineNetworkPolicies(ctx)
	if err != nil {
		if kube.IsNotFound(err) {
			return nil
		}
		return err
	}
	a.edge.setPolicies(policies)
	machines, err := a.Kube.ListMachines(ctx)
	if err != nil {
		return err
	}
	for _, p := range policies {
		if err := a.reconcileMachineNetworkPolicy(ctx, p, policies, machines); err != nil {
			a.Log.Error("machine network policy reconcile failed", "namespace", p.Namespace(), "name", p.Metadata.Name, "error", err)
			status := p.Status
			status.Phase = "Error"
			status.Message = err.Error()
			_ = a.Kube.PatchMachineNetworkPolicyStatus(ctx, p.Namespace(), p.Metadata.Name, status)
		}
	}

	if a.NetworkDefaultDeny {
		a.enforceNetworkDefaultDeny(ctx, policies, machines)
	}
	a.enforceTenantFence(ctx, policies, machines)
	a.enforceGuestGuard(ctx, policies, machines)
	a.pruneWrites()
	return nil
}

// deniesFor returns the tenant fence CIDRs for m, or nil when m has no
// tenant or no managed group was indexed this tick.
func (a *Agent) deniesFor(m model.Machine) []string {
	if a.tenantDenies == nil || m.Spec.Tenant == "" {
		return nil
	}
	return a.tenantDenies[m.Namespace()+"\x00"+m.Spec.Tenant]
}

// fenceFor returns the CIDRs enforceTenantFence denies m, nil if m is not
// fenced.
func (a *Agent) fenceFor(m model.Machine) []string {
	if m.Spec.Tenant == "" || !tenantfence.WantsFence(m.Metadata.Annotations) {
		return nil
	}
	return a.deniesFor(m)
}

// enforceTenantFence pushes east-west denies onto fenced Machines that
// no MachineNetworkPolicy selected. Selected Machines already received
// the merged deny list in reconcileMachineNetworkPolicy. DefaultAllow
// stays true unless the node-wide default-deny pass also applies, so
// this does not turn a tenant fence into a full egress deny.
func (a *Agent) enforceTenantFence(ctx context.Context, policies []model.MachineNetworkPolicy, machines []model.Machine) {
	for _, m := range machines {
		if m.Spec.NodeName != a.NodeName || !hasLiveRuntime(m) {
			continue
		}
		if anyCurrentPolicySelects(policies, m) {
			continue
		}
		denies := a.fenceFor(m)
		if len(denies) == 0 {
			continue
		}
		pol := tenantfence.Merge(model.VmNetworkPolicy{DefaultAllow: !a.NetworkDefaultDeny}, denies)
		if _, err := a.pushVMPolicy(ctx, m.Status.RuntimeID, pol); err != nil {
			a.Log.Error("tenant fence push failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", err)
		}
	}
}

// enforceNetworkDefaultDeny is NetworkDefaultDeny's opt-in second pass,
// run after every current MachineNetworkPolicy has already applied its own
// Spec.Policy above: for every Machine on this node not matched by any
// still-current (non-deleting) policy -- reusing policySelectsMachine, the
// exact same predicate the per-policy loop above already uses, so "matched"
// here can never drift from what that loop itself considers a match --
// push the same SetVMNetworkPolicy call the reset-to-allow paths elsewhere
// in this file already make, just inverted (DefaultAllow: false) and
// triggered by "matched by nothing" rather than "just stopped matching
// something."
//
// A Machine that becomes matched by a real policy on a later tick is
// simply skipped here from then on -- that policy's own apply (already ran
// its turn in the loop above, earlier this same tick) is what's actually
// in effect; this pass never re-pushes DefaultAllow: false on top of it,
// so there's no double-push or flicker between the synthetic deny and a
// real policy.
//
// Fails closed on a per-Machine basis: a genuine SetVMNetworkPolicy error
// is logged and left for the next reconcile tick to retry (the "matched by
// nothing" condition that triggered it is still true then, so nothing
// needs to be remembered here) -- it never aborts the rest of this pass
// for other Machines, matching every other per-object loop in this file.
// There's no new status field to gate on either way: unlike a
// MachineNetworkPolicy's own EffectiveSynced, an unmatched Machine has no
// owning policy object to patch, so whether the push actually landed is
// only ever observable the same way it already is for every Machine --
// status.network.dataplane's own PolicyFingerprint/PolicySynced, read back
// fresh from FluxVM by projectNetworkStatus.
func (a *Agent) enforceNetworkDefaultDeny(ctx context.Context, policies []model.MachineNetworkPolicy, machines []model.Machine) {
	for _, m := range machines {
		if m.Spec.NodeName != a.NodeName {
			continue
		}
		if !hasLiveRuntime(m) {
			continue
		}
		// A fenced Machine gets one document, from enforceTenantFence, which
		// is also default-deny here; writing both would alternate them.
		if anyCurrentPolicySelects(policies, m) || len(a.fenceFor(m)) > 0 {
			continue
		}
		if _, err := a.pushVMPolicy(ctx, m.Status.RuntimeID, model.VmNetworkPolicy{DefaultAllow: false}); err != nil {
			a.Log.Error("network default-deny push failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", err)
			continue
		}
	}
}

// anyCurrentPolicySelects reports whether some non-deleting
// MachineNetworkPolicy in m's own namespace currently selects m -- the
// same per-namespace, skip-deleting-objects shape anotherPolicyStillSelects
// below already establishes, just without an "exclude" policy (every
// caller of this one is asking "is this Machine matched by anything at
// all", not "by anything other than the one I'm already looking at").
func anyCurrentPolicySelects(policies []model.MachineNetworkPolicy, m model.Machine) bool {
	for _, p := range policies {
		if p.Namespace() != m.Namespace() || p.Metadata.DeletionTimestamp != nil {
			continue
		}
		if policySelectsMachine(p, m) {
			return true
		}
	}
	return false
}

// reconcileSecurityGroup drives a NetworkSecurityGroup's FluxVM-side
// state, including its own deletion. On delete, fails closed exactly
// like Agent.cleanup's own Machine-runtime-delete-then-finalizer-removal
// sequence: the finalizer is only removed once
// Flux.DeleteNetworkGroup actually succeeds (idempotently tolerating
// "already gone"), so a real delete failure (FluxVM node unreachable, a
// transient error) leaves the finalizer in place and the object gets
// reconciled -- and retried -- again next tick, rather than silently
// vanishing from Kubernetes while its FluxVM-side security group state
// leaks behind, untracked and unreachable through this object again.
func (a *Agent) reconcileSecurityGroup(ctx context.Context, g model.NetworkSecurityGroup) error {
	if g.Metadata.DeletionTimestamp != nil {
		if model.HasFinalizerList(g.Metadata.Finalizers, model.FinalizerNetworkGroup) {
			a.forgetWrite("group/" + g.FluxGroupName())
			if err := a.Flux.DeleteNetworkGroup(ctx, g.FluxGroupName()); err != nil {
				return fmt.Errorf("delete FluxVM network group: %w", err)
			}
			finals := model.RemoveFinalizer(g.Metadata.Finalizers, model.FinalizerNetworkGroup)
			return a.Kube.PatchNetworkSecurityGroup(ctx, g.Namespace(), g.Metadata.Name, map[string]any{"metadata": map[string]any{"finalizers": finals}})
		}
		return nil
	}
	if !model.HasFinalizerList(g.Metadata.Finalizers, model.FinalizerNetworkGroup) {
		finals := append(append([]string{}, g.Metadata.Finalizers...), model.FinalizerNetworkGroup)
		if err := a.Kube.PatchNetworkSecurityGroup(ctx, g.Namespace(), g.Metadata.Name, map[string]any{"metadata": map[string]any{"finalizers": finals}}); err != nil {
			return err
		}
	}
	group := fluxvm.SecurityGroup{
		Name:        g.FluxGroupName(),
		Labels:      g.Spec.Labels,
		Policy:      fluxvm.ToWirePolicy(g.Spec.Policy),
		Priority:    g.Spec.Priority,
		Description: g.Spec.Description,
	}
	// An upsert reconfigures every member VM, so an unchanged group is only
	// written again after rewriteInterval.
	key, value := "group/"+g.FluxGroupName(), documentKey(g.Metadata.UID, group)
	if _, ok := a.recentWrite(key, value); ok {
		return nil
	}
	a.forgetWrite(key)
	out, err := a.Flux.UpsertNetworkGroup(ctx, group)
	if err != nil {
		return err
	}
	status := g.Status
	status.Phase = "Applied"
	status.Message = ""
	status.AppliedOn = a.NodeName
	if out != nil {
		status.Identity = out.Identity
	}
	if err := a.Kube.PatchNetworkSecurityGroupStatus(ctx, g.Namespace(), g.Metadata.Name, status); err != nil {
		return err
	}
	a.rememberWrite(key, value, "")
	return nil
}

// reconcileMachineNetworkPolicy pushes p.Spec.Policy onto every Machine p
// currently selects, then -- unlike before this pruning existed -- also
// resets any Machine p.Status.AppliedMachines says it previously applied to
// but no longer selects (a selector/machineName edit, or the Machine's own
// labels changing) back to DefaultAllow, the exact same reset object
// deletion already performs below. Without this, a Machine that falls out
// of p's selection while it keeps running was never revisited by anything:
// p's own delete path only resets Machines it *currently* selects, and only
// runs at all when p itself is deleted, not merely edited. The same
// "spec-change cleanup gap, not just delete" shape 19aa87e/b31e60b already
// closed for Service Fabric backends and CSI volumes.
//
// allPolicies (this tick's full MachineNetworkPolicy listing, the same
// slice reconcileNetworkResources already has) guards against clobbering a
// DIFFERENT still-current policy's just-applied state: a Machine that fell
// out of p's own selection but is still selected by some other
// non-deleted policy is left alone here -- that other policy either already
// applied its own Spec.Policy this tick or will on its own turn in the
// same loop, and resetting to DefaultAllow in between would only be
// immediately overwritten (or, worse if that policy's own turn already
// passed, transiently strip a policy that's supposed to still be in
// effect).
func (a *Agent) reconcileMachineNetworkPolicy(ctx context.Context, p model.MachineNetworkPolicy, allPolicies []model.MachineNetworkPolicy, machines []model.Machine) error {
	if p.Metadata.DeletionTimestamp != nil {
		return a.deleteMachineNetworkPolicy(ctx, p, allPolicies, machines)
	}
	if !model.HasFinalizerList(p.Metadata.Finalizers, model.FinalizerNetworkPolicy) {
		finals := append(append([]string{}, p.Metadata.Finalizers...), model.FinalizerNetworkPolicy)
		if err := a.Kube.PatchMachineNetworkPolicy(ctx, p.Namespace(), p.Metadata.Name, map[string]any{"metadata": map[string]any{"finalizers": finals}}); err != nil {
			return err
		}
	}
	if len(p.Spec.CNP) > 0 {
		key, value := "cnp/"+p.Namespace()+"/"+p.Metadata.Name, documentKey(p.Metadata.UID, p.Spec.CNP)
		if _, ok := a.recentWrite(key, value); !ok {
			if err := a.Flux.ApplyCNP(ctx, p.Spec.CNP); err != nil {
				return fmt.Errorf("apply CNP: %w", err)
			}
			a.rememberWrite(key, value, "")
		}
	}

	// What this node knows about its own Machines: which carry this policy's
	// rules (applied), and why any of them is not confirmed in force (issues).
	var applied []string
	var issues []model.MachinePolicyIssue
	observed := 0
	selected := map[string]bool{}
	for _, m := range machines {
		if m.Spec.NodeName != a.NodeName || m.Namespace() != p.Namespace() || !policySelectsMachine(p, m) {
			continue
		}
		selected[m.Metadata.Name] = true
		recorded := slices.Contains(p.Status.AppliedMachines, m.Metadata.Name)
		if !hasLiveRuntime(m) {
			// A halted VM keeps its rules; stay able to reset them later.
			if recorded && m.Status.RuntimeID != "" {
				applied = append(applied, m.Metadata.Name)
			}
			continue
		}
		if winner, ok := overridingPolicy(allPolicies, p, m); ok {
			if recorded {
				applied = append(applied, m.Metadata.Name)
			}
			issues = append(issues, model.MachinePolicyIssue{Machine: m.Metadata.Name, Reason: model.PolicyIssueOverridden,
				Message: fmt.Sprintf("%s/%s carries MachineNetworkPolicy %s, which selects it too", m.Namespace(), m.Metadata.Name, winner)})
			continue
		}
		posted := tenantfence.Merge(p.Spec.Policy, a.deniesFor(m))
		posted.AllowPorts = model.NormalizePortRules(posted.AllowPorts)
		confirmed, err := a.pushVMPolicy(ctx, m.Status.RuntimeID, posted)
		if err != nil {
			msg := fmt.Sprintf("set policy on %s/%s: %v", m.Namespace(), m.Metadata.Name, err)
			wrote := recorded
			// A restrictive policy FluxVM will not take must not leave the VM
			// on its previous, possibly allow-all, rules.
			if restrictive(posted) && errors.Is(err, fluxvm.ErrPolicyRejected) {
				if a.holdsPolicy(ctx, m.Status.RuntimeID, posted) {
					msg += "; FluxVM still holds this same policy"
					wrote = true
				} else if _, denyErr := a.pushVMPolicy(ctx, m.Status.RuntimeID, model.VmNetworkPolicy{DefaultAllow: false}); denyErr != nil {
					msg += fmt.Sprintf("; blocking its traffic failed too, so it may be unrestricted: %v", denyErr)
				} else {
					msg += "; all of its traffic is blocked until the policy applies"
					wrote = true
				}
			}
			if wrote {
				applied = append(applied, m.Metadata.Name)
			}
			issues = append(issues, model.MachinePolicyIssue{Machine: m.Metadata.Name, Reason: model.PolicyIssueFailed, Message: msg})
			continue
		}
		applied = append(applied, m.Metadata.Name)
		observed++
		if !confirmed {
			issues = append(issues, model.MachinePolicyIssue{Machine: m.Metadata.Name, Reason: model.PolicyIssueUnconfirmed})
		}
	}

	// Reset any Machine this policy applied to on a PRIOR tick but no longer
	// selects (see this function's own doc comment for why nothing else ever
	// notices this). A name that no longer resolves to a Machine, or whose
	// Machine has no runtime, has nothing left to reset; one on another node
	// is that node's to reset.
	for _, prevName := range p.Status.AppliedMachines {
		if selected[prevName] {
			continue
		}
		target, ok := findMachineByName(machines, p.Namespace(), prevName)
		if !ok || target.Spec.NodeName != a.NodeName || target.Status.RuntimeID == "" {
			continue
		}
		if anotherPolicyStillSelects(allPolicies, p, target) {
			// That policy's own apply replaces these rules; resetting to
			// DefaultAllow in between would open the VM for a moment.
			continue
		}
		if err := a.resetVMPolicy(ctx, target.Status.RuntimeID); err != nil {
			applied = append(applied, prevName)
			issues = append(issues, model.MachinePolicyIssue{Machine: prevName, Reason: model.PolicyIssueFailed,
				Message: fmt.Sprintf("reset stale network policy on %s/%s: %v", target.Namespace(), prevName, err)})
		}
	}

	// The status is shared by every node: keep what other nodes recorded about
	// their Machines, and leave it alone when this node has nothing to say.
	elsewhere := func(name string) (model.Machine, bool) {
		m, ok := findMachineByName(machines, p.Namespace(), name)
		return m, ok && m.Spec.NodeName != a.NodeName && m.Status.RuntimeID != ""
	}
	ownBefore, others := false, false
	notApplied := map[string]bool{}
	var ownApplied, ownIssues = len(applied), len(issues)
	for _, issue := range p.Status.MachineIssues {
		m, ok := elsewhere(issue.Machine)
		switch {
		case ok && (policySelectsMachine(p, m) || slices.Contains(p.Status.AppliedMachines, issue.Machine)):
			issues = append(issues, issue)
			notApplied[issue.Machine] = issue.Reason != model.PolicyIssueUnconfirmed
			others = true
		case !ok:
			ownBefore = true
		}
	}
	for _, name := range p.Status.AppliedMachines {
		m, ok := elsewhere(name)
		if !ok {
			ownBefore = true
			continue
		}
		applied = append(applied, name)
		others = true
		if policySelectsMachine(p, m) && hasLiveRuntime(m) && !notApplied[name] {
			observed++
		}
	}
	if !ownBefore && ownApplied == 0 && ownIssues == 0 && (others || p.Status.Phase == "Applied") {
		return nil
	}
	slices.Sort(applied)
	slices.SortFunc(issues, func(x, y model.MachinePolicyIssue) int { return strings.Compare(x.Machine, y.Machine) })

	status := p.Status
	status.Phase = "Applied"
	var messages []string
	for _, issue := range issues {
		if issue.Reason == model.PolicyIssueFailed {
			status.Phase = "Error"
		}
		if issue.Message != "" {
			messages = append(messages, issue.Message)
		}
	}
	status.Message = strings.Join(messages, "; ")
	if status.Phase == "Error" {
		a.log().Error("machine network policy not applied", "namespace", p.Namespace(), "name", p.Metadata.Name, "error", status.Message)
	}
	status.ObservedMachines = observed
	status.AppliedMachines = applied
	status.MachineIssues = issues
	// EffectiveSynced is a real confirmation (the policy was read back from
	// every applied Machine and compared), not just "a POST succeeded" -- see
	// GetVMNetworkPolicy's own doc comment.
	status.EffectiveSynced = observed > 0 && len(issues) == 0
	// lastAppliedTime moves only with a real change; otherwise every resync
	// would rewrite the object.
	if samePolicyStatus(p.Status, status) {
		return nil
	}
	now := time.Now().UTC()
	status.LastAppliedTime = &now
	return a.Kube.PatchMachineNetworkPolicyStatus(ctx, p.Namespace(), p.Metadata.Name, status)
}

// deleteMachineNetworkPolicy resets this node's Machines that carry p's rules
// and then releases the finalizer.
func (a *Agent) deleteMachineNetworkPolicy(ctx context.Context, p model.MachineNetworkPolicy, allPolicies []model.MachineNetworkPolicy, machines []model.Machine) error {
	if !model.HasFinalizerList(p.Metadata.Finalizers, model.FinalizerNetworkPolicy) {
		return nil
	}
	for _, m := range machines {
		if m.Spec.NodeName != a.NodeName || m.Namespace() != p.Namespace() || m.Status.RuntimeID == "" {
			continue
		}
		if !policySelectsMachine(p, m) && !slices.Contains(p.Status.AppliedMachines, m.Metadata.Name) {
			continue
		}
		if anotherPolicyStillSelects(allPolicies, p, m) {
			continue
		}
		// Fail closed on a real reset error: removing the finalizer anyway
		// would leave the VM under these rules with nothing left in
		// Kubernetes to retry the reset through. A 404 (the VM is gone) is
		// nothing to reset.
		if err := a.resetVMPolicy(ctx, m.Status.RuntimeID); err != nil {
			// FluxVM refuses every policy write, this reset included, for a
			// user-mode VM: it has no host interface to enforce on. With no
			// rules of ours recorded on it there is nothing to take back, and
			// keeping the finalizer would make the policy undeletable.
			if errors.Is(err, fluxvm.ErrPolicyRejected) && userModeNetwork(m) && !slices.Contains(p.Status.AppliedMachines, m.Metadata.Name) {
				continue
			}
			return fmt.Errorf("reset network policy on %s/%s: %w", m.Namespace(), m.Metadata.Name, err)
		}
	}
	a.forgetWrite("cnp/" + p.Namespace() + "/" + p.Metadata.Name)
	finals := model.RemoveFinalizer(p.Metadata.Finalizers, model.FinalizerNetworkPolicy)
	return a.Kube.PatchMachineNetworkPolicy(ctx, p.Namespace(), p.Metadata.Name, map[string]any{"metadata": map[string]any{"finalizers": finals}})
}

// userModeNetwork reports whether m runs on user-mode (slirp) networking, the
// default: its traffic never crosses a host interface.
func userModeNetwork(m model.Machine) bool {
	return m.Spec.Network.Mode == "" || m.Spec.Network.Mode == "user"
}

// hasLiveRuntime reports whether m may have a VM passing traffic. A Machine
// in Error, Paused or Unknown can still have one, so only the phases that
// took the VM down are excluded.
func hasLiveRuntime(m model.Machine) bool {
	if m.Status.RuntimeID == "" {
		return false
	}
	switch m.Status.Phase {
	case "Stopped", "Halted", model.PowerStateHibernated:
		return false
	}
	return true
}

// overridingPolicy names the policy whose rules m carries when it is not p:
// the last one in the list that selects m, which is what applying every policy
// in order always ended with. Writing the earlier ones too would alternate
// the VM's rules on every resync.
func overridingPolicy(allPolicies []model.MachineNetworkPolicy, p model.MachineNetworkPolicy, m model.Machine) (string, bool) {
	after, winner := false, ""
	for _, other := range allPolicies {
		if other.Namespace() == p.Namespace() && other.Metadata.Name == p.Metadata.Name {
			after = true
			continue
		}
		if after && other.Namespace() == m.Namespace() && other.Metadata.DeletionTimestamp == nil && policySelectsMachine(other, m) {
			winner = other.Metadata.Name
		}
	}
	return winner, winner != ""
}

// restrictive reports whether p blocks traffic by default. FluxVM treats a
// non-empty allow list as default-deny whatever defaultAllow says.
func restrictive(p model.VmNetworkPolicy) bool {
	return !p.DefaultAllow || len(p.AllowCidrs)+len(p.AllowPorts)+len(p.AllowFqdns) > 0
}

// documentKey identifies one version of a document for recentWrite.
func documentKey(uid string, doc any) string {
	raw, err := json.Marshal(doc)
	if err != nil {
		return ""
	}
	return uid + "/" + string(raw)
}

func wirePolicyKey(p model.VmNetworkPolicy) string {
	raw, err := json.Marshal(fluxvm.ToWirePolicy(p))
	if err != nil {
		return ""
	}
	return string(raw)
}

// holdsPolicy reports whether FluxVM's record for runtimeID is p.
func (a *Agent) holdsPolicy(ctx context.Context, runtimeID string, p model.VmNetworkPolicy) bool {
	got, err := a.Flux.GetVMNetworkPolicy(ctx, runtimeID)
	return err == nil && wirePolicyKey(*got) == wirePolicyKey(a.withGuestGuard(p))
}

func (a *Agent) resetVMPolicy(ctx context.Context, runtimeID string) error {
	a.forgetWrite("policy/" + runtimeID)
	return a.Flux.SetVMNetworkPolicy(ctx, runtimeID, a.withGuestGuard(model.VmNetworkPolicy{DefaultAllow: true}))
}

// pushVMPolicy makes runtimeID enforce posted, writing only when posted
// changed, FluxVM reports something other than the result of the last write,
// or that write is older than rewriteInterval. confirmed means the read-back
// equals posted. A read-back failure (an older FluxVM without this route)
// leaves confirmed false.
func (a *Agent) pushVMPolicy(ctx context.Context, runtimeID string, posted model.VmNetworkPolicy) (confirmed bool, err error) {
	posted = a.withGuestGuard(posted)
	key, want := "policy/"+runtimeID, wirePolicyKey(posted)
	if last, ok := a.recentWrite(key, want); ok {
		if got, err := a.Flux.GetVMNetworkPolicy(ctx, runtimeID); err == nil && wirePolicyKey(*got) == last.readBack {
			return last.readBack == want, nil
		}
	}
	a.forgetWrite(key)
	if err := a.Flux.SetVMNetworkPolicy(ctx, runtimeID, posted); err != nil {
		// A dataplane that cannot take IPv6 CIDRs refuses the whole policy;
		// keep the IPv4 guard rather than lose it with the IPv6 one.
		v4 := a.withGuestGuardV4Only(posted)
		if !errors.Is(err, fluxvm.ErrPolicyRejected) || wirePolicyKey(v4) == want {
			return false, err
		}
		if err2 := a.Flux.SetVMNetworkPolicy(ctx, runtimeID, v4); err2 != nil {
			return false, err
		}
		a.log().Warn("FluxVM refused the IPv6 guest deny CIDRs; applied the IPv4 ones only (IPv6 CIDRs need the eBPF dataplane)", "runtime", runtimeID)
		a.guardIPv4Only = true
		want = wirePolicyKey(v4)
	}
	// Read the policy back rather than trusting the POST alone -- FluxVM's
	// policy engine could normalize or reject part of what was sent without
	// surfacing an HTTP error.
	got, err := a.Flux.GetVMNetworkPolicy(ctx, runtimeID)
	if err != nil {
		return false, nil
	}
	readBack := wirePolicyKey(*got)
	a.rememberWrite(key, want, readBack)
	return readBack == want, nil
}

// samePolicyStatus compares two statuses ignoring lastAppliedTime.
func samePolicyStatus(x, y model.MachineNetworkPolicyStatus) bool {
	return x.LastAppliedTime != nil &&
		x.Phase == y.Phase && x.Message == y.Message &&
		x.ObservedMachines == y.ObservedMachines && x.EffectiveSynced == y.EffectiveSynced &&
		slices.Equal(x.AppliedMachines, y.AppliedMachines) && slices.Equal(x.MachineIssues, y.MachineIssues)
}

func policySelectsMachine(p model.MachineNetworkPolicy, m model.Machine) bool {
	if p.Spec.MachineName != "" {
		return p.Spec.MachineName == m.Metadata.Name
	}
	return model.LabelsMatch(m.Metadata.Labels, p.Spec.Selector)
}

// findMachineByName looks up namespace/name in machines -- used to resolve
// a MachineNetworkPolicyStatus.AppliedMachines entry (a bare name) back to
// the live Machine object it names, since that Machine may no longer match
// the policy's own current selector/machineName.
func findMachineByName(machines []model.Machine, namespace, name string) (model.Machine, bool) {
	for _, m := range machines {
		if m.Namespace() == namespace && m.Metadata.Name == name {
			return m, true
		}
	}
	return model.Machine{}, false
}

// anotherPolicyStillSelects reports whether some MachineNetworkPolicy other
// than exclude, in the same namespace and not itself being deleted, still
// selects m -- see reconcileMachineNetworkPolicy's own doc comment for why
// its stale-machine pruning must check this before resetting m to
// DefaultAllow.
func anotherPolicyStillSelects(allPolicies []model.MachineNetworkPolicy, exclude model.MachineNetworkPolicy, m model.Machine) bool {
	for _, other := range allPolicies {
		if other.Namespace() == exclude.Namespace() && other.Metadata.Name == exclude.Metadata.Name {
			continue
		}
		if other.Namespace() != m.Namespace() || other.Metadata.DeletionTimestamp != nil {
			continue
		}
		if policySelectsMachine(other, m) {
			return true
		}
	}
	return false
}

// guestAgentRecheckInterval bounds how often projectNetworkStatus re-queries
// the guest agent once a guestIP has already been resolved at least once --
// unlike the initial resolution (retried every reconcile tick, since the
// guest agent may simply not have booted yet), re-verifying an
// already-known-good address doesn't need reconcile-tick granularity, and
// polling qemu-guest-agent over virtio-serial every few seconds forever for
// an address that essentially never changes would be needless overhead.
const guestAgentRecheckInterval = 5 * time.Minute

func (a *Agent) projectNetworkStatus(ctx context.Context, m model.Machine, rec *fluxvm.Record, status *model.MachineStatus) error {
	guestIP := rec.GuestIP
	var guestIPs []string
	runtimeChanged := m.Status.RuntimeID != "" && m.Status.RuntimeID != rec.ID()
	if guestIP == "" && (!runtimeChanged || !m.Spec.GuestAgent.Enabled) {
		// Preserve whatever was already resolved on a prior tick -- m.Status
		// is this reconcile's untouched snapshot of the last-persisted
		// status, unlike *status, which the caller already overwrote with
		// this tick's (possibly empty) rec.GuestIP before calling here.
		// With a guest agent to ask, a new runtime (a migration or a
		// recreate) starts blank: the old address was reported by a VM
		// that is gone, and the new one may not have booted.
		guestIP = m.Status.GuestIP
		guestIPs = m.Status.GuestIPs
	}
	if rec.GuestIP == "" && m.Spec.GuestAgent.Enabled {
		// No DHCP lease to read (spec.network.mode: user in particular has
		// none at all) -- ask the real qemu-guest-agent instead, if the
		// Machine opted in. Retried until the first successful resolution
		// (the guest agent may not have booted yet -- a failure here is
		// expected and transient early in a VM's life, not a reconcile
		// error; see guestInterfaces for the retry delay); once resolved at least once, only re-verified
		// every guestAgentRecheckInterval, so a long-lived VM's address
		// change is eventually noticed without hammering QGA forever.
		key := m.Namespace() + "/" + m.Metadata.Name
		due := guestIP == ""
		if !due {
			last, checkedBefore := a.guestIPCheckedAt[key]
			due = !checkedBefore || time.Since(last) >= guestAgentRecheckInterval
		}
		if due {
			if resolved, answered := a.guestInterfaces(ctx, m, rec); answered {
				if a.guestIPCheckedAt == nil {
					a.guestIPCheckedAt = map[string]time.Time{}
				}
				a.guestIPCheckedAt[key] = time.Now()
				if all := fluxvm.AllGuestIPs(resolved); len(all) > 0 {
					guestIPs = all
					// rec.Request.Network.MAC is FluxVM's own record of the
					// primary virtio-net NIC's assigned MAC -- distinguishes
					// it from an SR-IOV VFIO NIC (spec.deviceClaims), which
					// keeps its own real hardware MAC and could otherwise
					// nondeterministically win status.guestIP. See
					// BestGuestIPWithPrimary's own doc comment.
					guestIP = fluxvm.BestGuestIPWithPrimary(resolved, rec.Request.Network.MAC)
				}
			}
		}
	}
	status.GuestIP = guestIP
	status.GuestIPs = guestIPs
	netStatus := &model.MachineNetworkStatus{GuestIP: guestIP, GuestIPs: guestIPs, TapName: rec.TapName}
	if m.Spec.Network.VirtualNetwork != nil {
		if m.Status.Network != nil && m.Status.Network.VirtualNetwork != nil {
			netStatus.VirtualNetwork = m.Status.Network.VirtualNetwork
		} else if vn, err := a.Kube.GetVirtualNetwork(ctx, m.Namespace(), m.Spec.Network.VirtualNetwork.Name); err == nil {
			// The status write after create was lost; the allocation the
			// runtime was created with lasts for the Machine's lifetime.
			netStatus.VirtualNetwork, _ = machineVirtualNetworkStatus(vn, m.Metadata.Name)
		}
	}
	dp, err := a.Flux.NetworkStatus(ctx, rec.ID())
	if err != nil {
		// Soft-fail when dataplane endpoints are unavailable (legacy FluxVM).
		if m.Spec.Network.DataplaneRequired {
			return fmt.Errorf("dataplane required but network status failed: %w", err)
		}
		if m.Status.Network != nil && m.Status.Network.Cilium != nil {
			netStatus.Cilium = m.Status.Network.Cilium
		}
		status.Network = netStatus
		return nil
	}
	netStatus.Dataplane = &model.MachineDataplaneStatus{
		Attached:          dp.Attached,
		Mode:              dp.Mode,
		SchemaVersion:     dp.SchemaVersion,
		Identity:          dp.Identity,
		PolicyFingerprint: fluxvm.PolicyFingerprintString(dp.PolicyFingerprint),
		PolicySynced:      dp.PolicySynced,
		Interface:         dp.Interface,
	}
	status.Network = netStatus
	if m.Status.Network != nil && m.Status.Network.Cilium != nil {
		// Preserve controller-projected Cilium ExternalWorkload status —
		// this agent tick would otherwise wipe it via the full status patch.
		netStatus.Cilium = m.Status.Network.Cilium
		status.Network = netStatus
	}
	if m.Spec.Network.DataplaneRequired {
		mode := strings.ToLower(dp.Mode)
		if (mode == "ebpf" || mode == "cilium" || dp.Required) && !dp.Attached {
			return fmt.Errorf("dataplane required but attach unhealthy (mode=%s attached=%v)", dp.Mode, dp.Attached)
		}
	}
	edge, err := a.applyEdge(ctx, m, rec.ID(), guestIP, rec.Request.Network.MAC)
	if err != nil {
		return err
	}
	if edge != nil {
		netStatus.Edge = edge
		status.Network = netStatus
	}
	return nil
}

// reconcileServiceFabric merges guestIP into every VIP backend list
// m.Spec.ServiceFabric declares, then -- unlike before this pruning
// existed -- also removes any backend entry Kairon previously applied for
// this Machine (m.Status.AppliedServiceFabricMemberships, the prior
// tick's return value from here) that isn't part of the freshly-applied
// set below. That covers two real, guaranteed-to-happen cases neither
// deregisterServiceFabric's own delete/stop/halt callers ever see:
//   - a membership removed (or renamed/reported) from spec while the
//     Machine keeps running -- reconcileServiceFabric itself is the only
//     thing that ever added it, so it's the only thing that can know it's
//     gone;
//   - guestIP itself changing while the Machine keeps running -- a DHCP
//     re-lease, or a guest reboot landing on a new address. Before this,
//     a new guestIP was simply appended as an additional backend (no
//     existing entry matches its address), and the *old* address's
//     backend entry was never found again by anything to remove -- it
//     stayed registered, routing live VIP traffic at a now-dead address
//     forever, or -- worse, since guest addresses are commonly
//     DHCP-leased and get reused -- at a completely unrelated Machine
//     that later boots into that same address.
//
// Returns the freshly-applied set on success so the caller can persist it
// as the new ground truth in status. Fails closed like every other
// Service Fabric step in this file: a genuine error (upserting the new
// membership, or pruning a stale one) is returned before the caller ever
// commits a new applied set, so the previous one -- still accurate,
// since nothing here partially committed past the failure -- is retried
// again next tick.
func (a *Agent) reconcileServiceFabric(ctx context.Context, m model.Machine, guestIP string) ([]model.AppliedServiceFabricMembership, error) {
	previous := m.Status.AppliedServiceFabricMemberships
	var applied []model.AppliedServiceFabricMembership
	if guestIP != "" {
		for _, mem := range m.Spec.ServiceFabric.Services {
			name := strings.TrimSpace(mem.Name)
			if name == "" || mem.Port == 0 {
				return previous, fmt.Errorf("serviceFabric.services entries require name and port")
			}
			svc, err := a.Flux.GetNetworkService(ctx, name)
			if err != nil {
				return previous, fmt.Errorf("get service %s: %w", name, err)
			}
			weight := mem.Weight
			if weight == 0 {
				weight = 1
			}
			enabled := true
			found, changed := false, false
			for i := range svc.Backends {
				if b := svc.Backends[i]; b.Address == guestIP && b.Port == mem.Port {
					changed = b.Weight != weight || b.Enabled == nil || !*b.Enabled || b.State != "ready"
					svc.Backends[i].Weight = weight
					svc.Backends[i].Enabled = &enabled
					svc.Backends[i].State = "ready"
					found = true
					break
				}
			}
			if !found {
				svc.Backends = append(svc.Backends, fluxvm.ServiceBackend{
					Address: guestIP,
					Port:    mem.Port,
					Weight:  weight,
					Enabled: &enabled,
					State:   "ready",
				})
				changed = true
			}
			if changed {
				if err := a.Flux.UpsertNetworkService(ctx, *svc); err != nil {
					return previous, fmt.Errorf("upsert service %s membership: %w", name, err)
				}
			}
			applied = append(applied, model.AppliedServiceFabricMembership{Name: name, Port: mem.Port, GuestIP: guestIP})
		}
	}

	stillApplied := make(map[string]struct{}, len(applied))
	for _, am := range applied {
		stillApplied[serviceFabricMembershipKey(am)] = struct{}{}
	}
	for _, prev := range previous {
		if _, ok := stillApplied[serviceFabricMembershipKey(prev)]; ok {
			continue
		}
		if err := a.removeServiceFabricBackend(ctx, prev.Name, prev.Port, prev.GuestIP); err != nil {
			return previous, fmt.Errorf("prune stale service fabric membership %s: %w", prev.Name, err)
		}
	}
	return applied, nil
}

func serviceFabricMembershipKey(m model.AppliedServiceFabricMembership) string {
	return m.Name + "\x00" + m.GuestIP + "\x00" + strconv.Itoa(int(m.Port))
}

// deregisterServiceFabric removes every backend entry Kairon has actually
// applied for this Machine (m.Status.AppliedServiceFabricMemberships) --
// the inverse of reconcileServiceFabric's upsert above. Called from
// cleanup (Machine deletion), ensureStopped (spec.powerState: Stopped) and
// ensureHalted (spec.powerState: Halted): the three places a Machine's
// guest is gone for good without reconcileServiceFabric itself ever
// running again to notice -- cleanup's Machine object is about to vanish
// from Kubernetes entirely, and ensureStopped/ensureHalted both clear
// status.guestIP, leaving nothing afterwards to reconcile membership
// against. Left alone, FluxVM's Service Fabric VIP keeps routing live
// traffic at an address that now answers with nothing (Stopped), or --
// worse, since guest addresses are commonly DHCP-leased and get reused --
// at a completely unrelated Machine that later boots into that same
// address and silently inherits this one's stale membership.
//
// Deliberately reads status.AppliedServiceFabricMemberships rather than
// m.Spec.ServiceFabric.Services (an earlier version of this function did,
// and only ever removed a backend still named in the *current* spec):
// status is the ground truth of what was actually registered, including
// the exact guestIP each entry was registered against, so a membership
// edited or removed from spec while the Machine kept running is torn
// down correctly here too, not just left for reconcileServiceFabric's own
// pruning to have already caught (which it always will have, for a
// Machine that stayed Running the whole time -- this function only ever
// runs for the delete/stop/halt transition itself).
//
// Fails closed like every other FluxVM-side cleanup step in this file
// (reconcileSecurityGroup's delete, reconcileMachineNetworkPolicy's
// reset): a genuine deregistration error is returned to the caller, so
// cleanup's finalizer removal / ensureStopped's status patch never
// completes and this is retried again next tick, rather than silently
// leaking the backend entry forever. A service that's already gone, or
// a backend already removed (a prior tick's retry, or one that was
// never registered because guestIP was empty for this Machine's whole
// life), is nothing left to do -- not an error.
func (a *Agent) deregisterServiceFabric(ctx context.Context, m model.Machine) error {
	for _, mem := range m.Status.AppliedServiceFabricMemberships {
		if err := a.removeServiceFabricBackend(ctx, mem.Name, mem.Port, mem.GuestIP); err != nil {
			return fmt.Errorf("deregister service %s membership: %w", mem.Name, err)
		}
	}
	return nil
}

// removeServiceFabricBackend removes the single (address, port) backend
// entry from the named FluxVM Service Fabric VIP, if both the service and
// that exact backend still exist -- the shared primitive both
// deregisterServiceFabric (delete/stop/halt) and reconcileServiceFabric's
// own stale-membership pruning (a live spec edit or guestIP change) use
// to actually retract a previously-applied membership.
func (a *Agent) removeServiceFabricBackend(ctx context.Context, name string, port uint16, address string) error {
	name = strings.TrimSpace(name)
	if name == "" || address == "" {
		return nil
	}
	svc, err := a.Flux.GetNetworkServiceIfExists(ctx, name)
	if err != nil {
		return fmt.Errorf("get service %s: %w", name, err)
	}
	if svc == nil {
		return nil
	}
	idx := -1
	for i := range svc.Backends {
		if svc.Backends[i].Address == address && svc.Backends[i].Port == port {
			idx = i
			break
		}
	}
	if idx == -1 {
		return nil
	}
	svc.Backends = append(svc.Backends[:idx], svc.Backends[idx+1:]...)
	if err := a.Flux.UpsertNetworkService(ctx, *svc); err != nil {
		return fmt.Errorf("upsert service %s: %w", name, err)
	}
	return nil
}

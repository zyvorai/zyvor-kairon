// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"slices"
	"strings"

	"github.com/zyvorai/kairon/internal/model"
)

// withGuestGuard returns p with Agent.GuestDenyCIDRs added to DenyCidrs
// (duplicates skipped, p's own entries first). p is not modified. With no
// guard configured it returns p unchanged.
func (a *Agent) withGuestGuard(p model.VmNetworkPolicy) model.VmNetworkPolicy {
	return mergeDenyCIDRs(p, a.guardCIDRs())
}

// guardCIDRs is GuestDenyCIDRs, minus the IPv6 entries once FluxVM has refused
// them (guardIPv4Only), so a dataplane without IPv6 support is not rewritten
// every tick.
func (a *Agent) guardCIDRs() []string {
	if !a.guardIPv4Only {
		return a.GuestDenyCIDRs
	}
	var v4 []string
	for _, c := range a.GuestDenyCIDRs {
		if !strings.Contains(c, ":") {
			v4 = append(v4, c)
		}
	}
	return v4
}

// withGuestGuardV4Only is withGuestGuard without the IPv6 entries.
func (a *Agent) withGuestGuardV4Only(p model.VmNetworkPolicy) model.VmNetworkPolicy {
	var v4 []string
	for _, c := range a.GuestDenyCIDRs {
		if !strings.Contains(c, ":") {
			v4 = append(v4, c)
		}
	}
	// Drop guard entries that are IPv6 from p as well, since p already carries the full guard.
	out := p
	out.DenyCidrs = nil
	for _, c := range p.DenyCidrs {
		if strings.Contains(c, ":") && slices.Contains(a.GuestDenyCIDRs, c) {
			continue
		}
		out.DenyCidrs = append(out.DenyCidrs, c)
	}
	return mergeDenyCIDRs(out, v4)
}

func mergeDenyCIDRs(p model.VmNetworkPolicy, extra []string) model.VmNetworkPolicy {
	if len(extra) == 0 {
		return p
	}
	deny := slices.Clone(p.DenyCidrs)
	for _, c := range extra {
		if !slices.Contains(deny, c) {
			deny = append(deny, c)
		}
	}
	p.DenyCidrs = deny
	return p
}

// guestGuardCovers reports whether p already denies every guard CIDR.
func (a *Agent) guestGuardCovers(p model.VmNetworkPolicy) bool {
	for _, c := range a.guardCIDRs() {
		if !slices.Contains(p.DenyCidrs, c) {
			return false
		}
	}
	return true
}

// enforceGuestGuard adds the guest deny CIDRs to tap and macvtap Machines on
// this node that no policy path above has written this tick: not selected by a
// MachineNetworkPolicy, not tenant-fenced, and not left to the node-wide
// default-deny pass (all of which go through pushVMPolicy and so carry the
// guard already). Such a Machine otherwise keeps FluxVM's own policy
// untouched. Whatever policy FluxVM holds for it is kept and only the missing
// deny CIDRs are added, so a policy set directly on FluxVM is not replaced.
//
// user-mode Machines have no host-visible interface for a VM policy; their
// egress is spec.network.egress (docs/guides/machine-egress.md).
func (a *Agent) enforceGuestGuard(ctx context.Context, policies []model.MachineNetworkPolicy, machines []model.Machine) {
	if len(a.GuestDenyCIDRs) == 0 {
		return
	}
	for _, m := range machines {
		if m.Spec.NodeName != a.NodeName || !hasLiveRuntime(m) || userModeNetwork(m) {
			continue
		}
		if anyCurrentPolicySelects(policies, m) || len(a.fenceFor(m)) > 0 || a.NetworkDefaultDeny {
			continue
		}
		got, err := a.Flux.GetVMNetworkPolicy(ctx, m.Status.RuntimeID)
		if err != nil {
			a.log().Debug("guest guard: FluxVM policy read failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", err)
			continue
		}
		if a.guestGuardCovers(*got) {
			continue
		}
		if _, err := a.pushVMPolicy(ctx, m.Status.RuntimeID, *got); err != nil {
			a.Log.Error("guest deny guard push failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", err)
		}
	}
}

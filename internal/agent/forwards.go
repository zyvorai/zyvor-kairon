// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"errors"
	"strings"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/model"
)

type fwdKey struct {
	proto, addr string
	host, guest uint16
}

func recordKey(f fluxvm.RecordForward) fwdKey {
	p := strings.ToLower(f.Protocol)
	if p == "" {
		p = "tcp"
	}
	addr := f.HostAddr
	if addr == "0.0.0.0" {
		addr = ""
	}
	return fwdKey{p, addr, f.HostPort, f.GuestPort}
}

func specForward(f model.PortForward) fluxvm.RecordForward {
	return fluxvm.RecordForward{HostPort: f.HostPort, GuestPort: f.GuestPort, Protocol: f.Protocol}
}

// reconcileForwards applies spec.network.forwards to an existing user-mode
// VM through FluxVM's PUT /network/forwards (live hot-add/remove on a
// running QEMU guest, recorded for later starts). It returns the forwards
// now realized (status.appliedForwards) and whether that is known.
//
// FluxVM may hold forwards Kairon never asked for (its own control-path
// SSH); the list sent keeps every forward in the record except those Kairon
// applied earlier and has since dropped from the spec, so those survive and
// keep their listen address.
func (a *Agent) reconcileForwards(ctx context.Context, m model.Machine, rec *fluxvm.Record) (applied []model.PortForward, recorded bool, err error) {
	applied, recorded = m.Status.AppliedForwards, m.Status.AppliedForwardsRecorded
	if mode := m.Spec.Network.Mode; mode != "" && mode != "user" {
		return applied, recorded, nil
	}
	spec := m.Spec.Network.Forwards
	if recorded && !model.ForwardsDiffer(spec, applied) {
		return applied, recorded, nil
	}
	current := rec.Request.Network.Forwards
	have := map[fwdKey]bool{}
	for _, f := range current {
		have[recordKey(f)] = true
	}
	if !recorded {
		// A runtime from before forwards were tracked: if it already has
		// everything the spec asks for, adopt that as the baseline.
		all := true
		for _, f := range spec {
			if !have[recordKey(specForward(f))] {
				all = false
			}
		}
		if all {
			return spec, true, nil
		}
		applied = nil
	}

	dropped := map[fwdKey]bool{}
	inSpec := map[fwdKey]bool{}
	for _, f := range spec {
		inSpec[recordKey(specForward(f))] = true
	}
	for _, f := range applied {
		if k := recordKey(specForward(f)); !inSpec[k] {
			dropped[k] = true
		}
	}
	var desired []fluxvm.RecordForward
	kept := map[fwdKey]bool{}
	for _, f := range current {
		if k := recordKey(f); !dropped[k] {
			desired = append(desired, f)
			kept[k] = true
		}
	}
	for _, f := range spec {
		if k := recordKey(specForward(f)); !kept[k] {
			desired = append(desired, specForward(f))
			kept[k] = true
		}
	}
	if len(desired) == len(current) && allKeys(current, kept) {
		return spec, true, nil // FluxVM already matches
	}
	if _, err := a.Flux.SetForwards(ctx, rec.ID(), desired); err != nil {
		if errors.Is(err, fluxvm.ErrForwardsUnsupported) {
			a.noteForwardsUnsupported(m)
		}
		return m.Status.AppliedForwards, m.Status.AppliedForwardsRecorded, err
	}
	return spec, true, nil
}

func allKeys(l []fluxvm.RecordForward, set map[fwdKey]bool) bool {
	for _, f := range l {
		if !set[recordKey(f)] {
			return false
		}
	}
	return true
}

// noteForwardsUnsupported logs once per Machine that FluxVM cannot change
// forwards, instead of every reconcile tick.
func (a *Agent) noteForwardsUnsupported(m model.Machine) {
	if _, seen := a.forwardsUnsupportedLogged.LoadOrStore(m.Namespace()+"/"+m.Metadata.Name, true); !seen {
		a.Log.Warn("FluxVM has no port-forward update endpoint; spec.network.forwards changes apply only when the VM runtime is recreated", "namespace", m.Namespace(), "machine", m.Metadata.Name)
	}
}

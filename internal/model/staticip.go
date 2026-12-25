// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"strings"
)

// StaticIP is a fixed IPv4 configuration for the primary NIC of a Machine on
// the operator's own network (mode tap with a bridge, or macvtap). Kairon
// writes it into the guest through cloud-init as a systemd-networkd file; see
// docs/guides/machine-network.md. It is applied on first boot only.
type StaticIP struct {
	// Address is the guest address with its prefix length, e.g. 192.168.10.50/24.
	Address string `json:"address"`
	// Gateway is the default gateway, inside Address's subnet; empty sets no route.
	Gateway string `json:"gateway,omitempty"`
	// DNS are resolver addresses, at most MaxStaticDNS.
	DNS []string `json:"dns,omitempty"`
}

// MaxStaticDNS bounds spec.network.staticIP.dns.
const MaxStaticDNS = 3

// StaticIPGuestFile is where the guest's network configuration is written. The
// 00- prefix sorts it before the DHCP files netplan and images ship.
const StaticIPGuestFile = "/etc/systemd/network/00-kairon-static.network"

// ValidateStaticIP checks spec.network.staticIP against the rest of the spec.
func ValidateStaticIP(n NetworkSpec) error {
	s := n.StaticIP
	if s == nil {
		return nil
	}
	const f = "spec.network.staticIP"
	switch {
	case n.VirtualNetwork != nil:
		return fmt.Errorf("%s cannot be combined with virtualNetwork (use spec.network.virtualNetwork.ip)", f)
	case n.Mode != "tap" && n.Mode != "macvtap":
		return fmt.Errorf("%s needs spec.network.mode tap or macvtap (got %q)", f, n.Mode)
	case n.NetNS:
		return fmt.Errorf("%s cannot be combined with netns (FluxVM reserves the address; see spec.network.staticNetwork)", f)
	case n.StaticNetwork:
		return fmt.Errorf("%s cannot be combined with staticNetwork", f)
	case n.CiliumAttach:
		return fmt.Errorf("%s cannot be combined with ciliumAttach", f)
	case n.Mode == "tap" && n.Bridge == "":
		return fmt.Errorf("%s needs spec.network.bridge in mode tap", f)
	case n.Mode == "macvtap" && n.Parent == "":
		return fmt.Errorf("%s needs spec.network.parent in mode macvtap", f)
	}
	p, err := netip.ParsePrefix(s.Address)
	if err != nil || !p.Addr().Is4() {
		return fmt.Errorf("%s.address %q is not an IPv4 address with a prefix length (e.g. 192.168.10.50/24)", f, s.Address)
	}
	if p.Bits() < 8 || p.Bits() > 30 {
		return fmt.Errorf("%s.address %q: prefix length must be 8..30", f, s.Address)
	}
	if err := staticHost(p, p.Addr()); err != nil {
		return fmt.Errorf("%s.address %q %w", f, s.Address, err)
	}
	if s.Gateway != "" {
		gw, err := netip.ParseAddr(s.Gateway)
		if err != nil || !gw.Is4() {
			return fmt.Errorf("%s.gateway %q is not an IPv4 address", f, s.Gateway)
		}
		if !p.Contains(gw) {
			return fmt.Errorf("%s.gateway %s is outside %s", f, gw, p.Masked())
		}
		if gw == p.Addr() {
			return fmt.Errorf("%s.gateway %s is the Machine's own address", f, gw)
		}
		if err := staticHost(p, gw); err != nil {
			return fmt.Errorf("%s.gateway %q %w", f, s.Gateway, err)
		}
	}
	if len(s.DNS) > MaxStaticDNS {
		return fmt.Errorf("%s.dns: at most %d", f, MaxStaticDNS)
	}
	for i, d := range s.DNS {
		a, err := netip.ParseAddr(d)
		if err != nil || !a.Is4() || a.IsUnspecified() || a.IsMulticast() {
			return fmt.Errorf("%s.dns[%d] %q is not a usable IPv4 address", f, i, d)
		}
	}
	return nil
}

// staticHost rejects an address that cannot be a host's inside p.
func staticHost(p netip.Prefix, a netip.Addr) error {
	if !a.IsGlobalUnicast() {
		return fmt.Errorf("is not a unicast host address")
	}
	b := a.As4()
	v := binary.BigEndian.Uint32(b[:])
	hostMask := uint32(1)<<(32-p.Bits()) - 1
	switch v & hostMask {
	case 0:
		return fmt.Errorf("is the network address of %s", p.Masked())
	case hostMask:
		return fmt.Errorf("is the broadcast address of %s", p.Masked())
	}
	return nil
}

// NetworkdConfig renders the guest's systemd-networkd file for the NIC with mac.
// s must have passed ValidateStaticIP.
func (s StaticIP) NetworkdConfig(mac string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[Match]\nMACAddress=%s\n\n[Network]\nDHCP=no\nAddress=%s\n", strings.ToLower(mac), s.Address)
	if s.Gateway != "" {
		fmt.Fprintf(&b, "Gateway=%s\n", s.Gateway)
	}
	for _, d := range s.DNS {
		fmt.Fprintf(&b, "DNS=%s\n", d)
	}
	return b.String()
}

// staticIPClaim is what two Machines must not share: the address on one host
// bridge or parent interface.
func staticIPClaim(m Machine) (string, bool) {
	n := m.Spec.Network
	if n.StaticIP == nil {
		return "", false
	}
	p, err := netip.ParsePrefix(n.StaticIP.Address)
	if err != nil {
		return "", false
	}
	if n.Mode == "macvtap" {
		return "parent " + n.Parent + " " + p.Addr().String(), true
	}
	return "bridge " + n.Bridge + " " + p.Addr().String(), true
}

// StaticIPHolder returns the Machine of others that keeps m from using its
// static address, if any. Among Machines claiming the same address on the same
// bridge (or macvtap parent), in any namespace, one that already has a runtime
// wins, then the oldest, then the first by namespace/name, so every caller
// picks the same one.
func StaticIPHolder(m Machine, others []Machine) (Machine, bool) {
	claim, ok := staticIPClaim(m)
	if !ok {
		return Machine{}, false
	}
	best := m
	for _, o := range others {
		if o.Namespace() == m.Namespace() && o.Metadata.Name == m.Metadata.Name {
			continue
		}
		if c, ok := staticIPClaim(o); ok && c == claim && staticIPBefore(o, best) {
			best = o
		}
	}
	if best.Namespace() == m.Namespace() && best.Metadata.Name == m.Metadata.Name {
		return Machine{}, false
	}
	return best, true
}

func staticIPBefore(a, b Machine) bool {
	if ar, br := a.Status.RuntimeID != "", b.Status.RuntimeID != ""; ar != br {
		return ar
	}
	if at, bt := a.Metadata.CreationTimestamp, b.Metadata.CreationTimestamp; !at.Equal(bt) {
		return at.Before(bt)
	}
	return a.Namespace()+"/"+a.Metadata.Name < b.Namespace()+"/"+b.Metadata.Name
}

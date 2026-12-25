// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"strings"
	"testing"
	"time"
)

func TestValidateStaticIP(t *testing.T) {
	ip := func(a, gw string, dns ...string) *StaticIP { return &StaticIP{Address: a, Gateway: gw, DNS: dns} }
	ok := ip("192.168.10.50/24", "192.168.10.1", "1.1.1.1")
	bridged := func(s *StaticIP) NetworkSpec { return NetworkSpec{Mode: "tap", Bridge: "br0", StaticIP: s} }
	for name, tc := range map[string]struct {
		n    NetworkSpec
		want string
	}{
		"unset":            {NetworkSpec{Mode: "user"}, ""},
		"tap bridge":       {bridged(ok), ""},
		"macvtap":          {NetworkSpec{Mode: "macvtap", Parent: "eth0", StaticIP: ok}, ""},
		"no gateway":       {bridged(ip("10.0.0.7/30", "")), "broadcast"},
		"no gateway ok":    {bridged(ip("10.0.0.5/24", "")), ""},
		"user":             {NetworkSpec{Mode: "user", StaticIP: ok}, "mode tap or macvtap"},
		"unset mode":       {NetworkSpec{StaticIP: ok}, "mode tap or macvtap"},
		"netns":            {NetworkSpec{Mode: "tap", NetNS: true, Bridge: "br0", StaticIP: ok}, "netns"},
		"staticNetwork":    {NetworkSpec{Mode: "tap", Bridge: "br0", StaticNetwork: true, StaticIP: ok}, "staticNetwork"},
		"cilium":           {NetworkSpec{Mode: "tap", Bridge: "br0", CiliumAttach: true, StaticIP: ok}, "ciliumAttach"},
		"vnet":             {NetworkSpec{VirtualNetwork: &MachineVirtualNetwork{Name: "v"}, StaticIP: ok}, "virtualNetwork.ip"},
		"tap no bridge":    {NetworkSpec{Mode: "tap", StaticIP: ok}, "needs spec.network.bridge"},
		"macvtap noparent": {NetworkSpec{Mode: "macvtap", StaticIP: ok}, "needs spec.network.parent"},
		"no prefix":        {bridged(ip("192.168.10.50", "")), "prefix length"},
		"ipv6":             {bridged(ip("fd00::2/64", "")), "IPv4"},
		"prefix 31":        {bridged(ip("192.168.10.50/31", "")), "8..30"},
		"network address":  {bridged(ip("192.168.10.0/24", "")), "network address"},
		"broadcast":        {bridged(ip("192.168.10.255/24", "")), "broadcast"},
		"loopback":         {bridged(ip("127.0.0.2/8", "")), "unicast"},
		"multicast":        {bridged(ip("224.0.0.5/24", "")), "unicast"},
		"gateway outside":  {bridged(ip("192.168.10.50/24", "192.168.11.1")), "outside"},
		"gateway is self":  {bridged(ip("192.168.10.50/24", "192.168.10.50")), "own address"},
		"gateway garbage":  {bridged(ip("192.168.10.50/24", "gw")), "not an IPv4"},
		"gateway net":      {bridged(ip("192.168.10.50/24", "192.168.10.0")), "network address"},
		"dns garbage":      {bridged(ip("192.168.10.50/24", "", "1.1.1.1\nAddress=6.6.6.6/24")), "dns[0]"},
		"dns too many":     {bridged(ip("192.168.10.50/24", "", "1.1.1.1", "8.8.8.8", "9.9.9.9", "4.4.4.4")), "at most 3"},
	} {
		t.Run(name, func(t *testing.T) {
			err := ValidateStaticIP(tc.n)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestStaticIPNetworkdConfig(t *testing.T) {
	got := StaticIP{Address: "192.168.10.50/24", Gateway: "192.168.10.1", DNS: []string{"1.1.1.1", "8.8.8.8"}}.NetworkdConfig("52:54:00:AA:BB:CC")
	want := "[Match]\nMACAddress=52:54:00:aa:bb:cc\n\n[Network]\nDHCP=no\nAddress=192.168.10.50/24\nGateway=192.168.10.1\nDNS=1.1.1.1\nDNS=8.8.8.8\n"
	if got != want {
		t.Fatalf("got %q", got)
	}
}

func TestStaticIPHolder(t *testing.T) {
	m := func(ns, name, bridge, addr, runtime string, age int) Machine {
		return Machine{
			Metadata: ObjectMeta{Namespace: ns, Name: name, CreationTimestamp: time.Unix(int64(1000-age), 0)},
			Spec:     MachineSpec{Network: NetworkSpec{Mode: "tap", Bridge: bridge, StaticIP: &StaticIP{Address: addr}}},
			Status:   MachineStatus{RuntimeID: runtime},
		}
	}
	old := m("a", "old", "br0", "10.0.0.5/24", "", 10)
	young := m("b", "young", "br0", "10.0.0.5/16", "", 1)
	running := m("c", "running", "br0", "10.0.0.5/24", "rt", 0)
	for name, tc := range map[string]struct {
		m      Machine
		others []Machine
		holder string
	}{
		"oldest wins":          {young, []Machine{old, young}, "old"},
		"oldest keeps":         {old, []Machine{old, young}, ""},
		"running beats oldest": {old, []Machine{old, running}, "running"},
		"other bridge":         {young, []Machine{m("a", "x", "br1", "10.0.0.5/24", "", 10)}, ""},
		"other address":        {young, []Machine{m("a", "x", "br0", "10.0.0.6/24", "", 10)}, ""},
		"no static ip":         {Machine{}, []Machine{old}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			o, taken := StaticIPHolder(tc.m, tc.others)
			if taken != (tc.holder != "") || o.Metadata.Name != tc.holder {
				t.Fatalf("got %q %v, want %q", o.Metadata.Name, taken, tc.holder)
			}
		})
	}
}

func TestEffectiveNetworkGivesStaticIPAMac(t *testing.T) {
	for _, mode := range []string{"tap", "macvtap"} {
		m := Machine{Metadata: ObjectMeta{Namespace: "a", Name: "b"}, Spec: MachineSpec{Network: NetworkSpec{Mode: mode, StaticIP: &StaticIP{Address: "10.0.0.5/24"}}}}
		if got := m.EffectiveNetwork().MAC; got != DefaultMAC("a", "b") {
			t.Fatalf("%s: mac %q", mode, got)
		}
	}
}

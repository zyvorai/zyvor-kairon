// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"reflect"
	"strings"
	"testing"
)

func TestFormatCPUListAndLabel(t *testing.T) {
	cases := []struct {
		cpus      []uint32
		list, lbl string
	}{
		{nil, "", ""},
		{[]uint32{4}, "4", "4"},
		{[]uint32{0, 1, 2, 3, 8}, "0-3,8", "0-3_8"},
		{[]uint32{0, 2, 4}, "0,2,4", "0_2_4"},
	}
	for _, c := range cases {
		if got := FormatCPUList(c.cpus); got != c.list {
			t.Errorf("FormatCPUList(%v) = %q, want %q", c.cpus, got, c.list)
		}
		got, err := FormatCPULabel(c.cpus)
		if err != nil || got != c.lbl {
			t.Errorf("FormatCPULabel(%v) = %q, %v; want %q", c.cpus, got, err, c.lbl)
		}
	}
	// Every other CPU of a big host overflows the 63-character label.
	var wide []uint32
	for i := uint32(0); i < 64; i += 2 {
		wide = append(wide, i)
	}
	if _, err := FormatCPULabel(wide); err == nil || !strings.Contains(err.Error(), "63") {
		t.Fatalf("an oversized label must be refused, got %v", err)
	}
}

func TestTopologyHelpers(t *testing.T) {
	mt := TopologyMediatedType{ID: "nvidia-558", Name: "GRID A100-3-20C"}
	for _, p := range []string{"nvidia-558", "grid a100-3-20c", "GRID A100-3-20C"} {
		if !mt.Matches(p) {
			t.Errorf("profile %q must match", p)
		}
	}
	if mt.Matches("nvidia-1") || (TopologyMediatedType{ID: "x"}).Matches("") {
		t.Error("unrelated or empty profile must not match")
	}
	if (AllocatedDevice{}).Mediated() || !(AllocatedDevice{UUID: "u"}).Mediated() {
		t.Error("Mediated follows the UUID")
	}
	if (MachineDevice{}).DeviceCount() != 1 || (MachineDevice{Count: -2}).DeviceCount() != 1 || (MachineDevice{Count: 4}).DeviceCount() != 4 {
		t.Error("DeviceCount defaults to 1 and keeps positive counts")
	}
	d := MachineDevice{Alignment: []string{AlignSameNUMA}}
	if !d.Aligned(AlignSameNUMA) || d.Aligned(AlignSamePCIeRoot) {
		t.Error("Aligned checks membership")
	}
}

func TestValidateTopologyUpdateLocksScheduledMachine(t *testing.T) {
	old := MachineSpec{Topology: &TopologySpec{Policy: TopologyPolicyRestricted}}
	cur := MachineSpec{Topology: &TopologySpec{Policy: TopologyPolicySingleNUMANode}}
	if err := ValidateTopologyUpdate(old, cur); err != nil {
		t.Fatalf("an unscheduled machine may change topology: %v", err)
	}
	old.NodeName, cur.NodeName = "n1", "n1"
	if err := ValidateTopologyUpdate(old, cur); err == nil {
		t.Fatal("a scheduled machine must not change topology")
	}
	cur.Topology = old.Topology
	if err := ValidateTopologyUpdate(old, cur); err != nil {
		t.Fatalf("unchanged topology must pass: %v", err)
	}
	cur.Devices = []MachineDevice{{Name: "nic"}}
	if err := ValidateTopologyUpdate(old, cur); err == nil {
		t.Fatal("adding a device after scheduling must be refused")
	}
}

func TestValidateCiliumAttachAndDataplaneMode(t *testing.T) {
	if err := ValidateCiliumAttach(NetworkSpec{Mode: "user"}); err != nil {
		t.Fatalf("no attach requested: %v", err)
	}
	bad := []NetworkSpec{
		{CiliumAttach: true, Mode: "user", NetNS: true},
		{CiliumAttach: true, Mode: "tap"},
		{CiliumAttach: true, Mode: "tap", NetNS: true, DataplaneMode: "bogus"},
	}
	for i, n := range bad {
		if err := ValidateCiliumAttach(n); err == nil {
			t.Errorf("case %d must be refused", i)
		}
	}
	if err := ValidateCiliumAttach(NetworkSpec{CiliumAttach: true, Mode: "TAP", NetNS: true, DataplaneMode: "eBPF"}); err != nil {
		t.Fatalf("valid attach: %v", err)
	}
	for _, m := range []string{"", "legacy", "EBPF", "cilium"} {
		if err := ValidateDataplaneMode(NetworkSpec{DataplaneMode: m}); err != nil {
			t.Errorf("mode %q: %v", m, err)
		}
	}
	if err := ValidateDataplaneMode(NetworkSpec{DataplaneMode: "dpdk"}); err == nil {
		t.Error("an unknown dataplane mode must be refused")
	}
}

func TestExtraInterfaces(t *testing.T) {
	a := ExtraInterfaceMAC("uid-1", ExtraInterface{Name: "n2"})
	if a != ExtraInterfaceMAC("uid-1", ExtraInterface{Name: "n2"}) {
		t.Error("derived MAC must be stable")
	}
	if a == ExtraInterfaceMAC("uid-1", ExtraInterface{Name: "n3"}) || a == ExtraInterfaceMAC("uid-2", ExtraInterface{Name: "n2"}) {
		t.Error("derived MAC must depend on machine UID and name")
	}
	if !strings.HasPrefix(a, "02:") || len(a) != 17 {
		t.Errorf("want a locally administered unicast MAC, got %q", a)
	}
	if got := ExtraInterfaceMAC("u", ExtraInterface{Name: "x", MAC: "AA:BB:CC:DD:EE:FF"}); got != "aa:bb:cc:dd:ee:ff" {
		t.Errorf("explicit MAC is lower-cased, got %q", got)
	}

	tap := func(ifs ...ExtraInterface) NetworkSpec { return NetworkSpec{Mode: "tap", ExtraInterfaces: ifs} }
	ok := ExtraInterface{Name: "a", Bridge: "br0"}
	if err := ValidateExtraInterfaces(NetworkSpec{Mode: "user"}); err != nil {
		t.Fatalf("none requested: %v", err)
	}
	if err := ValidateExtraInterfaces(tap(ok, ExtraInterface{Name: "b", Bridge: "br1", MAC: "02:00:00:00:00:01"})); err != nil {
		t.Fatalf("valid: %v", err)
	}
	bad := map[string]NetworkSpec{
		"mode":      {Mode: "user", ExtraInterfaces: []ExtraInterface{ok}},
		"too many":  tap(ok, ExtraInterface{Name: "b", Bridge: "x"}, ExtraInterface{Name: "c", Bridge: "x"}, ExtraInterface{Name: "d", Bridge: "x"}),
		"no name":   tap(ExtraInterface{Bridge: "br0"}),
		"no bridge": tap(ExtraInterface{Name: "a"}),
		"dup":       tap(ok, ok),
		"bad mac":   tap(ExtraInterface{Name: "a", Bridge: "b", MAC: "zz"}),
		"8 octets":  tap(ExtraInterface{Name: "a", Bridge: "b", MAC: "00:00:00:00:00:00:00:01"}),
	}
	for name, n := range bad {
		if err := ValidateExtraInterfaces(n); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

func TestPortRulesCoverTCPAndUDP(t *testing.T) {
	for in, want := range map[string]string{"443": "tcp/443", "udp/53": "udp/53", "0": "0", "70000": "70000", "x": "x"} {
		if got := NormalizePortRule(in); got != want {
			t.Errorf("NormalizePortRule(%q) = %q, want %q", in, got, want)
		}
	}
	if got := NormalizePortRule(" 80 "); got != "tcp/80" {
		t.Errorf("surrounding space: %q", got)
	}
	if NormalizePortRules(nil) != nil {
		t.Error("nil stays nil")
	}
	if got := NormalizePortRules([]string{"22", "UDP/53"}); !reflect.DeepEqual(got, []string{"tcp/22", "UDP/53"}) {
		t.Errorf("got %v", got)
	}
	for _, r := range []string{"tcp/1", "UDP/65535", "sctp/38412", "icmp/0", "icmp6/0", "icmpv6/0"} {
		if err := ValidatePortRule(r); err != nil {
			t.Errorf("%s: %v", r, err)
		}
	}
	for _, r := range []string{"443", "gre/1", "tcp/0", "udp/0", "udp/65536", "tcp/abc", "tcp/"} {
		if err := ValidatePortRule(r); err == nil {
			t.Errorf("%s must be refused", r)
		}
	}
}

func TestNetworkNamingHelpers(t *testing.T) {
	g := NetworkSecurityGroup{Metadata: ObjectMeta{Name: "sg"}}
	if g.Namespace() != DefaultNamespace || g.FluxGroupName() != "sg" {
		t.Errorf("defaults: %q %q", g.Namespace(), g.FluxGroupName())
	}
	g.Metadata.Namespace, g.Spec.GroupName = "ns", "custom"
	if g.Namespace() != "ns" || g.FluxGroupName() != "custom" {
		t.Errorf("explicit: %q %q", g.Namespace(), g.FluxGroupName())
	}
	if (MachineNetworkPolicy{}).Namespace() != DefaultNamespace {
		t.Error("policy namespace default")
	}
	if LabelsMatch(map[string]string{"a": "b"}, nil) {
		t.Error("an empty selector matches nothing")
	}
	if !LabelsMatch(map[string]string{"a": "b", "c": "d"}, map[string]string{"a": "b"}) {
		t.Error("subset selector matches")
	}
	if LabelsMatch(nil, map[string]string{"a": "b"}) || LabelsMatch(map[string]string{"a": "x"}, map[string]string{"a": "b"}) {
		t.Error("missing or different label must not match")
	}
}

func TestVirtualNetworkHelpers(t *testing.T) {
	if err := ValidateVirtualNetworkSpec(VirtualNetworkSpec{CIDR: "10.1.0.0/24"}); err != nil {
		t.Fatalf("valid: %v", err)
	}
	for name, s := range map[string]VirtualNetworkSpec{
		"cidr":      {CIDR: "nope"},
		"ipv6":      {CIDR: "fd00::/64"},
		"gateway":   {CIDR: "10.1.0.0/24", Gateway: "10.2.0.1"},
		"vni range": {CIDR: "10.1.0.0/24", VNI: VNIMax + 1},
	} {
		if err := ValidateVirtualNetworkSpec(s); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	used := map[uint32]bool{VNIAutoMin: true, VNIAutoMin + 1: true}
	if v, err := AllocateVNI(used); err != nil || v != VNIAutoMin+2 {
		t.Errorf("AllocateVNI = %d, %v", v, err)
	}
	if n := (VirtualNetwork{Metadata: ObjectMeta{Namespace: "x"}}).Namespace(); n != "x" {
		t.Errorf("namespace %q", n)
	}

	var n Node
	if NodeInternalIP(n) != "" {
		t.Error("no addresses")
	}
	n.Status.Addresses = []NodeAddress{{Type: "Hostname", Address: "h"}, {Type: "InternalIP", Address: "  "}, {Type: "InternalIP", Address: " 10.0.0.5 "}}
	if got := NodeInternalIP(n); got != "10.0.0.5" {
		t.Errorf("NodeInternalIP = %q", got)
	}
	st := VirtualNetworkStatus{Allocations: []VirtualNetworkAllocation{{Machine: "a", IP: "10.1.0.2"}}}
	if a, ok := st.AllocationFor("a"); !ok || a.IP != "10.1.0.2" {
		t.Errorf("AllocationFor a = %v %v", a, ok)
	}
	if _, ok := st.AllocationFor("b"); ok {
		t.Error("unknown machine has no allocation")
	}
}

func TestValidateMachineVirtualNetworkRejections(t *testing.T) {
	vn := &MachineVirtualNetwork{Name: "v"}
	bad := map[string]NetworkSpec{
		"no name":   {VirtualNetwork: &MachineVirtualNetwork{}},
		"macvtap":   {Mode: "macvtap", VirtualNetwork: vn},
		"netns":     {Mode: "tap", NetNS: true, VirtualNetwork: vn},
		"bridge":    {Mode: "tap", Bridge: "br0", VirtualNetwork: vn},
		"extra":     {Mode: "tap", ExtraInterfaces: []ExtraInterface{{Name: "a", Bridge: "b"}}, VirtualNetwork: vn},
		"cilium":    {Mode: "tap", CiliumAttach: true, VirtualNetwork: vn},
		"legacy":    {Mode: "tap", DataplaneMode: "Legacy", VirtualNetwork: vn},
		"ipv6 ip":   {Mode: "tap", VirtualNetwork: &MachineVirtualNetwork{Name: "v", IP: "fd00::2"}},
		"bad float": {Mode: "tap", VirtualNetwork: &MachineVirtualNetwork{Name: "v", FloatingIP: "x"}},
	}
	for name, n := range bad {
		if err := ValidateMachineVirtualNetwork(n); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if err := ValidateMachineVirtualNetwork(NetworkSpec{Mode: "tap", VirtualNetwork: &MachineVirtualNetwork{Name: "v", IP: "10.1.0.9", FloatingIP: "192.0.2.1"}}); err != nil {
		t.Fatalf("valid: %v", err)
	}
}

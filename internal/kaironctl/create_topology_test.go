// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"flag"
	"reflect"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func TestParseDeviceFlag(t *testing.T) {
	d, err := parseDeviceFlag("name=data,class=nic,count=2,vendor=mellanox,model=101e,vf,same-numa,same-numa")
	if err != nil {
		t.Fatal(err)
	}
	want := model.MachineDevice{Name: "data", Class: "nic", Count: 2, Vendor: "mellanox", Model: "101e",
		VirtualFunction: true, Alignment: []string{model.AlignSameNUMA}}
	if !reflect.DeepEqual(d, want) {
		t.Fatalf("got %+v want %+v", d, want)
	}
	for _, bad := range []string{"count=2", "class=nic,count=x", "class=nic,bogus=1", "class=nic,vf=true", "class=nic,name"} {
		if _, err := parseDeviceFlag(bad); err == nil {
			t.Errorf("%q: expected an error", bad)
		}
	}
}

func TestParseDeviceFlagsNamesUnnamed(t *testing.T) {
	got, err := parseDeviceFlags([]string{"class=nic,vf", "class=nic,vf", "class=gpu", "class=nic,name=nic-2"})
	if err != nil {
		t.Fatal(err)
	}
	names := []string{got[0].Name, got[1].Name, got[2].Name, got[3].Name}
	if want := []string{"nic", "nic-3", "gpu", "nic-2"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("names %v want %v", names, want)
	}
}

func specFromArgs(t *testing.T, args ...string) model.MachineSpec {
	t.Helper()
	fs := flag.NewFlagSet("create", flag.ContinueOnError)
	fs.SetOutput(&bytes.Buffer{})
	specFn, _ := machineSpecFromFlags(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	return specFn()
}

func TestMachineSpecTopologyFlags(t *testing.T) {
	spec := specFromArgs(t, "--hugepages", "--hugepage-size", "1Gi", "--cpu-pinning",
		"--topology-policy", "single-numa-node", "--device", "class=nic,count=2,vf,same-numa")
	if spec.Topology == nil || spec.Topology.Policy != "single-numa-node" || spec.Topology.HugepageSize != "1Gi" {
		t.Fatalf("topology %+v", spec.Topology)
	}
	if !spec.Resources.Hugepages || !spec.Resources.CPUPinning {
		t.Fatalf("resources %+v", spec.Resources)
	}
	if len(spec.Devices) != 1 || spec.Devices[0].Name != "nic" || !spec.Devices[0].VirtualFunction ||
		!reflect.DeepEqual(spec.Devices[0].Alignment, []string{model.AlignSameNUMA}) {
		t.Fatalf("devices %+v", spec.Devices)
	}
}

func TestMachineSpecNoTopologyFlagsUnchanged(t *testing.T) {
	spec := specFromArgs(t)
	if spec.Topology != nil || spec.Devices != nil || spec.Resources.Hugepages || spec.Resources.CPUPinning {
		t.Fatalf("defaults changed: %+v", spec)
	}
}

func TestTopologyFlagsValidated(t *testing.T) {
	// A policy without --cpu-pinning is the webhook's rule; the CLI reports it first.
	spec := model.MachineSpec{Topology: &model.TopologySpec{Policy: "restricted"}}
	if err := model.ValidateTopology(spec); err == nil || !strings.Contains(err.Error(), "cpuPinning") {
		t.Fatalf("want cpuPinning error, got %v", err)
	}
}

func TestValidateQuotaQuantities(t *testing.T) {
	if err := validateQuotaQuantities("40", "160Gi"); err != nil {
		t.Fatal(err)
	}
	if err := validateQuotaQuantities("", ""); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"abc", ""}, {"", "4Xi"}, {"0", ""}} {
		if err := validateQuotaQuantities(c[0], c[1]); err == nil {
			t.Errorf("%v: expected an error", c)
		}
	}
}

func TestValidateBudgetBounds(t *testing.T) {
	for _, ok := range []string{"", "0", "2", "50%", "100%"} {
		if err := validateBudgetBounds(ok, ""); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"abc", "-1", "150%", "1.5", "%"} {
		if err := validateBudgetBounds("", bad); err == nil {
			t.Errorf("%q: expected an error", bad)
		}
	}
}

func TestCreateImageSpec(t *testing.T) {
	cases := map[string]model.ImageSpec{
		"/var/lib/fluxvm/images/a.qcow2": {Path: "/var/lib/fluxvm/images/a.qcow2"},
		"catalog:ubuntu-24.04":           {CatalogName: "ubuntu-24.04"},
		"image:ubuntu-v3":                {ImageRef: "ubuntu-v3"},
		"relative.qcow2":                 {Path: "relative.qcow2"},
	}
	for in, want := range cases {
		if got := createImageSpec(in); got != want {
			t.Errorf("%q: got %+v want %+v", in, got, want)
		}
	}
}

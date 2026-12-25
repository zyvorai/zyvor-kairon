// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package fluxvm

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func TestBuildCreateRequestStaticIP(t *testing.T) {
	own := model.CloudInitFile{Path: "/etc/motd", Content: "hi"}
	m := model.Machine{
		Metadata: model.ObjectMeta{Name: "web", Namespace: "prod"},
		Spec: model.MachineSpec{
			Image: model.ImageSpec{Path: "/i.qcow2"}, Resources: model.ResourceSpec{CPU: "1", Memory: "1Gi"},
			Network:   model.NetworkSpec{Mode: "macvtap", Parent: "eth0", MAC: "52:54:00:AA:BB:CC", StaticIP: &model.StaticIP{Address: "192.168.10.50/24"}},
			CloudInit: model.CloudInitSpec{RunCmd: []string{"echo mine"}, WriteFiles: []model.CloudInitFile{own}},
		},
	}
	req, err := buildCreateRequest(m, "qemu", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ci := req.CloudInit
	if len(ci.RunCmd) != 2 || ci.RunCmd[1] != "echo mine" || len(ci.WriteFiles) != 2 || ci.WriteFiles[0].Path != own.Path {
		t.Fatalf("cloud-init %+v", ci)
	}
	f := ci.WriteFiles[1]
	if f.Path != model.StaticIPGuestFile || !strings.Contains(f.Content, "MACAddress=52:54:00:aa:bb:cc") || !strings.Contains(f.Content, "Address=192.168.10.50/24") {
		t.Fatalf("file %+v", f)
	}
	if p := ci.PrimaryNIC; p == nil || p.MAC != "52:54:00:aa:bb:cc" || p.Address != "192.168.10.50/24" || p.Gateway != "" {
		t.Fatalf("primary NIC %+v", p)
	}
	if body, err := json.Marshal(ci); err != nil || !strings.Contains(string(body), `"primary_nic":{"mac":"52:54:00:aa:bb:cc","address":"192.168.10.50/24"}`) {
		t.Fatalf("request JSON %s (%v)", body, err)
	}
	if len(m.Spec.CloudInit.WriteFiles) != 1 || len(m.Spec.CloudInit.RunCmd) != 1 {
		t.Fatalf("spec was modified: %+v", m.Spec.CloudInit)
	}

	m.Spec.Network = model.NetworkSpec{Mode: "user", StaticIP: &model.StaticIP{Address: "192.168.10.50/24"}}
	if _, err := buildCreateRequest(m, "qemu", nil, nil); err == nil {
		t.Fatal("user-mode staticIP accepted")
	}
}

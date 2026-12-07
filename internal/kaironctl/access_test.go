// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func TestAccessPatch(t *testing.T) {
	if _, err := accessPatch(accessOptions{}, nil); err == nil {
		t.Fatal("empty request must error")
	}
	p, err := accessPatch(accessOptions{SSH: true, Hostname: "a.example"}, &model.GatewayAccessSpec{RDP: true})
	if err != nil {
		t.Fatal(err)
	}
	g := p["spec"].(map[string]any)["access"].(map[string]any)["gateway"].(model.GatewayAccessSpec)
	if !g.SSH || !g.RDP || g.Hostname != "a.example" {
		t.Fatalf("merged=%+v", g)
	}
	off, _ := accessPatch(accessOptions{Off: true}, g2(g))
	if v, ok := off["spec"].(map[string]any)["access"]; !ok || v != nil {
		t.Fatalf("--off must null spec.access: %v", off)
	}
	if _, err := accessPatch(accessOptions{SSH: true, Hostname: "bad host"}, nil); err == nil {
		t.Fatal("bad hostname accepted")
	}
}

func g2(g model.GatewayAccessSpec) *model.GatewayAccessSpec { return &g }

func TestWriteAccess(t *testing.T) {
	m := model.Machine{Metadata: model.ObjectMeta{Name: "vm"}}
	var b bytes.Buffer
	writeAccess(&b, m)
	if !strings.Contains(b.String(), "no gateway access requested") {
		t.Fatal(b.String())
	}
	m.Spec.Access = &model.AccessSpec{Gateway: &model.GatewayAccessSpec{SSH: true}}
	m.Status.Access = &model.AccessStatus{Gateway: []model.GatewayEndpointStatus{{Protocol: "ssh", Address: "1.2.3.4", Port: 2222, RouteKind: "TCPRoute", Route: "vm-gw-ssh", NodeIP: "10.0.0.5", HostPort: 20022}}}
	b.Reset()
	writeAccess(&b, m)
	if !strings.Contains(b.String(), "1.2.3.4:2222") || !strings.Contains(b.String(), "not reported yet") {
		t.Fatal(b.String())
	}
}

func TestCheckAccessPersisted(t *testing.T) {
	m := model.Machine{Metadata: model.ObjectMeta{Name: "vm1"}}
	if err := checkAccessPersisted(accessOptions{SSH: true}, m, "v1.2.3"); err == nil || !strings.Contains(err.Error(), "CRD is older than this client") && strings.Contains(err.Error(), "v1.2.3/deploy/crd.yaml") {
		t.Fatalf("pruned spec.access must be an error, got %v", err)
	}
	if err := checkAccessPersisted(accessOptions{Off: true}, m, "v1.2.3"); err != nil {
		t.Fatalf("--off must not complain: %v", err)
	}
	m.Spec.Access = &model.AccessSpec{Gateway: &model.GatewayAccessSpec{SSH: true}}
	if err := checkAccessPersisted(accessOptions{SSH: true}, m, "v1.2.3"); err != nil {
		t.Fatalf("persisted access rejected: %v", err)
	}
}

func TestWriteAccessShowsListenerInUse(t *testing.T) {
	m := model.Machine{
		Metadata: model.ObjectMeta{Name: "vm2"},
		Spec:     model.MachineSpec{Access: &model.AccessSpec{Gateway: &model.GatewayAccessSpec{SSH: true}}},
		Status: model.MachineStatus{Conditions: []model.Condition{{
			Type: model.ConditionGatewayReady, Status: "False", Reason: model.ReasonListenerInUse,
			Message: `ssh: listener "ssh" of Gateway "edge" is already used by a route in another namespace`,
		}}},
	}
	var b strings.Builder
	writeAccess(&b, m)
	want := `GatewayReady: False (ListenerInUse) ssh: listener "ssh" of Gateway "edge" is already used by a route in another namespace`
	if strings.TrimSpace(b.String()) != want {
		t.Fatalf("got %q", b.String())
	}
}

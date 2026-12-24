// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kube

import (
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func tapMachine(name, ip string, edit ...func(*model.Machine)) model.Machine {
	m := model.Machine{
		Metadata: model.ObjectMeta{Name: name, Namespace: "prod", Labels: map[string]string{"app": "web"}},
		Spec:     model.MachineSpec{Network: model.NetworkSpec{Mode: "tap"}},
		Status:   model.MachineStatus{Phase: "Running", GuestIP: ip, NodeName: "n1"},
	}
	for _, f := range edit {
		f(&m)
	}
	return m
}

func machineSvc(selector string) Service {
	return Service{
		Metadata: ObjectMeta{Name: "web", Namespace: "prod", UID: "u",
			Labels:      map[string]string{LabelMachineService: "true"},
			Annotations: map[string]string{AnnotationMachineSelector: selector}},
		Spec: ServiceSpec{Ports: []ServicePort{{Name: "tcp-80", Protocol: "TCP", Port: 80, TargetPort: &IntOrString{Int: 8080}}}},
	}
}

func TestDesiredMachineSlice(t *testing.T) {
	machines := []model.Machine{
		tapMachine("b", "10.0.0.2", func(m *model.Machine) {
			m.Status.Conditions = []model.Condition{{Type: "Ready", Status: "False"}}
		}),
		tapMachine("a", "10.0.0.1"),
		tapMachine("duplicate", "10.0.0.1"),
		tapMachine("other-ns", "10.0.0.3", func(m *model.Machine) { m.Metadata.Namespace = "dev" }),
		tapMachine("other-label", "10.0.0.4", func(m *model.Machine) { m.Metadata.Labels = map[string]string{"app": "db"} }),
		tapMachine("stopped", "10.0.0.5", func(m *model.Machine) { m.Status.Phase = "Stopped" }),
		tapMachine("user-mode", "10.0.2.15", func(m *model.Machine) { m.Spec.Network.Mode = "" }),
		tapMachine("vnet", "10.50.0.4", func(m *model.Machine) { m.Spec.Network.VirtualNetwork = &model.MachineVirtualNetwork{Name: "app"} }),
		tapMachine("link-local", "169.254.1.2"),
		tapMachine("node-ip", "192.0.2.10"),
		tapMachine("v6", "2001:db8::1"),
		tapMachine("no-ip", ""),
	}
	s, err := DesiredMachineSlice(machineSvc("app=web"), machines, map[string]bool{"192.0.2.10": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Endpoints) != 2 || s.Endpoints[0].Addresses[0] != "10.0.0.1" || s.Endpoints[1].Addresses[0] != "10.0.0.2" {
		t.Fatalf("endpoints %+v", s.Endpoints)
	}
	if !*s.Endpoints[0].Conditions.Ready || *s.Endpoints[1].Conditions.Ready {
		t.Fatalf("readiness %+v", s.Endpoints)
	}
	if *s.Ports[0].Port != 8080 || s.Metadata.Name != "web-kairon" || s.Metadata.Labels[LabelServiceName] != "web" || s.AddressType != "IPv4" {
		t.Fatalf("slice %+v", s)
	}
}

func TestDesiredMachineSliceRefusesToSelectEverythingOrPods(t *testing.T) {
	machines := []model.Machine{tapMachine("a", "10.0.0.1")}
	withPods := machineSvc("app=web")
	withPods.Spec.Selector = map[string]string{"app": "web"}
	for name, svc := range map[string]Service{
		"empty": machineSvc(""), "no value": machineSvc("app"), "expression": machineSvc("app!=db"), "pod selector": withPods,
	} {
		s, err := DesiredMachineSlice(svc, machines, nil)
		if err == nil || len(s.Endpoints) != 0 {
			t.Errorf("%s: err %v, endpoints %+v", name, err, s.Endpoints)
		}
	}
}

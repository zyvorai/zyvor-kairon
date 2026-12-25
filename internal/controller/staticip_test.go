// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/admission"
	"github.com/zyvorai/kairon/internal/model"
)

func staticMachine(name, addr string) model.Machine {
	return model.Machine{
		Metadata: model.ObjectMeta{Name: name, Namespace: "prod"},
		Spec: model.MachineSpec{
			Image:     model.ImageSpec{Path: "/i.qcow2"},
			Resources: model.ResourceSpec{CPU: "1", Memory: "1Gi"},
			Network:   model.NetworkSpec{Mode: "tap", Bridge: "br0", StaticIP: &model.StaticIP{Address: addr}},
		},
	}
}

func TestWebhookStaticIP(t *testing.T) {
	existing := staticMachine("db", "10.0.0.5/24")
	other := staticMachine("web", "10.0.0.6/24")
	c := newWebhookTestController(t, "prod", nil, []model.Machine{existing, other}, nil, nil)

	create := func(m model.Machine) admission.Decision {
		return c.validateMachine(admissionReq(t, "machines", "prod", admission.OperationCreate, m))
	}
	if d := create(staticMachine("new", "10.0.0.7/24")); !d.Allowed {
		t.Fatalf("free address denied: %s", d.Reason)
	}
	if d := create(staticMachine("new", "10.0.0.5/24")); d.Allowed || !strings.Contains(d.Reason, "prod/db") {
		t.Fatalf("duplicate allowed: %+v", d)
	}
	if d := create(staticMachine("new", "10.0.0.0/24")); d.Allowed {
		t.Fatal("network address allowed")
	}

	update := func(old, updated model.Machine) admission.Decision {
		return c.validateMachine(admissionReqWithOld(t, "machines", "prod", admission.OperationUpdate, updated, old))
	}
	if d := update(other, staticMachine("web", "10.0.0.5/24")); d.Allowed {
		t.Fatal("update to a taken address allowed")
	}
	// An existing duplicate still takes updates that leave the network alone.
	dup := staticMachine("web", "10.0.0.5/24")
	labelled := dup
	labelled.Metadata.Labels = map[string]string{"a": "b"}
	if d := update(dup, labelled); !d.Allowed {
		t.Fatalf("unrelated update denied: %s", d.Reason)
	}
	running := other
	running.Status.RuntimeID = "vm-1"
	changed := staticMachine("web", "10.0.0.9/24")
	changed.Status = running.Status
	d := update(running, changed)
	if !d.Allowed || len(d.Warnings) == 0 || !strings.Contains(strings.Join(d.Warnings, " "), "staticIP") {
		t.Fatalf("want a create-only warning: %+v", d)
	}
}

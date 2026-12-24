// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

func TestMachineServiceAndBackends(t *testing.T) {
	if _, err := machineService("prod", exposeOptions{Selector: "app=web", Type: "ClusterIP", Protocol: "tcp", Port: 80}); err == nil {
		t.Fatal("want --name error")
	}
	svc, err := machineService("prod", exposeOptions{Name: "web", Selector: "app=web", Type: "ClusterIP", Protocol: "tcp", Port: 80})
	if err != nil {
		t.Fatal(err)
	}
	if len(svc.Metadata.OwnerReferences) != 0 || len(svc.Spec.Selector) != 0 ||
		svc.Metadata.Labels[kube.LabelExposeMachine] != "" || svc.Metadata.Labels[kube.LabelMachineService] != "true" {
		t.Fatalf("service %+v", svc)
	}
	var b strings.Builder
	n := writeMachineBackends(&b, svc, []model.Machine{{
		Metadata: model.ObjectMeta{Name: "web-1", Namespace: "prod", Labels: map[string]string{"app": "web"}},
		Status:   model.MachineStatus{Phase: "Running", GuestIP: "10.0.2.15"},
	}}, nil)
	if n != 0 || !strings.Contains(b.String(), "user-mode networking") {
		t.Fatalf("n=%d out=%q", n, b.String())
	}
}

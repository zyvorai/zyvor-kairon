// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func TestCloneRunningNeedsForkableBackend(t *testing.T) {
	src := model.Machine{
		Metadata: model.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:     model.MachineSpec{NodeName: "n1"},
		Status:   model.MachineStatus{Phase: "Running", Backend: "qemu"},
	}
	if _, err := cloneMachine(src, "copy", nil, nil); err == nil || !strings.Contains(err.Error(), "halt it first") {
		t.Fatalf("running qemu source: err = %v", err)
	}
	for _, backend := range []string{"flux-vm", ""} {
		src.Status.Backend = backend
		if _, err := cloneMachine(src, "copy", nil, nil); err != nil {
			t.Fatalf("backend %q: %v", backend, err)
		}
	}
	src.Status = model.MachineStatus{Phase: "Halted", Backend: "qemu"}
	if _, err := cloneMachine(src, "copy", nil, nil); err != nil {
		t.Fatalf("halted qemu source: %v", err)
	}
}

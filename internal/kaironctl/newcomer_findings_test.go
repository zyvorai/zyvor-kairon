// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func machineNamed(name, phase, message string, annotations map[string]string) model.Machine {
	m := model.Machine{}
	m.Metadata.Name = name
	m.Metadata.Annotations = annotations
	m.Status.Phase = phase
	m.Status.Message = message
	return m
}

func TestIsFreezeRequested(t *testing.T) {
	if isFreezeRequested(machineNamed("a", "Running", "", nil)) {
		t.Fatal("a machine with no freeze annotation is not frozen")
	}
	if !isFreezeRequested(machineNamed("a", "Running", "", map[string]string{model.AnnotationFsFreezeUntil: "2026-12-12T00:00:00Z"})) {
		t.Fatal("a pending freeze must be thawable")
	}
	if !isFreezeRequested(machineNamed("a", "Running", "", map[string]string{model.AnnotationFsFrozen: "true"})) {
		t.Fatal("a confirmed freeze must be thawable")
	}
}

func TestSnapshotRefusal(t *testing.T) {
	withVolume := func(m model.Machine) model.Machine {
		m.Spec.Volumes = []model.MachineVolume{{Name: "boot", ClaimName: "c"}}
		return m
	}
	if got := snapshotRefusal(withVolume(machineNamed("a", "Running", "", nil))); got != "" {
		t.Fatalf("a running machine can be snapshotted, got %q", got)
	}
	got := snapshotRefusal(withVolume(machineNamed("nc-fv", "Error", "backend flux-vm needs a guest kernel", nil)))
	if !strings.Contains(got, "machine/nc-fv") || !strings.Contains(got, "guest kernel") {
		t.Fatalf("the refusal should name the machine and why it errored, got %q", got)
	}
}

func TestMachineErrorReasons(t *testing.T) {
	items := []model.Machine{
		machineNamed("ok", "Running", "", nil),
		machineNamed("bad", "Error", "backend firecracker needs a guest kernel\nset firecracker_kernel", nil),
		machineNamed("silent", "Error", "", nil),
	}
	got := machineErrorReasons(items)
	if len(got) != 1 || got[0] != "machine/bad: Error: backend firecracker needs a guest kernel set firecracker_kernel" {
		t.Fatalf("got %q, want one single-line reason for the machine in Error that has a message", got)
	}
}

func TestCheckUIAccess(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	var unset doctorReport
	checkUIAccess(&unset, env(nil))
	if unset.Warn != 1 || unset.Fail != 0 {
		t.Fatalf("an unset KAIRON_UI_URL is a warning, not a failure: %+v", unset)
	}
	c := unset.Checks[0]
	if !strings.Contains(c.Detail, "KAIRON_UI_URL") || !strings.Contains(c.Hint, "port-forward") || !strings.Contains(c.Hint, "KAIRON_UI_TOKEN") {
		t.Fatalf("the check should name the variable and say how to set it: %+v", c)
	}

	var set doctorReport
	checkUIAccess(&set, env(map[string]string{"KAIRON_UI_URL": " https://127.0.0.1:18082 "}))
	if set.OK != 1 || set.Warn != 0 || !strings.Contains(set.Checks[0].Detail, "https://127.0.0.1:18082") {
		t.Fatalf("a set KAIRON_UI_URL passes: %+v", set)
	}
	if !strings.Contains(set.Checks[0].Detail, "KAIRON_UI_TOKEN not set") {
		t.Fatalf("a missing token is mentioned but does not warn: %+v", set.Checks[0])
	}
}

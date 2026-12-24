// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func machineIn(phase string) model.Machine {
	return model.Machine{Metadata: model.ObjectMeta{Name: "nc-k"}, Status: model.MachineStatus{Phase: phase}}
}

func TestPortForwardPreflightNeedsUIURL(t *testing.T) {
	t.Setenv("KAIRON_UI_URL", "")
	err := portForwardUIPreflight()
	if err == nil || !strings.Contains(err.Error(), "KAIRON_UI_URL is not set") || !strings.Contains(err.Error(), "docs/CLI.md") {
		t.Fatalf("err = %v", err)
	}
	t.Setenv("KAIRON_UI_URL", "https://127.0.0.1:18082")
	if err := portForwardUIPreflight(); err != nil {
		t.Fatal(err)
	}
}

func TestPortForwardNotReady(t *testing.T) {
	if why := portForwardNotReady(machineIn("Running")); why != "" {
		t.Fatalf("Running refused: %s", why)
	}
	for _, p := range []string{"Stopped", "Pending", "Error", ""} {
		if why := portForwardNotReady(machineIn(p)); !strings.Contains(why, "needs Running") {
			t.Errorf("phase %q: %q", p, why)
		}
	}
}

func TestExposeRefusalNamesTheOverride(t *testing.T) {
	m := model.Machine{Metadata: model.ObjectMeta{Name: "nc-k"}}
	err := exposeRefusal(exposeWarning(m))
	if err == nil || !strings.Contains(err.Error(), "--force") || !strings.Contains(err.Error(), "cannot reach the guest") {
		t.Fatalf("err = %v", err)
	}
	if f := newExposeCmd(&Options{}).Flags().Lookup("force"); f == nil {
		t.Fatal("expose has no --force")
	}
}

func TestEventsFollowsTheGlobalNamespace(t *testing.T) {
	cmd := newEventsCmd(&Options{Namespace: "default"})
	if cmd.Flags().Lookup("namespace") != nil {
		t.Fatal("events must use the global -n, not its own default")
	}
	if strings.Contains(cmd.Short+cmd.Long, "default namespace kairon-system") {
		t.Fatal("help still claims kairon-system is the default")
	}
}

func TestSnapshotRefusesMachineWithoutVolumes(t *testing.T) {
	m := machineIn("Running")
	if why := snapshotRefusal(m); !strings.Contains(why, "no PVC-backed spec.volumes") {
		t.Fatalf("got %q", why)
	}
	m.Spec.Volumes = []model.MachineVolume{{Name: "boot", ClaimName: "c"}}
	if why := snapshotRefusal(m); why != "" {
		t.Fatalf("got %q", why)
	}
}

func TestBackupWarningForStoppedMachine(t *testing.T) {
	m := machineIn("Stopped")
	m.Spec.PowerState = "Stopped"
	m.Spec.Image.OnStop = model.DiskOnStopDiscard
	if w := backupWarning(m); !strings.Contains(w, "Halted") {
		t.Fatalf("got %q", w)
	}
	m.Spec.Image.OnStop = ""
	if w := backupWarning(m); w != "" {
		t.Fatalf("a kept disk can be backed up, got %q", w)
	}
	m.Spec.PowerState = "Running"
	if w := backupWarning(m); w != "" {
		t.Fatalf("got %q", w)
	}
}

func TestUIURLHintSaysWhereToFindURLAndToken(t *testing.T) {
	for _, want := range []string{"port-forward svc/kairon-ui", "KAIRON_UI_TOKEN", "docs/CLI.md"} {
		if !strings.Contains(uiURLHint, want) {
			t.Errorf("uiURLHint lacks %q", want)
		}
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/selftest"
)

// `kaironctl snapshot` prints "machinesnapshot/x created" and `backup create` prints "machinebackup/x created".
// Every verb has to take back the name the CLI itself printed.
func TestNormalizeKindAcceptsTheNamesTheCLIPrints(t *testing.T) {
	for in, want := range map[string]string{
		"machinesnapshot":        "snapshot",
		"MachineSnapshot":        "snapshot",
		"machinebackup":          "backup",
		"machinebackuprestore":   "backuprestore",
		"machinemigration":       "migration",
		"machinesnapshotrestore": "restore",
		"machine":                "machine",
		"machineset":             "machineset",
		"snapshots":              "snapshots", // other spellings pass through to each verb's own switch
		"vm":                     "vm",
	} {
		if got := normalizeKind(in); got != want {
			t.Errorf("normalizeKind(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUsageLinesNameTheirArguments(t *testing.T) {
	root := NewRootCmd(&Options{})
	for verb, want := range map[string]string{
		"get": "[RESOURCE]", "describe": "NAME", "delete": "NAME", "snapshot": "MACHINE",
		"backup": "create|list|restore|delete", "disk": "attach|detach|list", "nic": "add|remove|list",
		"scale": "--replicas", "edit": "RESOURCE",
	} {
		c, _, err := root.Find([]string{verb})
		if err != nil || c == nil {
			t.Fatalf("%s: %v", verb, err)
		}
		if !strings.Contains(c.Use, want) {
			t.Errorf("%s: Use %q does not show %q", verb, c.Use, want)
		}
		if strings.Fields(c.Use)[0] != verb {
			t.Errorf("%s: Use %q must still start with the verb", verb, c.Use)
		}
	}
}

func TestSSHAndSCPNeedTheDashboardBeforeStartingTheTool(t *testing.T) {
	t.Setenv("KAIRON_UI_URL", "")
	for _, tool := range []string{"ssh", "scp"} {
		err := requireUIForTunnel(tool)
		if err == nil || !strings.Contains(err.Error(), "KAIRON_UI_URL") || !strings.Contains(err.Error(), "kaironctl "+tool) {
			t.Errorf("%s: want a KAIRON_UI_URL error naming the command, got %v", tool, err)
		}
	}
	t.Setenv("KAIRON_UI_URL", "https://127.0.0.1:18082")
	if err := requireUIForTunnel("ssh"); err != nil {
		t.Errorf("with the URL set: %v", err)
	}
}

func TestSelftestVerdictSaysWhenScenariosWereSkipped(t *testing.T) {
	var buf bytes.Buffer
	tr := &termReporter{w: &buf, start: time.Now(), now: time.Now}
	tr.Summary([]selftest.Result{{ID: "boot", Status: selftest.Pass}, {ID: "network", Status: selftest.Skip, Reason: "no route"}}, false)
	out := buf.String()
	if !strings.Contains(out, "KAIRON IS WORKING") || !strings.Contains(out, "1 scenario(s) were skipped") || !strings.Contains(out, "--strict") {
		t.Errorf("verdict should say what was skipped:\n%s", out)
	}
	var clean bytes.Buffer
	(&termReporter{w: &clean, start: time.Now(), now: time.Now}).Summary([]selftest.Result{{ID: "boot", Status: selftest.Pass}}, false)
	if strings.Contains(clean.String(), "skipped,") || strings.Contains(clean.String(), "were skipped") {
		t.Errorf("an all-pass run must not mention skips:\n%s", clean.String())
	}
}

func TestFluxvmAndFirecrackerRejectTheDefaultNetworkUpFront(t *testing.T) {
	for _, b := range []string{"flux-vm", "firecracker"} {
		err := validateBackendNetwork(b, "user")
		if err == nil || !strings.Contains(err.Error(), "--network tap") || !strings.Contains(err.Error(), b) {
			t.Errorf("%s with user networking: want an error naming --network tap, got %v", b, err)
		}
		if err := validateBackendNetwork(b, "tap"); err != nil {
			t.Errorf("%s with tap must be accepted: %v", b, err)
		}
	}
	for _, b := range []string{"qemu", "cloud-hypervisor", "auto", ""} {
		if err := validateBackendNetwork(b, "user"); err != nil {
			t.Errorf("%q with user networking must stay valid: %v", b, err)
		}
	}
}

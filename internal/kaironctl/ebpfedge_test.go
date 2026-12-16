// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestNetworkIdentityCommand(t *testing.T) {
	opts := &Options{Name: "kaironctl", Namespace: "demo", Color: "never"}
	root := NewRootCmd(opts)
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetErr(buf)
	root.SetArgs([]string{"network", "identity", "web"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buf.String()) == "" {
		t.Fatalf("identity output = %q", buf.String())
	}
}

func TestNetworkCaptureRejectsLongWindow(t *testing.T) {
	opts := &Options{Name: "kaironctl", Namespace: "demo", Color: "never"}
	root := NewRootCmd(opts)
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"network", "capture", "web", "--seconds", "31"})
	if err := root.Execute(); err == nil {
		t.Fatal("expected capture over 30s to fail")
	}
}

func TestNetworkCaptureFileFlagAndDeprecatedOutput(t *testing.T) {
	t.Setenv("KAIRON_UI_URL", "")
	cmd := newNetworkCaptureCmd(&Options{})
	if cmd.Flags().Lookup("file") == nil {
		t.Fatal("--file missing")
	}
	if f := cmd.Flags().Lookup("output"); f == nil || !f.Hidden || f.Shorthand != "o" {
		t.Fatalf("--output must stay as a hidden -o alias: %+v", f)
	}
	for _, flagName := range []string{"--file", "--output", "-o"} {
		out, err := runRoot(t, "network", "capture", "web", flagName, filepath.Join(t.TempDir(), "x.pcap"))
		if err == nil || !strings.Contains(err.Error(), "--file needs KAIRON_UI_URL") {
			t.Fatalf("%s: want the --file needs KAIRON_UI_URL error, got %v", flagName, err)
		}
		if dep := strings.Contains(out, "deprecated"); dep != (flagName != "--file") {
			t.Fatalf("%s: deprecation warning = %v, output %q", flagName, dep, out)
		}
	}
	out, err := runRoot(t, "network", "capture", "--help")
	if err != nil || !strings.Contains(out, "--file") || strings.Contains(out, "--output") {
		t.Fatalf("help should show --file only: %v\n%s", err, out)
	}
}

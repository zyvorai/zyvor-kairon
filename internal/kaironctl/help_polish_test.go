// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/fleet"
)

func helpOf(t *testing.T, args ...string) string {
	t.Helper()
	root := NewRootCmd(nil)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return out.String()
}

func TestCreateHelpUsesDoubleDashAndDocumentsImageForms(t *testing.T) {
	h := helpOf(t, "create", "--help")
	for _, want := range []string{"\n  --cpu string", "\n  --dry-run", "catalog:NAME", "image:NAME", "create NAME --image IMAGE [flags] | create KIND NAME [flags]", "machineset"} {
		if !strings.Contains(h, want) {
			t.Errorf("create --help lacks %q", want)
		}
	}
	if strings.Contains(h, "\n  -cpu ") || strings.Contains(h, "\n  -image ") {
		t.Errorf("create --help still prints single-dash flags")
	}
}

func TestLegacyHelpListsFlagsKindsAndDeleteWarning(t *testing.T) {
	for verb, wants := range map[string][]string{
		"get":      {"--selector", "-o, --output", "securitygroup"},
		"describe": {"--output", "the same as get"},
		"edit":     {"--priority", "securitygroup", "--paused"},
		"delete":   {"asks for confirmation", "--yes", "--dry-run"},
		"snapshot": {"--class", "--volume"},
		"migrate":  {"--target-node", "--strategy"},
		"backup":   {"chain"},
	} {
		h := helpOf(t, verb, "--help")
		for _, w := range wants {
			if !strings.Contains(h, w) {
				t.Errorf("%s --help lacks %q", verb, w)
			}
		}
	}
}

func TestFleetHelpListsKinds(t *testing.T) {
	for _, sub := range []string{"get", "create", "delete", "resources"} {
		h := helpOf(t, "fleet", sub, "--help")
		for _, r := range fleet.SortedResources() {
			if !strings.Contains(h, r) {
				t.Errorf("fleet %s --help lacks %q", sub, r)
			}
		}
	}
}

func TestEveryTopLevelCommandIsGrouped(t *testing.T) {
	root := NewRootCmd(nil)
	groups := map[string]bool{}
	for _, g := range root.Groups() {
		groups[g.ID] = true
	}
	for _, c := range root.Commands() {
		if !groups[c.GroupID] {
			t.Errorf("command %q has group %q, which is not defined", c.Name(), c.GroupID)
		}
	}
	for g, names := range commandGroups {
		for _, n := range names {
			if c, _, err := root.Find([]string{n}); err != nil || c.Name() != n {
				t.Errorf("group %s lists %q, which is not a command", g, n)
			}
		}
	}
	h := helpOf(t, "--help")
	for _, want := range []string{"Everyday commands:", "Machine operations:", "Storage, backup and images:", "Fleet, DR and node administration:", "Install, upgrade and tooling:"} {
		if !strings.Contains(h, want) {
			t.Errorf("root help lacks group %q", want)
		}
	}
}

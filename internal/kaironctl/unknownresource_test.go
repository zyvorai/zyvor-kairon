// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"io"
	"strings"
	"testing"
)

func TestUnknownResourceSuggests(t *testing.T) {
	cases := map[string]string{
		"machin":     `did you mean "machine"`,
		"snapshtos":  `did you mean "snapshot"`,
		"machinsets": `did you mean "machineset"`,
	}
	for in, want := range cases {
		got := unknownResource(in).Error()
		if !strings.Contains(got, want) || !strings.Contains(got, "kaironctl explain") {
			t.Errorf("unknownResource(%q) = %q, want it to contain %q and the explain hint", in, got, want)
		}
	}
	if got := unknownResource("zzzzzzzz").Error(); strings.Contains(got, "did you mean") {
		t.Errorf("no suggestion expected for gibberish, got %q", got)
	}
}

// Every kind in the suggestion list must be one `get` accepts, and delete's
// list must be one delete accepts: a suggestion that then fails is worse than none.
func TestSuggestedKindsAreAccepted(t *testing.T) {
	for _, k := range knownKinds {
		if _, _, ok := resourcePlural(k); !ok {
			t.Errorf("knownKinds has %q, which get does not accept", k)
		}
		if _, err := canonicalKind(k); (err == nil) == readOnlyKinds[k] {
			t.Errorf("readOnlyKinds[%q] = %v, but delete returned %v", k, readOnlyKinds[k], err)
		}
	}
}

func TestUnknownResourcePerVerb(t *testing.T) {
	got := undeletableResource("nod").Error()
	if strings.Contains(got, `did you mean "node"`) {
		t.Errorf("delete must not suggest a kind it cannot delete: %q", got)
	}
	for kind, want := range map[string]string{
		"node":            "`kaironctl get node` but not deleted",
		"nodes":           "`kaironctl get node` but not deleted",
		"machinesnapshot": `did you mean "snapshot"`,
	} {
		if got = undeletableResource(kind).Error(); !strings.Contains(got, want) {
			t.Errorf("undeletableResource(%q) = %q, want %q", kind, got, want)
		}
	}
	for kind, want := range map[string]string{
		"machinesnapshot": `did you mean "snapshot"`,
		"protectionplan":  "read it with `kaironctl get protectionplan`",
	} {
		if got = unknownResource(kind).Error(); !strings.Contains(got, want) {
			t.Errorf("unknownResource(%q) = %q, want %q", kind, got, want)
		}
	}
}

// -o json|yaml|name and named gets take other code paths than the table view.
func TestUnknownResourceSuggestsOnStructuredPaths(t *testing.T) {
	ctx := context.Background()
	_, named := getNamed(ctx, nil, "machin", "default", []string{"x"})
	for name, err := range map[string]error{
		"get -o":      getStructured(ctx, nil, io.Discard, "machin", "default", nil, "json"),
		"get NAME":    named,
		"describe -o": describeStructured(ctx, nil, io.Discard, "machin", "default", "x", "json"),
	} {
		if err == nil || !strings.Contains(err.Error(), `did you mean "machine"`) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

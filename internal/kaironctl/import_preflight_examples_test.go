// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"os"
	"path/filepath"
	"testing"

	"sigs.k8s.io/yaml"
)

// The shipped guestkit rule and waiver examples must use only the fields
// guestkit's strict (deny_unknown_fields) parsers accept, and valid kinds and
// severities. Mirrors guestkit src/offline/rules.rs and waivers.rs.
func TestShippedGuestkitAuditExamples(t *testing.T) {
	type rule struct {
		ID, Title, Severity, Confidence, Category, Kind, Path, Pattern string
		MaxMode                                                        string `json:"max_mode"`
		MissingOK                                                      bool   `json:"missing_ok"`
		Description, Remediation                                       string
	}
	type waiver struct {
		ID, Path, Subject, Reason, Owner, Expires string
	}
	read := func(name string, into any) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "guestkit", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.UnmarshalStrict(b, into); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	var rules struct{ Rules []rule }
	read("telecom-audit-rules.yaml", &rules)
	if len(rules.Rules) == 0 {
		t.Fatal("no rules")
	}
	kinds := map[string]bool{"file-present": true, "file-missing": true, "line-matches": true, "line-missing": true, "max-mode": true}
	sevs := map[string]bool{"info": true, "low": true, "medium": true, "high": true, "critical": true}
	seen := map[string]bool{}
	for _, r := range rules.Rules {
		if r.ID == "" || r.Title == "" || seen[r.ID] || !kinds[r.Kind] || !sevs[r.Severity] || r.Path == "" || r.Path[0] != '/' {
			t.Fatalf("bad rule %+v", r)
		}
		seen[r.ID] = true
		if (r.Kind == "line-matches" || r.Kind == "line-missing") && r.Pattern == "" {
			t.Fatalf("rule %s needs a pattern", r.ID)
		}
	}
	var waivers struct{ Waivers []waiver }
	read("telecom-audit-waivers.yaml", &waivers)
	if len(waivers.Waivers) == 0 {
		t.Fatal("no waivers")
	}
	for _, w := range waivers.Waivers {
		if w.ID == "" || w.Reason == "" {
			t.Fatalf("bad waiver %+v", w)
		}
	}
}

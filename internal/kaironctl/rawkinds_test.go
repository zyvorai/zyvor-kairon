// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
)

// rawKindCRDs are the CRDs the audit found installed with no get case.
var rawKindCRDs = []string{
	"machineactionapprovals", "machineautoscalers", "machinebackupgroups", "machinebalancepolicies",
	"machinehaprofiles", "machineimages", "machineimportplans", "machinenetworkclaims",
	"machinerecoveryplans", "machinetemplateclaims", "machinetemplateversions", "machineusageledgers",
	"machinevirtualnetworks", "nodefencerequests", "workloadcontainments",
}

type rawServer struct {
	mu       sync.Mutex
	requests []string // "METHOD path?query"
}

func (s *rawServer) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// newRawKindServer answers every raw kind: the list of two objects at the
// collection path and one object at its path. It records each request.
func newRawKindServer(t *testing.T) (*kube.Client, *rawServer) {
	t.Helper()
	rec := &rawServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.requests = append(rec.requests, r.Method+" "+r.URL.RequestURI())
		rec.mu.Unlock()
		for _, k := range rawKinds {
			coll := rawKindPath(k, "default")
			a := (`{"metadata":{"name":"alpha","labels":{"team":"x"},"creationTimestamp":"2026-01-01T00:00:00Z"},"spec":{"kind":"qcow2","os":"ubuntu","target":{"name":"web-1"},"profile":"strict"},"status":{"phase":"Ready","message":"all good","state":"Active"}}`)
			b := `{"metadata":{"name":"beta","labels":{"team":"y"}},"spec":{},"status":{}}`
			switch {
			case r.URL.Path == coll && r.Method == http.MethodGet:
				_, _ = w.Write([]byte(`{"items":[` + b + `,` + a + `]}`))
				return
			case r.URL.Path == coll+"/alpha" && r.Method == http.MethodGet:
				_, _ = w.Write([]byte(a))
				return
			case strings.HasPrefix(r.URL.Path, coll+"/") && r.Method == http.MethodDelete:
				_, _ = w.Write([]byte(`{}`))
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("KAIRON_KUBE_URL", srv.URL)
	kc, err := kube.FromEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	return kc, rec
}

func TestRawKindsCoverEveryInstalledCRD(t *testing.T) {
	for _, plural := range rawKindCRDs {
		k, ok := rawKindByPlural(plural)
		if !ok {
			t.Errorf("no registry entry for CRD %s", plural)
			continue
		}
		if got, _, ok := resourcePlural(plural); !ok || got != plural {
			t.Errorf("resourcePlural(%q) = %q, %v", plural, got, ok)
		}
		found := false
		for _, n := range knownKinds {
			found = found || n == k.name
		}
		if !found {
			t.Errorf("knownKinds lacks %q", k.name)
		}
	}
	if len(rawKinds) != len(rawKindCRDs) {
		t.Errorf("registry has %d kinds, CRD list has %d", len(rawKinds), len(rawKindCRDs))
	}
}

// Every spelling must resolve to its own kind, not to an older kind with the same word.
func TestRawKindAliasesResolveToThemselves(t *testing.T) {
	seen := map[string]string{}
	for _, k := range rawKinds {
		for _, s := range append([]string{k.name, k.plural}, k.aliases...) {
			if prev, dup := seen[s]; dup && prev != k.name {
				t.Errorf("spelling %q is claimed by %s and %s", s, prev, k.name)
			}
			seen[s] = k.name
			if plural, _, ok := resourcePlural(s); !ok || plural != k.plural {
				t.Errorf("resourcePlural(%q) = %q, want %q", s, plural, k.plural)
			}
			if got := normalizeKind(s); got != k.name && strings.HasPrefix(s, "machine") {
				if plural, _, _ := resourcePlural(got); plural != k.plural {
					t.Errorf("normalizeKind(%q) = %q, a different kind", s, got)
				}
			}
		}
	}
}

func TestGetRawKinds(t *testing.T) {
	kc, rec := newRawKindServer(t)
	for _, k := range rawKinds {
		t.Run(k.name, func(t *testing.T) {
			out := captureStdout(t, func() { cmdGet(context.Background(), kc, []string{k.plural}) })
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if len(lines) != 3 {
				t.Fatalf("get %s = %q, want header and two rows", k.plural, out)
			}
			for _, c := range append([]string{"NAME"}, headers(k)...) {
				if !strings.Contains(lines[0], c) {
					t.Errorf("header %q lacks %s", lines[0], c)
				}
			}
			if !strings.HasPrefix(lines[1], "alpha") || !strings.HasPrefix(lines[2], "beta") {
				t.Errorf("rows not sorted by name: %q", out)
			}
			if k.plural == "machineimages" && !strings.Contains(lines[1], "ubuntu") {
				t.Errorf("image row lacks OS: %q", lines[1])
			}
			if k.plural == "workloadcontainments" && (!strings.Contains(lines[1], "web-1") || !strings.Contains(lines[1], "Active")) {
				t.Errorf("containment row lacks target and state: %q", lines[1])
			}
			if k.group == fleetGroup && (!strings.Contains(lines[1], "Ready") || !strings.Contains(lines[1], "all good")) {
				t.Errorf("fleet row lacks phase and message: %q", lines[1])
			}

			// A short alias prints the same table.
			if alias := k.aliases[len(k.aliases)-1]; alias != k.plural {
				if again := captureStdout(t, func() { cmdGet(context.Background(), kc, []string{alias}) }); again != out {
					t.Errorf("get %s differs from get %s", alias, k.plural)
				}
			}

			// A name narrows the table to that object and is fetched, so a missing one is an error.
			one := captureStdout(t, func() { cmdGet(context.Background(), kc, []string{k.name, "alpha"}) })
			if strings.Contains(one, "beta") || !strings.Contains(one, "alpha") {
				t.Errorf("get %s alpha = %q", k.name, one)
			}
			if _, err := getNamed(context.Background(), kc, k.name, "default", []string{"missing"}); err == nil {
				t.Errorf("get %s missing: want an error", k.name)
			}

			name := captureStdout(t, func() { cmdGet(context.Background(), kc, []string{k.plural, "-o", "name"}) })
			if want := k.plural + "." + k.group + "/alpha\n"; !strings.Contains(name, want) {
				t.Errorf("-o name = %q, want %q", name, want)
			}
		})
	}
	// Cluster-scoped kinds ignore the namespace; namespaced ones put it in the path.
	if got := listPath("machineimages", false, "other"); got != "/apis/kairon.zyvor.dev/v1/machineimages" {
		t.Errorf("machineimages path = %q", got)
	}
	if got := listPath("workloadcontainments", false, "ns1"); got != "/apis/packetwolf.zyvor.dev/v1alpha1/namespaces/ns1/workloadcontainments" {
		t.Errorf("workloadcontainments path = %q", got)
	}
	if got := listPath("machineautoscalers", false, "ns1"); got != "/apis/fleet.kairon.zyvor.dev/v1alpha1/namespaces/ns1/machineautoscalers" {
		t.Errorf("machineautoscalers path = %q", got)
	}
	// --selector goes to the API server.
	captureStdout(t, func() { cmdGet(context.Background(), kc, []string{"autoscaler", "--selector", "team=x"}) })
	var queried bool
	for _, r := range rec.seen() {
		queried = queried || strings.Contains(r, "labelSelector=team%3Dx")
	}
	if !queried {
		t.Errorf("selector not sent: %v", rec.seen())
	}
}

func headers(k rawKind) []string {
	out := make([]string, 0, len(k.cols))
	for _, c := range k.cols {
		out = append(out, c.head)
	}
	return out
}

func TestDescribeRawKinds(t *testing.T) {
	kc, _ := newRawKindServer(t)
	for _, k := range rawKinds {
		t.Run(k.name, func(t *testing.T) {
			out := captureStdout(t, func() { cmdDescribe(context.Background(), kc, []string{k.name, "alpha"}) })
			if !strings.Contains(out, `"name": "alpha"`) || !strings.Contains(out, `"labels"`) {
				t.Errorf("describe %s alpha = %q, want the stored object as JSON", k.name, out)
			}
			yaml := captureStdout(t, func() { cmdDescribe(context.Background(), kc, []string{k.plural, "alpha", "-o", "yaml"}) })
			if !strings.Contains(yaml, "name: alpha") {
				t.Errorf("describe -o yaml = %q", yaml)
			}
		})
	}
}

// The "did you mean" and kind list must know every raw kind, for each verb.
func TestUnknownResourceListsRawKinds(t *testing.T) {
	for _, k := range rawKinds {
		typo := k.name[:len(k.name)-1] + "z"
		if got := unknownResource(typo).Error(); !strings.Contains(got, fmt.Sprintf("did you mean %q", k.name)) {
			t.Errorf("unknownResource(%q) = %q, want a suggestion of %q", typo, got, k.name)
		}
		err := undeletableResource(typo).Error()
		if rawKindDeletable(k) != strings.Contains(err, fmt.Sprintf("did you mean %q", k.name)) {
			t.Errorf("undeletableResource(%q) = %q (deletable=%v)", typo, err, rawKindDeletable(k))
		}
	}
	if got := undeletableResource("workloadcontainments").Error(); !strings.Contains(got, "`kaironctl get workloadcontainment` but not deleted") {
		t.Errorf("delete workloadcontainments = %q", got)
	}
	// Sorted, so a tie in the suggestion resolves the same way every run.
	for i := 1; i < len(knownKinds); i++ {
		if knownKinds[i-1] >= knownKinds[i] {
			t.Errorf("knownKinds not sorted or has a duplicate at %q, %q", knownKinds[i-1], knownKinds[i])
		}
	}
}

func TestDeleteRawKindsOnlyPlainObjects(t *testing.T) {
	wantDeletable := map[string]bool{"autoscaler": true, "balancepolicy": true, "haprofile": true}
	for _, k := range rawKinds {
		canonical, err := canonicalKind(k.name)
		if wantDeletable[k.name] {
			if err != nil || canonical != k.name || k.deletes == "" {
				t.Errorf("delete %s: %q, %v", k.name, canonical, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "but not deleted") {
			t.Errorf("delete %s must be refused, got %q, %v", k.name, canonical, err)
		}
		if k.keeps == "" {
			t.Errorf("%s has no recorded reason for refusing delete", k.name)
		}
	}

	kc, rec := newRawKindServer(t)
	out := captureStdout(t, func() { cmdDelete(context.Background(), kc, []string{"autoscaler", "alpha"}) })
	if !strings.Contains(out, "autoscaler/alpha deleted") {
		t.Errorf("delete output = %q", out)
	}
	if got := rec.seen(); len(got) != 1 || got[0] != "DELETE /apis/fleet.kairon.zyvor.dev/v1alpha1/namespaces/default/machineautoscalers/alpha" {
		t.Errorf("requests = %v, want exactly one DELETE of the object", got)
	}
}

func TestDeleteRawKindDryRunDeletesNothing(t *testing.T) {
	kc, rec := newRawKindServer(t)
	out := captureStdout(t, func() {
		cmdDelete(context.Background(), kc, []string{"haprofiles", "--selector", "team=x", "--dry-run"})
	})
	if !strings.Contains(out, "haprofile/alpha (dry-run, not deleted)") || strings.Contains(out, "beta") {
		t.Errorf("dry-run = %q, want only the matching object", out)
	}
	for _, r := range rec.seen() {
		if strings.HasPrefix(r, "DELETE") {
			t.Errorf("dry-run sent %q", r)
		}
	}
	// Without --dry-run the same selector deletes the one match.
	out = captureStdout(t, func() {
		cmdDelete(context.Background(), kc, []string{"haprofile", "--selector", "team=x"})
	})
	if !strings.Contains(out, "haprofile/alpha deleted") {
		t.Errorf("bulk delete = %q", out)
	}
	var deletes []string
	for _, r := range rec.seen() {
		if strings.HasPrefix(r, "DELETE") {
			deletes = append(deletes, r)
		}
	}
	if len(deletes) != 1 || !strings.HasSuffix(deletes[0], "/machinehaprofiles/alpha") {
		t.Errorf("deletes = %v", deletes)
	}
}

func TestDeleteHelpSaysWhatItRemoves(t *testing.T) {
	help := legacyFlagHelp["delete"]
	for _, k := range rawKinds {
		if rawKindDeletable(k) {
			if !strings.Contains(help, k.name) || !strings.Contains(help, k.deletes) {
				t.Errorf("delete help does not say what %s removes", k.name)
			}
		} else if !strings.Contains(help, k.name) {
			t.Errorf("delete help does not list %s as read-only", k.name)
		}
	}
	if !strings.Contains(help, "--dry-run") || !strings.Contains(help, "--selector") {
		t.Errorf("delete help lost its flags: %q", help)
	}
}

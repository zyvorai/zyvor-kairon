// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// whyServer answers one Pending Machine placed on a node that is not Ready.
// Events are refused when forbidEvents is set.
func whyServer(t *testing.T, forbidEvents bool, nodeReads *int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/machines/web"):
			_, _ = w.Write([]byte(`{"metadata":{"name":"web","namespace":"team-a"},"spec":{"nodeName":"secret-node"},"status":{"phase":"Pending"}}`))
		case strings.Contains(r.URL.Path, "/nodes/"):
			*nodeReads++
			_, _ = w.Write([]byte(`{"metadata":{"name":"secret-node"},"status":{"conditions":[{"type":"Ready","status":"False","reason":"KubeletDown"}]}}`))
		case strings.HasSuffix(r.URL.Path, "/events") && forbidEvents:
			http.Error(w, `{"message":"user sa cannot list events on secret-node"}`, http.StatusForbidden)
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = w.Write([]byte(`{"items":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestWhyNodeDetailsAndFailedReads(t *testing.T) {
	for name, tc := range map[string]struct {
		scoped, admin, forbidEvents bool
		want, never                 []string
	}{
		"unscoped reads the node": {want: []string{"is not Ready", "KubeletDown"}},
		"scoped admin reads it":   {scoped: true, admin: true, want: []string{"KubeletDown"}},
		"scoped tenant does not":  {scoped: true, want: []string{"may not see nodes", `"known":false`}, never: []string{"KubeletDown"}},
		"events refused":          {forbidEvents: true, want: []string{"could not read events (not permitted)", `"healthy":false`}, never: []string{"cannot list events"}},
	} {
		t.Run(name, func(t *testing.T) {
			reads := 0
			kubeSrv := whyServer(t, tc.forbidEvents, &reads)
			h := (&Server{
				Kube: mustKubeClientAt(t, kubeSrv.URL), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
				Users:         []User{{Username: "u", PasswordHash: hashFor(t, "correct-horse"), IsAdmin: tc.admin, Namespaces: []string{"team-a"}}},
				SessionSecret: []byte("test-session-secret"), NamespaceScopingEnabled: tc.scoped,
			}).Handler()
			rr := doJSON(t, h, http.MethodGet, "/api/v1/agent/diagnose/team-a/machine/web?ai=false", loginToken(t, h, "u", "correct-horse"), nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("%d %s", rr.Code, rr.Body)
			}
			for _, s := range tc.want {
				if !strings.Contains(rr.Body.String(), s) {
					t.Errorf("missing %q in %s", s, rr.Body)
				}
			}
			for _, s := range tc.never {
				if strings.Contains(rr.Body.String(), s) {
					t.Errorf("leaked %q in %s", s, rr.Body)
				}
			}
			if tc.scoped && !tc.admin && reads != 0 {
				t.Errorf("node was read %d times", reads)
			}
		})
	}
}

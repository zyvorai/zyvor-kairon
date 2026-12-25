// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
)

func TestCheckCRDDriftNamesMissingFieldsAndFix(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/machines.kairon.zyvor.dev") {
			_, _ = w.Write([]byte(`{"spec":{"group":"kairon.zyvor.dev","names":{"plural":"machines"},"versions":[{"name":"v1","schema":{"openAPIV3Schema":{"type":"object","properties":{"spec":{"type":"object","properties":{"powerState":{"type":"string"}}}}}}}]}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	kc, err := kube.New(srv.URL, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	kc.HTTP = srv.Client()
	rep := doctorReport{}
	checkCRDDrift(context.Background(), kc, &rep, "v0.11.0")
	if len(rep.Checks) != 1 || rep.Checks[0].Status != checkWarn {
		t.Fatalf("want one warning, got %+v", rep.Checks)
	}
	c := rep.Checks[0]
	if !strings.Contains(c.Detail, "spec.access") || !strings.Contains(c.Detail, "machines.kairon.zyvor.dev v1") {
		t.Fatalf("detail should name the missing field: %s", c.Detail)
	}
	if !strings.Contains(c.Hint, "kubectl apply --server-side --force-conflicts -f") || !strings.Contains(c.Hint, "v0.11.0/deploy/crd.yaml") {
		t.Fatalf("hint should carry the fix command: %s", c.Hint)
	}
}

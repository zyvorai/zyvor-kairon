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

func TestRequireClaim(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/persistentvolumeclaims/data") {
			_, _ = w.Write([]byte(`{"metadata":{"name":"data"}}`))
			return
		}
		http.Error(w, `{"kind":"Status","code":404}`, http.StatusNotFound)
	}))
	defer srv.Close()
	kc, err := kube.New(srv.URL, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	kc.HTTP = srv.Client()
	if err := requireClaim(context.Background(), kc, "ns", "data"); err != nil {
		t.Fatalf("existing claim: %v", err)
	}
	err = requireClaim(context.Background(), kc, "ns", "nope")
	if err == nil || !strings.Contains(err.Error(), "PersistentVolumeClaim ns/nope not found") {
		t.Fatalf("missing claim: %v", err)
	}
}

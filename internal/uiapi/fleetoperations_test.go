// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
)

// With fleet.enabled=false the chart grants kairon-ui nothing on the fleet
// group, so the apiserver's 403 means "not enabled", not a broken upstream.
func TestListFleetWithoutRBACReportsNotEnabled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"kind":"Status","code":403,"reason":"Forbidden"}`, http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	kc, err := kube.New(srv.URL, "", "", false)
	if err != nil {
		t.Fatalf("kube.New: %v", err)
	}
	s := &Server{Kube: kc, Token: "t"}
	rr := doJSON(t, s.Handler(), http.MethodGet, "/api/v1/fleet/machineautoscalers?namespace=default", "t", nil)
	if rr.Code != http.StatusNotImplemented || !strings.Contains(rr.Body.String(), "not enabled") {
		t.Fatalf("got %d %s", rr.Code, rr.Body.String())
	}
}

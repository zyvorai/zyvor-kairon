// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package consoleproxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxvm"
)

// kairon-ui going away after the stop must not leave the VM stopped there.
func TestRestoreOutlivesItsCaller(t *testing.T) {
	ctx, hangUp := context.WithCancel(context.Background())
	var loaded bool
	flux := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/vms/vm-1/stop":
			hangUp()
		case "/v1/vms/vm-1/start-from-snapshot":
			loaded = true
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Status: "running"})
	}))
	defer flux.Close()
	s := &Server{Flux: fluxvm.New(flux.URL, ""), Token: "relay"}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/vm-restore-snapshot/vm-1", strings.NewReader(`{"tag":"t"}`))
	req.Header.Set("Authorization", "Bearer relay")
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !loaded {
		t.Fatalf("restore: %d %s, loaded %v", rr.Code, rr.Body.String(), loaded)
	}
}

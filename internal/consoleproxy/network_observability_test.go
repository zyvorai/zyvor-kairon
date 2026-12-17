// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package consoleproxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxvm"
)

func TestHandleNetworkObservabilityRoutesRejectMissingToken(t *testing.T) {
	fluxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("FluxVM should not be dialed when the token check fails")
	}))
	defer fluxSrv.Close()
	s := &Server{Flux: fluxvm.New(fluxSrv.URL, ""), Token: "secret"}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	for _, path := range []string{
		"/network-effective/vm-1",
		"/network-stats/vm-1",
		"/network-flows/vm-1",
		"/network-drop-reasons/vm-1",
	} {
		r, _ := http.NewRequest(http.MethodGet, srv.URL+path, strings.NewReader(""))
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s: expected 401, got %d", path, resp.StatusCode)
		}
	}
}

func TestHandleNetworkObservabilityRoutesRelayRequests(t *testing.T) {
	var gotPaths []string
	fluxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.RequestURI())
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer fluxSrv.Close()
	s := &Server{Flux: fluxvm.New(fluxSrv.URL, ""), Token: "secret"}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	for _, path := range []string{
		"/network-effective/vm-1",
		"/network-stats/vm-1",
		"/network-flows/vm-1?limit=10",
		"/network-drop-reasons/vm-1?limit=5",
	} {
		r, _ := http.NewRequest(http.MethodGet, srv.URL+path, strings.NewReader(""))
		r.Header.Set("Authorization", "Bearer secret")
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d", path, resp.StatusCode)
		}
		_ = resp.Body.Close()
	}
	expected := []string{
		"/v1/vms/vm-1/network/effective",
		"/v1/vms/vm-1/network/stats",
		"/v1/vms/vm-1/network/flows?limit=10",
		"/v1/vms/vm-1/network/drop-reasons?limit=5",
	}
	if len(gotPaths) != len(expected) {
		t.Fatalf("unexpected upstream calls: %v", gotPaths)
	}
	for i, p := range expected {
		if gotPaths[i] != p {
			t.Fatalf("call %d: expected %q, got %q", i, p, gotPaths[i])
		}
	}
}

// FluxVM's reason and its verdict on the request reach the caller; a refusal of
// kairon-node's own credential does not become the caller's 401.
func TestNetworkCaptureRelaysFluxVMRefusal(t *testing.T) {
	status := http.StatusBadRequest
	fluxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":"no interface to capture on","code":"BAD_REQUEST"}`))
	}))
	defer fluxSrv.Close()
	for upstream, want := range map[int]int{
		http.StatusBadRequest: http.StatusBadRequest, http.StatusNotFound: http.StatusNotFound,
		http.StatusConflict: http.StatusConflict, http.StatusUnauthorized: http.StatusBadGateway,
		http.StatusForbidden: http.StatusBadGateway, http.StatusInternalServerError: http.StatusBadGateway,
	} {
		status = upstream
		// A fresh client per status: a 401 puts the client into its auth backoff.
		s := &Server{Flux: fluxvm.New(fluxSrv.URL, ""), Token: "secret"}
		srv := httptest.NewServer(s.Handler())
		wantText := "no interface to capture on"
		// FluxVM rejecting kairon-node's own credential is reported as an
		// actionable message about the token, never as the caller's 401.
		if upstream == http.StatusUnauthorized {
			wantText = "--fluxvm-token-file"
		} else if upstream == http.StatusForbidden {
			wantText = "[[auth.tokens]]"
		}
		for _, call := range []struct{ method, path, body string }{
			{http.MethodPost, "/network-capture/vm-1", `{"token":"t","seconds":5}`},
			{http.MethodGet, "/network-capture/vm-1", ""},
			{http.MethodGet, "/network-capture/vm-1/t", ""},
		} {
			r, _ := http.NewRequest(call.method, srv.URL+call.path, strings.NewReader(call.body))
			r.Header.Set("Authorization", "Bearer secret")
			resp, err := http.DefaultClient.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != want || !strings.Contains(string(body), wantText) {
				t.Errorf("%s %s with FluxVM %d: %d %s", call.method, call.path, upstream, resp.StatusCode, body)
			}
		}
		srv.Close()
	}
}

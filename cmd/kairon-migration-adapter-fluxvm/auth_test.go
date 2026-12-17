// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxtoken"
)

func TestAdapterSendsTokenAndBacksOffOn401(t *testing.T) {
	const good, bad = "adapter-good-token-not-real", "adapter-bad-token-not-real"
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+good {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	ok := newFluxClient(srv.URL, fluxtoken.Static(good))
	if code, err := ok.do(context.Background(), http.MethodGet, "/v1/vms", nil, nil); err != nil || code != 200 {
		t.Fatalf("authorised call: %d %v", code, err)
	}

	hits.Store(0)
	anon := newFluxClient(srv.URL, nil)
	wrong := newFluxClient(srv.URL, fluxtoken.Static(bad))
	for _, c := range []*fluxClient{anon, wrong} {
		before := hits.Load()
		for i := 0; i < 20; i++ {
			_, err := c.do(context.Background(), http.MethodGet, "/v1/vms", nil, nil)
			if err == nil || !strings.Contains(err.Error(), "--fluxvm-token-file") || strings.Contains(err.Error(), bad) {
				t.Fatalf("want an actionable secret-free error, got %v", err)
			}
		}
		if n := hits.Load() - before; n != 1 {
			t.Fatalf("FluxVM hit %d times for 20 calls, want 1", n)
		}
	}
}

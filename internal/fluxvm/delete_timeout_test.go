// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package fluxvm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A VM delete (stop) that takes longer than the client's normal timeout must still be waited for.
func TestDeleteWaitsLongerThanTheDefaultTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	c.HTTP.Timeout = 30 * time.Millisecond
	if err := c.Delete(context.Background(), "vm-1"); err != nil {
		t.Fatalf("delete cut off at the default timeout: %v", err)
	}
}

// Other calls keep the short timeout.
func TestOtherCallsKeepTheDefaultTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	c.HTTP.Timeout = 30 * time.Millisecond
	if err := c.DeleteNetworkGroup(context.Background(), "g"); err == nil {
		t.Fatal("expected the network group delete to time out")
	}
}

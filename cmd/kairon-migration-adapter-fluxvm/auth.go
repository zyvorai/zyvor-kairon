// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/zyvorai/kairon/internal/fluxtoken"
)

// authBackoff stops the adapter hammering FluxVM with a rejected token: after
// a 401 it answers from memory until a backoff passes or the token changes.
type authBackoff struct {
	mu       sync.Mutex
	failures int
	until    time.Time
	gen      uint64
}

func (b *authBackoff) blocked(src *fluxtoken.Source, method, path string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failures == 0 || !time.Now().Before(b.until) {
		return nil
	}
	if src.Generation() != b.gen {
		b.failures = 0
		return nil
	}
	return authError(method, path, http.StatusUnauthorized)
}

func (b *authBackoff) note(src *fluxtoken.Source, code int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case code == http.StatusUnauthorized:
		b.failures++
		d := 5 * time.Second << min(b.failures-1, 4)
		b.until = time.Now().Add(min(d, time.Minute))
		b.gen = src.Generation()
	case code >= 200 && code < 300, code == http.StatusForbidden, code == http.StatusNotFound:
		b.failures = 0
	}
}

// authError is secret-free: it names the flag, never the token.
func authError(method, path string, code int) error {
	if code == http.StatusForbidden {
		return fmt.Errorf("fluxvm %s %s: HTTP 403: FluxVM refused this token's role: the adapter needs an [[auth.tokens]] entry with role = \"admin\"; see %s", method, path, fluxtoken.Guide)
	}
	return fmt.Errorf("fluxvm %s %s: HTTP 401: FluxVM requires a valid token: set --fluxvm-token-file (or %s); see %s", method, path, fluxtoken.EnvVar, fluxtoken.Guide)
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package fluxvm

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/fluxtoken"
)

const (
	goodToken  = "good-token-0123456789-not-real"
	wrongToken = "wrong-token-9876543210-not-real"
)

// authedFlux is a FluxVM that, like one with [[auth.tokens]], answers 401 to
// every request without the right bearer token, loopback or not.
type authedFlux struct {
	srv      *httptest.Server
	hits     atomic.Int64
	required atomic.Value // string
	role     atomic.Value // "admin" | "read-only"
}

func newAuthedFlux(t *testing.T) *authedFlux {
	t.Helper()
	f := &authedFlux{}
	f.required.Store(goodToken)
	f.role.Store("admin")
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+f.required.Load().(string) {
			w.WriteHeader(http.StatusUnauthorized)
			// A server may echo what it was sent; the client must not repeat it.
			_, _ = w.Write([]byte(`{"error":"unauthorized: got ` + r.Header.Get("Authorization") + `"}`))
			return
		}
		if f.role.Load() == "read-only" && r.Method != http.MethodGet {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"read-only token"}`))
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1":
			_, _ = w.Write([]byte(`{"id":"vm-1","status":"running"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/network/services/web":
			_, _ = w.Write([]byte(`{"name":"web"}`))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func TestAuthenticatedFluxVMHappyPath(t *testing.T) {
	f := newAuthedFlux(t)
	c := New(f.srv.URL, "")
	c.TokenSource = fluxtoken.Static(goodToken)
	if _, err := c.Get(context.Background(), "vm-1"); err != nil {
		t.Fatalf("Get: %v", err)
	}
	// The hand-rolled request paths must carry the token too.
	if err := c.Delete(context.Background(), "vm-1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := c.GetNetworkServiceIfExists(context.Background(), "web"); err != nil {
		t.Fatalf("GetNetworkServiceIfExists: %v", err)
	}
	if h := c.AuthHeader().Get("Authorization"); h != "Bearer "+goodToken {
		t.Fatal("websocket dialers need the same header")
	}
}

func TestMissingTokenGivesActionableErrorAndDoesNotHotLoop(t *testing.T) {
	f := newAuthedFlux(t)
	c := New(f.srv.URL, "")
	now := time.Now()
	c.auth.now = func() time.Time { return now }

	var first error
	for i := 0; i < 50; i++ {
		_, err := c.Get(context.Background(), "vm-1")
		if err == nil {
			t.Fatal("expected an auth error")
		}
		if i == 0 {
			first = err
		}
		if !IsUnauthorized(err) || !IsAuthError(err) {
			t.Fatalf("not an auth error: %v", err)
		}
	}
	if got := f.hits.Load(); got != 1 {
		t.Fatalf("FluxVM was hit %d times for 50 calls; want 1 (backoff)", got)
	}
	msg := first.Error()
	for _, want := range []string{"--fluxvm-token-file", "KAIRON_FLUXVM_TOKEN", "docs/guides/fluxvm-authentication.md"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error lacks %q: %s", want, msg)
		}
	}

	// After the backoff the client tries again, and backs off for longer.
	now = now.Add(authBackoffMin + time.Second)
	_, _ = c.Get(context.Background(), "vm-1")
	if f.hits.Load() != 2 {
		t.Fatalf("hits after backoff = %d, want 2", f.hits.Load())
	}
	now = now.Add(authBackoffMin + time.Second)
	_, _ = c.Get(context.Background(), "vm-1")
	if f.hits.Load() != 2 {
		t.Fatal("second backoff must be longer than the first")
	}
}

func TestWrongTokenIsRejectedWithoutEchoingIt(t *testing.T) {
	f := newAuthedFlux(t)
	c := New(f.srv.URL, wrongToken)
	_, err := c.Get(context.Background(), "vm-1")
	if !IsUnauthorized(err) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), wrongToken) || strings.Contains(err.Error(), "Bearer") {
		t.Fatalf("error leaks the credential: %v", err)
	}
	var se *StatusError
	if errors.As(err, &se) && strings.Contains(se.Reason(), wrongToken) {
		t.Fatal("Reason leaks the credential")
	}
}

func TestRotatedTokenFileRecoversWithoutRestartOrWaiting(t *testing.T) {
	f := newAuthedFlux(t)
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(wrongToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src, err := fluxtoken.New(p)
	if err != nil {
		t.Fatal(err)
	}
	c := New(f.srv.URL, "")
	c.TokenSource = src
	if _, err := c.Get(context.Background(), "vm-1"); !IsUnauthorized(err) {
		t.Fatalf("stale token: %v", err)
	}
	if _, err := c.Get(context.Background(), "vm-1"); !IsUnauthorized(err) || f.hits.Load() != 1 {
		t.Fatalf("still backing off, hits=%d err=%v", f.hits.Load(), err)
	}
	// The operator fixes the Secret: kubelet swaps the file.
	if err := os.WriteFile(p, []byte(goodToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src.Refresh()
	if _, err := c.Get(context.Background(), "vm-1"); err != nil {
		t.Fatalf("after rotation: %v", err)
	}
}

func TestReadOnlyTokenIsA403WithRoleMessageAndNoBackoff(t *testing.T) {
	f := newAuthedFlux(t)
	f.role.Store("read-only")
	c := New(f.srv.URL, goodToken)
	err := c.Delete(context.Background(), "vm-1")
	if !IsAuthError(err) || IsUnauthorized(err) {
		t.Fatalf("want a 403 auth error, got %v", err)
	}
	if !strings.Contains(err.Error(), `role = "admin"`) {
		t.Fatalf("403 message must name the needed role: %v", err)
	}
	// A refused role is not a bad token: reads still work immediately.
	if _, err := c.Get(context.Background(), "vm-1"); err != nil {
		t.Fatalf("read after 403: %v", err)
	}
}

func TestTokenNeverAppearsInLogsErrorsOrObserver(t *testing.T) {
	f := newAuthedFlux(t)
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c := New(f.srv.URL, "")
	c.TokenSource = fluxtoken.Static(wrongToken)
	c.Observe = func(method, path string, d time.Duration, err error) {
		log.Warn("FluxVM request", "method", method, "path", path, "error", err)
	}
	var all strings.Builder
	for i := 0; i < 3; i++ {
		_, err := c.Get(context.Background(), "vm-1")
		all.WriteString(err.Error())
		log.Error("reconcile failed", "error", err)
	}
	err := c.Delete(context.Background(), "vm-1")
	all.WriteString(err.Error())
	all.WriteString(logs.String())
	for _, secret := range []string{wrongToken, goodToken} {
		if strings.Contains(all.String(), secret) {
			t.Fatalf("a token appeared in output:\n%s", all.String())
		}
	}
}

func TestAnonymousFluxVMStillWorksWithNoToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("no token configured, yet an Authorization header was sent")
		}
		_, _ = w.Write([]byte(`{"id":"vm-1"}`))
	}))
	defer srv.Close()
	c := New(srv.URL, "")
	c.TokenSource, _ = fluxtoken.New("")
	if _, err := c.Get(context.Background(), "vm-1"); err != nil {
		t.Fatal(err)
	}
	if c.HasToken() || c.AuthHeader() != nil {
		t.Fatal("anonymous client must not claim a token")
	}
}

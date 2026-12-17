// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package fluxvm

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/zyvorai/kairon/internal/fluxtoken"
)

// Auth failures are never retried in a tight loop: after a 401 the client
// answers every call from memory (same error, no network) until a backoff
// has passed or the token changed, whichever comes first.
const (
	authBackoffMin = 5 * time.Second
	authBackoffMax = time.Minute
)

// authGate remembers that FluxVM rejected our token.
type authGate struct {
	mu       sync.Mutex
	failures int
	until    time.Time
	gen      uint64
	now      func() time.Time // tests
}

func (g *authGate) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

// bearer is the token to present right now.
func (c *Client) bearer() string {
	if c.TokenSource != nil {
		if t := c.TokenSource.Token(); t != "" {
			return t
		}
	}
	return c.Token
}

// Authorize sets Authorization: Bearer on req when a token is configured.
// Every request to FluxVM, including websocket upgrades (see AuthHeader) and
// relayed streams, goes through here or AuthHeader.
func (c *Client) Authorize(req *http.Request) {
	if t := c.bearer(); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
}

// AuthHeader is the header set for dialers that take headers rather than a
// request (websocket). Nil when no token is configured.
func (c *Client) AuthHeader() http.Header {
	if t := c.bearer(); t != "" {
		return http.Header{"Authorization": {"Bearer " + t}}
	}
	return nil
}

// HasToken reports whether a token is configured, without exposing it.
func (c *Client) HasToken() bool { return c.bearer() != "" }

// AuthBlocked returns the cached 401 error while the client is backing off,
// else nil. Relays that bypass send (streaming proxies) may check it too.
func (c *Client) AuthBlocked(method, path string) error {
	g := &c.auth
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failures == 0 || !g.clock().Before(g.until) {
		return nil
	}
	if c.TokenSource != nil && c.TokenSource.Generation() != g.gen {
		g.failures = 0 // rotated: try the new token now
		return nil
	}
	return &StatusError{Method: method, Path: path, StatusCode: http.StatusUnauthorized}
}

// NoteStatus feeds an upstream status code into the 401 backoff.
func (c *Client) NoteStatus(code int) {
	g := &c.auth
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case code == http.StatusUnauthorized:
		g.failures++
		d := authBackoffMin << min(g.failures-1, 4)
		if d > authBackoffMax {
			d = authBackoffMax
		}
		g.until = g.clock().Add(d)
		g.gen = 0
		if c.TokenSource != nil {
			g.gen = c.TokenSource.Generation()
		}
	case code >= 200 && code < 300, code == http.StatusNotFound, code == http.StatusForbidden:
		// Any answer that was not a rejection of the token proves it works.
		g.failures = 0
	}
}

// send runs req on hc under the 401 backoff.
func (c *Client) send(hc *http.Client, req *http.Request) (*http.Response, error) {
	if err := c.AuthBlocked(req.Method, req.URL.Path); err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	c.NoteStatus(resp.StatusCode)
	return resp, nil
}

// authMessage is what an operator sees for a 401/403. It never contains the
// token or anything FluxVM echoed back.
func authMessage(code int) string {
	if code == http.StatusForbidden {
		return "FluxVM refused this token's role for the request: kairon needs an [[auth.tokens]] entry with role = \"admin\"; see " + fluxtoken.Guide
	}
	return "FluxVM requires a valid token: set --fluxvm-token-file (or " + fluxtoken.EnvVar + ") to the token of an [[auth.tokens]] entry in fluxvm.toml; see " + fluxtoken.Guide
}

// IsAuthError reports whether err is FluxVM rejecting our credentials (401)
// or the token's role (403).
func IsAuthError(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && (se.StatusCode == http.StatusUnauthorized || se.StatusCode == http.StatusForbidden)
}

// IsUnauthorized is IsAuthError restricted to 401: the token is missing or
// wrong, as opposed to a valid read-only token used for a write.
func IsUnauthorized(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.StatusCode == http.StatusUnauthorized
}

func authStatusError(e *StatusError) string {
	return fmt.Sprintf("fluxvm %s %s: HTTP %d: %s", e.Method, e.Path, e.StatusCode, authMessage(e.StatusCode))
}

// authStatus is the StatusError for a 401/403 status code, else nil, for the
// hand-rolled request paths that read the status themselves.
func authStatus(method, path string, code int) *StatusError {
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		return &StatusError{Method: method, Path: path, StatusCode: code}
	}
	return nil
}

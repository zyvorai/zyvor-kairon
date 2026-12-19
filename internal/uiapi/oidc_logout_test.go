// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	joseoidc "github.com/coreos/go-oidc/v3/oidc"
)

const testPostLogoutURL = "https://kairon.example.com/"

// newLogoutOIDCAuth reads end_session_endpoint from the fake provider's
// discovery document the way cmd/kairon-ui does, then turns provider logout on.
func newLogoutOIDCAuth(t *testing.T, p *fakeOIDCProvider, enabled bool, postLogout string) *OIDCAuth {
	t.Helper()
	a := newTestOIDCAuth(t, p, "email")
	provider, err := joseoidc.NewProvider(context.Background(), p.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		EndSessionEndpoint string `json:"end_session_endpoint"`
	}
	if err := provider.Claims(&d); err != nil {
		t.Fatal(err)
	}
	a.IDPLogout = enabled
	a.EndSessionEndpoint = d.EndSessionEndpoint
	a.PostLogoutRedirectURL = postLogout
	return a
}

// loginWithCookies drives login+callback and returns the session token and
// the cookies the callback set.
func loginWithCookies(t *testing.T, h http.Handler, p *fakeOIDCProvider, claims map[string]any) (string, []*http.Cookie) {
	t.Helper()
	state, nonce := oidcLoginState(t, h)
	claims["nonce"] = nonce
	p.withIDTokenClaims(claims)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, oidcCallbackRequest("/api/v1/auth/oidc/callback?code=c&state="+url.QueryEscape(state), nonceFor(state)))
	frag, _ := url.ParseQuery(strings.TrimPrefix(rr.Header().Get("Location"), oidcCallbackPath+"#"))
	if frag.Get("token") == "" {
		t.Fatalf("login failed: %s", rr.Header().Get("Location"))
	}
	return frag.Get("token"), rr.Result().Cookies()
}

func findCookie(cs []*http.Cookie, name string) *http.Cookie {
	for _, c := range cs {
		if c.Name == name && c.MaxAge >= 0 && c.Value != "" {
			return c
		}
	}
	return nil
}

func logoutRequest(token string, cookies []*http.Cookie) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	for _, c := range cookies {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	return req
}

func newLogoutServer(t *testing.T, a *OIDCAuth) *Server {
	t.Helper()
	return &Server{OIDC: a, SessionSecret: []byte("test-session-secret"), Log: slog.New(slog.DiscardHandler)}
}

func TestOIDCLogoutRedirectsToProviderWithHintAndConfiguredRedirect(t *testing.T) {
	p := newFakeOIDCProvider(t)
	p.endSession = "https://idp.example.com/realms/demo/protocol/openid-connect/logout"
	s := newLogoutServer(t, newLogoutOIDCAuth(t, p, true, testPostLogoutURL))
	h := s.Handler()
	token, cookies := loginWithCookies(t, h, p, map[string]any{"email": "alice@example.com"})
	idt := findCookie(cookies, oidcIDTokenCookie)
	if idt == nil || !idt.HttpOnly || idt.Path != oidcIDTokenCookiePath {
		t.Fatalf("expected an HttpOnly ID token cookie scoped to %s, got %+v", oidcIDTokenCookiePath, idt)
	}

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, logoutRequest(token, cookies))
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 with a provider logout URL, got %d: %s", rr.Code, rr.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(body["idpLogoutURL"])
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme+"://"+u.Host+u.Path != p.endSession {
		t.Fatalf("unexpected endpoint %s", u)
	}
	q := u.Query()
	if q.Get("id_token_hint") != idt.Value || q.Get("client_id") != testOIDCClientID || q.Get("post_logout_redirect_uri") != testPostLogoutURL {
		t.Fatalf("unexpected logout query %v", q)
	}
	if c := rr.Result().Cookies(); len(c) == 0 || c[0].Name != oidcIDTokenCookie || c[0].MaxAge >= 0 {
		t.Fatalf("expected the ID token cookie to be cleared, got %+v", c)
	}
	// The local session is revoked too.
	if rr2 := doJSON(t, h, http.MethodGet, "/api/v1/machines", token, nil); rr2.Code != http.StatusUnauthorized {
		t.Fatalf("expected the revoked session to be rejected, got %d", rr2.Code)
	}
}

func TestOIDCLogoutStaysLocalWithoutEndSessionEndpoint(t *testing.T) {
	p := newFakeOIDCProvider(t) // discovery has no end_session_endpoint
	s := newLogoutServer(t, newLogoutOIDCAuth(t, p, true, testPostLogoutURL))
	h := s.Handler()
	token, cookies := loginWithCookies(t, h, p, map[string]any{"email": "alice@example.com"})
	if findCookie(cookies, oidcIDTokenCookie) != nil {
		t.Fatal("no ID token cookie should be stored when sign-out cannot use it")
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, logoutRequest(token, cookies))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("expected local-only 204, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestOIDCLogoutOffByDefault(t *testing.T) {
	p := newFakeOIDCProvider(t)
	p.endSession = "https://idp.example.com/logout"
	s := newLogoutServer(t, newLogoutOIDCAuth(t, p, false, testPostLogoutURL))
	h := s.Handler()
	token, cookies := loginWithCookies(t, h, p, map[string]any{"email": "alice@example.com"})
	if findCookie(cookies, oidcIDTokenCookie) != nil {
		t.Fatal("ID token must not be kept when provider logout is off")
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, logoutRequest(token, cookies))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", rr.Code)
	}
}

func TestOIDCLogoutFallsBackWhenIDTokenTooLong(t *testing.T) {
	p := newFakeOIDCProvider(t)
	p.endSession = "https://idp.example.com/logout"
	a := newLogoutOIDCAuth(t, p, true, testPostLogoutURL)

	// Too large to store at login: no cookie, local-only logout.
	s := newLogoutServer(t, a)
	h := s.Handler()
	token, cookies := loginWithCookies(t, h, p, map[string]any{"email": "alice@example.com", "pad": strings.Repeat("x", oidcIDTokenCookieMax)})
	if findCookie(cookies, oidcIDTokenCookie) != nil {
		t.Fatal("an oversized ID token must not be stored")
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, logoutRequest(token, cookies))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("expected 204 fallback, got %d", rr.Code)
	}

	// Storable but the full URL would exceed the cap: also local-only.
	if got := a.idpLogoutURL(strings.Repeat("a", oidcLogoutURLMax)); got != "" {
		t.Fatalf("expected no URL over the %d-byte cap, got %d bytes", oidcLogoutURLMax, len(got))
	}
	if got := a.idpLogoutURL(strings.Repeat("a", 1000)); got == "" || len(got) > oidcLogoutURLMax {
		t.Fatalf("expected a URL under the cap, got %d bytes", len(got))
	}
}

func TestOIDCLogoutRedirectURIOnlyFromConfig(t *testing.T) {
	p := newFakeOIDCProvider(t)
	p.endSession = "https://idp.example.com/logout"
	s := newLogoutServer(t, newLogoutOIDCAuth(t, p, true, testPostLogoutURL))
	h := s.Handler()
	token, cookies := loginWithCookies(t, h, p, map[string]any{"email": "alice@example.com"})

	// Attacker-controlled request input must never reach the logout URL.
	req := logoutRequest(token, cookies)
	req.URL.RawQuery = url.Values{"post_logout_redirect_uri": {"https://evil.example/"}, "redirect": {"https://evil.example/"}, "id_token_hint": {"x"}}.Encode()
	req.Header.Set("Referer", "https://evil.example/")
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("X-Forwarded-Host", "evil.example")
	req.Host = "evil.example"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if strings.Contains(rr.Body.String(), "evil") {
		t.Fatalf("request input leaked into the logout URL: %s", rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), url.QueryEscape(testPostLogoutURL)) {
		t.Fatalf("expected the configured redirect, got %s", rr.Body.String())
	}

	// With none configured the parameter is omitted entirely.
	a := newLogoutOIDCAuth(t, p, true, "")
	if got := a.idpLogoutURL("tok"); strings.Contains(got, "post_logout_redirect_uri") {
		t.Fatalf("expected no post_logout_redirect_uri, got %s", got)
	}
}

func TestOIDCLogoutIgnoresIDTokenCookieForPasswordSession(t *testing.T) {
	p := newFakeOIDCProvider(t)
	p.endSession = "https://idp.example.com/logout"
	s := newLogoutServer(t, newLogoutOIDCAuth(t, p, true, testPostLogoutURL))
	h := s.Handler()
	tok, _, err := signSession(s.SessionSecret, "bob", nil, sessionTTL)
	if err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, logoutRequest(tok, []*http.Cookie{{Name: oidcIDTokenCookie, Value: "stale"}}))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("a password session must sign out locally, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestOIDCCallbackAfterProviderLogoutLandsOnHome(t *testing.T) {
	p := newFakeOIDCProvider(t)
	p.endSession = "https://idp.example.com/logout"
	h := newLogoutServer(t, newLogoutOIDCAuth(t, p, true, testPostLogoutURL)).Handler()
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/callback", nil))
	if rr.Code != http.StatusFound || rr.Header().Get("Location") != "/" {
		t.Fatalf("expected redirect to /, got %d %q", rr.Code, rr.Header().Get("Location"))
	}
	// With provider logout off, a bare callback is still the old error.
	h = newLogoutServer(t, newLogoutOIDCAuth(t, p, false, "")).Handler()
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/callback", nil))
	if !strings.HasPrefix(rr.Header().Get("Location"), oidcCallbackPath+"#") {
		t.Fatalf("expected the unchanged error redirect, got %q", rr.Header().Get("Location"))
	}
}

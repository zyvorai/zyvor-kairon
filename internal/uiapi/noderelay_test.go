// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

// A pool or catalog name from the URL must not be able to address another
// route of the node relay, which the console token opens all of.
func TestNodeRouteNamesCannotReachOtherRelayRoutes(t *testing.T) {
	var reached []string
	node := http.NewServeMux()
	node.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		reached = append(reached, r.Method+" "+r.URL.EscapedPath())
		_, _ = w.Write([]byte(`{}`))
	})
	// The relay redirects a path with dot segments to its cleaned form.
	node.HandleFunc("GET /pools/{name}", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	nodeSrv := httptest.NewServer(node)
	defer nodeSrv.Close()
	host, port, err := net.SplitHostPort(nodeSrv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	fk := newFakeKube()
	fk.nodes = []model.Node{{
		Metadata: model.ObjectMeta{Name: "worker-1"},
		Status:   model.NodeStatus{Addresses: []model.NodeAddress{{Type: "InternalIP", Address: host}}},
	}}
	kubeSrv := httptest.NewServer(fk.handler())
	defer kubeSrv.Close()
	s := &Server{
		Kube:          mustKubeClientAt(t, kubeSrv.URL),
		Users:         []User{{Username: "root", PasswordHash: hashFor(t, "correct-horse"), IsAdmin: true}},
		SessionSecret: []byte("test-session-secret"),
		ConsoleToken:  "relay-token", ConsolePort: port,
	}
	h := s.Handler()
	token := loginToken(t, h, "root", "correct-horse")

	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/nodes/worker-1/pools/..%2Fsandboxes"},
		{http.MethodGet, "/api/v1/nodes/worker-1/pools/a%2F..%2F..%2Fvm-snapshots%2Frt-9"},
		{http.MethodGet, "/api/v1/nodes/worker-1/pools/x%3Flines=1"},
		{http.MethodDelete, "/api/v1/nodes/worker-1/pools/..%2Fvm-snapshots%2Frt-9%2Ftag"},
		{http.MethodDelete, "/api/v1/nodes/worker-1/catalog/..%2Fpools%2Fwarm"},
		{http.MethodPost, "/api/v1/nodes/worker-1/catalog/..%2Ffreeze%2Frt-9/rename"},
		{http.MethodPost, "/api/v1/nodes/worker-1/pools/..%2Fthaw%2Frt-9/claim"},
	} {
		reached = nil
		rr := doJSON(t, h, c.method, c.path, token, map[string]any{})
		if rr.Code != http.StatusBadRequest {
			t.Errorf("%s %s = %d, want 400: %s", c.method, c.path, rr.Code, rr.Body.String())
		}
		if len(reached) != 0 {
			t.Errorf("%s %s reached the node at %v", c.method, c.path, reached)
		}
	}
}

// A redirect from the relay, or from a sandbox guest behind it, must not be
// followed with the relay token.
func TestNodeRelayDoesNotFollowRedirects(t *testing.T) {
	followed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed = true
			_, _ = w.Write([]byte(`{}`))
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/sandbox-proxy/rt/80/", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := nodeClient(http.DefaultTransport).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if followed || resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("redirect followed=%v, status=%d", followed, resp.StatusCode)
	}
}

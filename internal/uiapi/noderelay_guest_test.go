// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/zyvorai/kairon/internal/model"
)

// sandboxServer is an admin's kairon-ui with one sandbox Machine "sb1" behind
// the relay at host:port.
func sandboxServer(t *testing.T, host, port, relayToken string) (http.Handler, string) {
	t.Helper()
	fk := newFakeKube()
	fk.machines["sb1"] = model.Machine{
		Metadata: model.ObjectMeta{Name: "sb1", Namespace: "default"},
		Spec:     model.MachineSpec{Sandbox: &model.SandboxSpec{}},
		Status:   model.MachineStatus{Phase: "Running", NodeName: "worker-1", RuntimeID: "sandbox-1"},
	}
	fk.nodes = []model.Node{{
		Metadata: model.ObjectMeta{Name: "worker-1"},
		Status:   model.NodeStatus{Addresses: []model.NodeAddress{{Type: "InternalIP", Address: host}}},
	}}
	kubeSrv := httptest.NewServer(fk.handler())
	t.Cleanup(kubeSrv.Close)
	s := &Server{
		Kube:          mustKubeClientAt(t, kubeSrv.URL),
		Users:         []User{{Username: "root", PasswordHash: hashFor(t, "correct-horse"), IsAdmin: true}},
		SessionSecret: []byte("test-session-secret"),
		ConsoleToken:  relayToken, ConsolePort: port,
	}
	h := s.Handler()
	return h, loginToken(t, h, "root", "correct-horse")
}

func get(h http.Handler, token, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestSandboxHTTPRefusesPortsAndPathsThatEscape(t *testing.T) {
	var reached []string
	host, port, relayToken, cleanup := nodeRelaySetup(t, func(w http.ResponseWriter, r *http.Request) {
		reached = append(reached, r.URL.RequestURI())
	})
	defer cleanup()
	h, token := sandboxServer(t, host, port, relayToken)

	const base = "/api/v1/machines/default/sb1/sandbox-http/"
	for _, p := range []string{
		"0/x", "65536/x", "http/x", "80%2F..%2F..%2Fpools/x", "80%3Fa=1/x",
		"80/%2e%2e/%2e%2e/vms", "80/a/%2e%2e%2F%2e%2e%2Fvms", "80/%2e/x",
	} {
		reached = nil
		if rr := get(h, token, base+p); rr.Code != http.StatusBadRequest {
			t.Errorf("GET %s = %d, want 400", p, rr.Code)
		}
		if len(reached) != 0 {
			t.Errorf("GET %s reached FluxVM at %v", p, reached)
		}
	}

	// What is left of the path stays path: nothing in it becomes a query,
	// and a doubly escaped dot segment is not decoded on the way.
	for in, want := range map[string]string{
		"80/a%3Fadmin=1":              "/v1/sandboxes/sandbox-1/http/80/a%3Fadmin=1",
		"80/a%23b":                    "/v1/sandboxes/sandbox-1/http/80/a%23b",
		"80/%252e%252e/vms":           "/v1/sandboxes/sandbox-1/http/80/%252e%252e/vms",
		"80/a%20b/c.d..e?q=%2e%2e&n=": "/v1/sandboxes/sandbox-1/http/80/a%20b/c.d..e?q=%2e%2e&n=",
		"80/":                         "/v1/sandboxes/sandbox-1/http/80/",
	} {
		reached = nil
		if rr := get(h, token, base+in); rr.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200: %s", in, rr.Code, rr.Body.String())
		}
		if len(reached) != 1 || reached[0] != want {
			t.Errorf("GET %s reached FluxVM at %v, want %s", in, reached, want)
		}
	}
}

// The websocket dialers carry the relay token too.
func TestPortForwardDialDoesNotFollowRedirects(t *testing.T) {
	followed := false
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed = true
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer node.Close()
	host, port, err := net.SplitHostPort(node.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{ConsoleToken: "relay-token", ConsolePort: port}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, "ws://"+net.JoinHostPort(host, port)+"/portforward/rt", s.nodeDialOptions())
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	if err == nil {
		_ = conn.CloseNow()
		t.Fatal("dial succeeded through a redirect")
	}
	if followed || resp == nil || resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("redirect followed=%v, resp=%v, err=%v", followed, resp, err)
	}
}

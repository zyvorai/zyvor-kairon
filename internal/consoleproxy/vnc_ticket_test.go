// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package consoleproxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/zyvorai/kairon/internal/fluxvm"
)

func TestNoVNCTicketOnlyForOlderFluxVM(t *testing.T) {
	for code, want := range map[int]bool{
		http.StatusNotFound:            true,
		http.StatusMethodNotAllowed:    true,
		http.StatusUnprocessableEntity: true,
		http.StatusUnauthorized:        false,
		http.StatusForbidden:           false,
		http.StatusConflict:            false,
		http.StatusInternalServerError: false,
	} {
		if got := noVNCTicket(code); got != want {
			t.Errorf("%d: %v", code, got)
		}
	}
}

// ticketFlux is a FluxVM that serves the screen over its API. The VM has no workspace, so only that path can work.
func ticketFlux(t *testing.T, ticketStatus int) *fluxvm.Client {
	t.Helper()
	echo := fakeFluxTextConsole(t, "/console/ws/t1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/vms/vm-1/ws-ticket":
			w.WriteHeader(ticketStatus)
			_, _ = w.Write([]byte(`{"ticket":"t1"}`))
		case r.URL.Path == "/v1/vms/vm-1":
			_, _ = w.Write([]byte(`{"id":"vm-1"}`))
		default:
			echo.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return fluxvm.New(srv.URL, "")
}

func TestHandleConsoleUsesFluxVMTicket(t *testing.T) {
	s := &Server{Flux: ticketFlux(t, http.StatusOK), Token: "secret"}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dialWS(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/console/vm-1", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer secret"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	if err := conn.Write(ctx, websocket.MessageBinary, []byte("RFB 003.008\n")); err != nil {
		t.Fatal(err)
	}
	if _, data, err := conn.Read(ctx); err != nil || string(data) != "RFB 003.008\n" {
		t.Fatalf("%q %v", data, err)
	}
}

func TestHandleConsolePassesOnFluxVMConflict(t *testing.T) {
	s := &Server{Flux: ticketFlux(t, http.StatusConflict), Token: "secret"}
	req := httptest.NewRequest(http.MethodGet, "/console/vm-1", nil)
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

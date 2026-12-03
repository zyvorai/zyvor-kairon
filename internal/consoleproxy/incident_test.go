// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package consoleproxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/metrics"
)

func incidentRelay(t *testing.T, flux http.HandlerFunc) (*Server, *metrics.Recorder) {
	t.Helper()
	srv := httptest.NewServer(flux)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	rec := metrics.NewNodeRecorder()
	return &Server{Flux: fluxvm.New(srv.URL, ""), Token: "relay", Metrics: rec, Context: ctx,
		watchInterval: time.Millisecond, watchTimeout: 200 * time.Millisecond}, rec
}

func relayCall(s *Server, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(`{"redact":true}`))
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	return rr
}

func waitMetric(t *testing.T, rec *metrics.Recorder, line string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rr := httptest.NewRecorder()
		rec.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if strings.Contains(rr.Body.String(), line+"\n") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %q in:\n%s", line, rr.Body.String())
		}
		time.Sleep(time.Millisecond)
	}
}

// acceptThen accepts a start and answers every job read with poll.
func acceptThen(poll http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"token":"tok","state":"running"}`))
			return
		}
		poll(w, r)
	}
}

func TestDiagnosticsStartIsWatchedToDone(t *testing.T) {
	var polls atomic.Int32
	s, rec := incidentRelay(t, acceptThen(func(w http.ResponseWriter, r *http.Request) {
		switch polls.Add(1) {
		case 1:
			_, _ = w.Write([]byte(`{"token":"tok","state":"running"}`))
		case 2: // a transient FluxVM error does not end the watch
			http.Error(w, "boom", http.StatusInternalServerError)
		default:
			_, _ = w.Write([]byte(`{"token":"tok","state":"done","size_bytes":4096,
				"created_at":"2026-12-01T10:00:00Z","finished_at":"2026-12-01T10:00:07Z",
				"sections":[{"name":"vm/record.json","ok":true},{"name":"memory-dump","ok":false,"error":"no space"}]}`))
		}
	}))
	rr := relayCall(s, http.MethodPost, "/diagnostics/rt-1", "relay")
	if rr.Code != http.StatusAccepted || !strings.Contains(rr.Body.String(), `"tok"`) {
		t.Fatalf("start: %d %s", rr.Code, rr.Body.String())
	}
	waitMetric(t, rec, `kairon_node_incident_bundle_jobs_total{result="done"} 1`)
	waitMetric(t, rec, `kairon_node_incident_bundle_requests_total{result="started"} 1`)
	waitMetric(t, rec, `kairon_node_incident_bundle_duration_seconds_sum{result="done"} 7`)
	waitMetric(t, rec, `kairon_node_incident_bundle_size_bytes_sum{artifact="bundle"} 4096`)
	waitMetric(t, rec, `kairon_node_incident_bundle_section_errors_total{section="memory-dump"} 1`)
}

func TestDiagnosticsWatchFailedAndLost(t *testing.T) {
	for name, c := range map[string]struct {
		poll http.HandlerFunc
		want string
	}{
		"job failed": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"token":"tok","state":"failed","error":"interrupted"}`))
		}, "failed"},
		"vm gone": {http.NotFound, "lost"},
		"never finishes": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"token":"tok","state":"running"}`))
		}, "lost"},
	} {
		t.Run(name, func(t *testing.T) {
			s, rec := incidentRelay(t, acceptThen(c.poll))
			if rr := relayCall(s, http.MethodPost, "/diagnostics/rt-1", "relay"); rr.Code != http.StatusAccepted {
				t.Fatalf("start: %d", rr.Code)
			}
			waitMetric(t, rec, `kairon_node_incident_bundle_jobs_total{result="`+c.want+`"} 1`)
		})
	}
}

func TestDiagnosticsStartRefusedAndError(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusConflict:            "refused",
		http.StatusBadRequest:          "refused",
		http.StatusInternalServerError: "error",
	} {
		s, rec := incidentRelay(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"why"}`))
		})
		rr := relayCall(s, http.MethodPost, "/diagnostics/rt-1", "relay")
		if rr.Code != status || !strings.Contains(rr.Body.String(), "why") {
			t.Fatalf("FluxVM %d passed on as %d %s", status, rr.Code, rr.Body.String())
		}
		waitMetric(t, rec, `kairon_node_incident_bundle_requests_total{result="`+want+`"} 1`)
	}
}

func TestDiagnosticsFluxUnreachable(t *testing.T) {
	s, rec := incidentRelay(t, func(http.ResponseWriter, *http.Request) {})
	s.Flux = fluxvm.New("http://127.0.0.1:1", "")
	if rr := relayCall(s, http.MethodPost, "/diagnostics/rt-1", "relay"); rr.Code != http.StatusBadGateway {
		t.Fatalf("start: %d", rr.Code)
	}
	if rr := relayCall(s, http.MethodGet, "/diagnostics/rt-1/tok/bundle", "relay"); rr.Code != http.StatusBadGateway {
		t.Fatalf("bundle: %d", rr.Code)
	}
	waitMetric(t, rec, `kairon_node_incident_bundle_requests_total{result="error"} 1`)
}

func TestDiagnosticsRelayRejects(t *testing.T) {
	var called atomic.Bool
	s, _ := incidentRelay(t, func(http.ResponseWriter, *http.Request) { called.Store(true) })
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/diagnostics/rt-1"},
		{http.MethodGet, "/diagnostics/rt-1/tok"},
		{http.MethodDelete, "/diagnostics/rt-1/tok"},
		{http.MethodGet, "/diagnostics/rt-1/tok/memory-dump"},
	} {
		if rr := relayCall(s, c.method, c.path, "wrong"); rr.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s: %d", c.method, c.path, rr.Code)
		}
	}
	if rr := relayCall(s, http.MethodGet, "/diagnostics/rt-1/tok/job.json", "relay"); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown file: %d", rr.Code)
	}
	if called.Load() {
		t.Fatal("FluxVM was called for a rejected request")
	}
}

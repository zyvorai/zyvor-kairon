// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/metrics"
	"github.com/zyvorai/kairon/internal/model"
)

func incidentServer(t *testing.T, flux http.HandlerFunc, users []User) (http.Handler, func()) {
	t.Helper()
	nodeHost, nodePort, relayToken, cleanup := nodeRelaySetup(t, flux)
	fk := newFakeKube()
	fk.machines["vm1"] = model.Machine{
		Metadata: model.ObjectMeta{Name: "vm1", Namespace: "default"},
		Status:   model.MachineStatus{Phase: "Running", NodeName: "worker-1", RuntimeID: "runtime-1"},
	}
	fk.nodes = []model.Node{{
		Metadata: model.ObjectMeta{Name: "worker-1"},
		Status:   model.NodeStatus{Addresses: []model.NodeAddress{{Type: "InternalIP", Address: nodeHost}}},
	}}
	kubeSrv := httptest.NewServer(fk.handler())
	s := &Server{
		Kube:          mustKubeClientAt(t, kubeSrv.URL),
		Users:         users,
		SessionSecret: []byte("test-session-secret"),
		ConsoleToken:  relayToken, ConsolePort: nodePort,
	}
	return s.Handler(), func() { kubeSrv.Close(); cleanup() }
}

func TestIncidentBundleDeniesNonAdmin(t *testing.T) {
	called := false
	h, done := incidentServer(t, func(w http.ResponseWriter, r *http.Request) { called = true },
		[]User{{Username: "alice", PasswordHash: hashFor(t, "correct-horse")}})
	defer done()
	token := loginToken(t, h, "alice", "correct-horse")
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/machines/default/vm1/diagnostics"},
		{http.MethodGet, "/api/v1/machines/default/vm1/diagnostics/tok"},
		{http.MethodGet, "/api/v1/machines/default/vm1/diagnostics/tok/memory-dump"},
	} {
		rr := doJSON(t, h, c.method, c.path, token, map[string]any{})
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s %s: expected 403, got %d: %s", c.method, c.path, rr.Code, rr.Body.String())
		}
	}
	if called {
		t.Fatal("FluxVM was called for a non-admin")
	}
}

func TestIncidentBundleFullRelay(t *testing.T) {
	var gotBody map[string]any
	var calls []string
	h, done := incidentServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/vms/runtime-1/diagnostics":
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"token":"tok","state":"running"}`))
		case "GET /v1/vms/runtime-1/diagnostics/tok":
			_, _ = w.Write([]byte(`{"token":"tok","state":"done","sha256":"ab"}`))
		case "GET /v1/vms/runtime-1/diagnostics/tok/bundle":
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write([]byte("gz-bytes"))
		case "GET /v1/vms/runtime-1/diagnostics/busy/bundle":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"diagnostics bundle busy is running"}`))
		default:
			http.NotFound(w, r)
		}
	}, []User{{Username: "root", PasswordHash: hashFor(t, "correct-horse"), IsAdmin: true}})
	defer done()
	token := loginToken(t, h, "root", "correct-horse")

	rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/vm1/diagnostics", token,
		map[string]any{"memory_dump": true, "redact": true, "pcap_seconds": 5})
	if rr.Code != http.StatusAccepted || !strings.Contains(rr.Body.String(), `"tok"`) {
		t.Fatalf("start: %d %s", rr.Code, rr.Body.String())
	}
	if gotBody["memory_dump"] != true || gotBody["redact"] != true || gotBody["pcap_seconds"] != float64(5) {
		t.Fatalf("FluxVM got %v", gotBody)
	}
	rr = doJSON(t, h, http.MethodGet, "/api/v1/machines/default/vm1/diagnostics/tok", token, nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"done"`) {
		t.Fatalf("get: %d %s", rr.Code, rr.Body.String())
	}
	rr = doJSON(t, h, http.MethodGet, "/api/v1/machines/default/vm1/diagnostics/tok/bundle", token, nil)
	body, _ := io.ReadAll(rr.Body)
	if rr.Code != http.StatusOK || string(body) != "gz-bytes" || rr.Header().Get("Content-Type") != "application/gzip" {
		t.Fatalf("bundle: %d %q %v", rr.Code, body, rr.Header())
	}
	rr = doJSON(t, h, http.MethodGet, "/api/v1/machines/default/vm1/diagnostics/busy/bundle", token, nil)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "is running") {
		t.Fatalf("busy: %d %s", rr.Code, rr.Body.String())
	}
	rr = doJSON(t, h, http.MethodGet, "/api/v1/machines/default/vm1/diagnostics/tok/etc-passwd", token, nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown file: %d", rr.Code)
	}
	if len(calls) != 4 {
		t.Fatalf("FluxVM calls %v", calls)
	}
}

func adminUsers(t *testing.T) []User {
	t.Helper()
	return []User{{Username: "root", PasswordHash: hashFor(t, "correct-horse"), IsAdmin: true}}
}

func TestIncidentBundleRedactsUnlessAskedNotTo(t *testing.T) {
	var got []any
	h, done := incidentServer(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body["redact"])
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"token":"tok","state":"running"}`))
	}, adminUsers(t))
	defer done()
	token := loginToken(t, h, "root", "correct-horse")
	for _, body := range []any{map[string]any{}, nil, map[string]any{"memory_dump": true}, map[string]any{"redact": false}} {
		if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/vm1/diagnostics", token, body); rr.Code != http.StatusAccepted {
			t.Fatalf("start %v: %d %s", body, rr.Code, rr.Body.String())
		}
	}
	if len(got) != 4 || got[0] != true || got[1] != true || got[2] != true || got[3] != false {
		t.Fatalf("redact sent to FluxVM: %v", got)
	}
}

func TestIncidentBundleFailures(t *testing.T) {
	users := append(adminUsers(t), User{Username: "alice", PasswordHash: hashFor(t, "correct-horse")})
	nodeHost, nodePort, relayToken, cleanup := nodeRelaySetup(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"a confidential VM's memory cannot be dumped"}`))
	})
	defer cleanup()
	fk := newFakeKube()
	running := model.MachineStatus{Phase: "Running", NodeName: "worker-1", RuntimeID: "runtime-1"}
	fk.machines["vm1"] = model.Machine{Metadata: model.ObjectMeta{Name: "vm1", Namespace: "default"}, Status: running}
	fk.machines["pending"] = model.Machine{Metadata: model.ObjectMeta{Name: "pending", Namespace: "default"}}
	fk.nodes = []model.Node{{
		Metadata: model.ObjectMeta{Name: "worker-1"},
		Status:   model.NodeStatus{Addresses: []model.NodeAddress{{Type: "InternalIP", Address: nodeHost}}},
	}}
	kubeSrv := httptest.NewServer(fk.handler())
	defer kubeSrv.Close()
	rec := metrics.NewUIRecorder()
	s := &Server{Kube: mustKubeClientAt(t, kubeSrv.URL), Users: users, SessionSecret: []byte("test-session-secret"),
		ConsoleToken: relayToken, ConsolePort: nodePort, Metrics: rec}
	h := s.Handler()
	admin := loginToken(t, h, "root", "correct-horse")
	alice := loginToken(t, h, "alice", "correct-horse")

	check := func(name, method, path, token string, code int, msg string) {
		t.Helper()
		rr := doJSON(t, h, method, path, token, map[string]any{})
		if rr.Code != code || !strings.Contains(rr.Body.String(), msg) {
			t.Fatalf("%s: %d %s", name, rr.Code, rr.Body.String())
		}
	}
	const vm1 = "/api/v1/machines/default/vm1/diagnostics"
	check("non-admin delete", http.MethodDelete, vm1+"/tok", alice, http.StatusForbidden, "require an admin account")
	check("non-admin bundle", http.MethodGet, vm1+"/tok/bundle", alice, http.StatusForbidden, "require an admin account")
	check("FluxVM refusal", http.MethodPost, vm1, admin, http.StatusBadRequest, "confidential")
	check("no runtime", http.MethodPost, "/api/v1/machines/default/pending/diagnostics", admin, http.StatusConflict, "no runtime")
	check("no machine", http.MethodPost, "/api/v1/machines/default/nope/diagnostics", admin, http.StatusNotFound, "")

	s.ConsoleToken = "not-the-node-token"
	check("relay rejects token", http.MethodGet, vm1+"/tok", admin, http.StatusBadGateway, "rejected the console token")
	s.ConsoleToken, s.ConsolePort = relayToken, "1"
	check("node unreachable", http.MethodGet, vm1+"/tok/memory-dump", admin, http.StatusBadGateway, "connect to node relay")
	s.ConsoleToken = ""
	check("relay disabled", http.MethodPost, vm1, admin, http.StatusNotImplemented, "not enabled")

	rr := httptest.NewRecorder()
	rec.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	for _, line := range []string{
		`kairon_ui_incident_bundle_requests_total{operation="delete",result="denied"} 1`,
		`kairon_ui_incident_bundle_requests_total{operation="bundle",result="denied"} 1`,
		`kairon_ui_incident_bundle_requests_total{operation="start",result="refused"} 4`,
		`kairon_ui_incident_bundle_requests_total{operation="status",result="error"} 1`,
		`kairon_ui_incident_bundle_requests_total{operation="memory_dump",result="error"} 1`,
	} {
		if !strings.Contains(rr.Body.String(), line+"\n") {
			t.Errorf("missing %s", line)
		}
	}
}

// A Machine that keeps its cloud-init in a Secret must not have it read back
// through an unredacted bundle or a memory dump.
func TestIncidentBundleRefusesUnredactedForSecretCloudInit(t *testing.T) {
	calls := 0
	fk := newFakeKube()
	nodeHost, nodePort, relayToken, cleanup := nodeRelaySetup(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"token":"tok","state":"running"}`))
	})
	defer cleanup()
	fk.machines["vm1"] = model.Machine{
		Metadata: model.ObjectMeta{Name: "vm1", Namespace: "default"},
		Spec:     model.MachineSpec{CloudInit: model.CloudInitSpec{SecretRef: &model.CloudInitSecretRef{Name: "s"}}},
		Status:   model.MachineStatus{Phase: "Running", NodeName: "worker-1", RuntimeID: "runtime-1"},
	}
	fk.nodes = []model.Node{{
		Metadata: model.ObjectMeta{Name: "worker-1"},
		Status:   model.NodeStatus{Addresses: []model.NodeAddress{{Type: "InternalIP", Address: nodeHost}}},
	}}
	kubeSrv := httptest.NewServer(fk.handler())
	defer kubeSrv.Close()
	h := (&Server{Kube: mustKubeClientAt(t, kubeSrv.URL), Users: adminUsers(t),
		SessionSecret: []byte("test-session-secret"), ConsoleToken: relayToken, ConsolePort: nodePort}).Handler()
	token := loginToken(t, h, "root", "correct-horse")
	for _, body := range []map[string]any{{"redact": false}, {"memory_dump": true}} {
		if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/vm1/diagnostics", token, body); rr.Code != http.StatusForbidden {
			t.Errorf("%v: %d %s", body, rr.Code, rr.Body.String())
		}
	}
	if calls != 0 {
		t.Fatalf("FluxVM called %d times", calls)
	}
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/vm1/diagnostics", token, map[string]any{}); rr.Code != http.StatusAccepted {
		t.Errorf("redacted bundle: %d %s", rr.Code, rr.Body.String())
	}
}

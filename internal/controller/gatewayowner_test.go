// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/admission"
	"github.com/zyvorai/kairon/internal/model"
)

const routesPrefix = "/apis/gateway.networking.k8s.io/v1alpha2/namespaces/"

func acceptingAPI() *fakeAPI {
	f := newFakeAPI()
	f.routeStatus = map[string]any{"parents": []any{map[string]any{
		"parentRef":  map[string]any{"name": "edge"},
		"conditions": []any{map[string]any{"type": "Accepted", "status": "True"}},
	}}}
	return f
}

// gatewayWith installs the parent Gateway; every listener allows all namespaces.
func gatewayWith(f *fakeAPI, protocol string, names ...string) {
	ls := make([]any, 0, len(names))
	for i, n := range names {
		ls = append(ls, map[string]any{"name": n, "port": 2000 + i, "protocol": protocol,
			"allowedRoutes": map[string]any{"namespaces": map[string]any{"from": "All"}}})
	}
	f.objs["/apis/gateway.networking.k8s.io/v1/namespaces/gw/gateways/edge"] = map[string]any{
		"spec":   map[string]any{"listeners": ls},
		"status": map[string]any{"addresses": []any{map[string]any{"value": "203.0.113.7"}}},
	}
}

// vm is a Machine requesting access, created age seconds after a fixed time.
func vm(ns, name string, created int, g model.GatewayAccessSpec) model.Machine {
	m := accessMachine(&g, model.PortForward{HostPort: uint16(20000 + created), GuestPort: 22},
		model.PortForward{HostPort: uint16(21000 + created), GuestPort: 3389})
	m.Metadata.Name, m.Metadata.Namespace, m.Metadata.UID = name, ns, "uid-"+name
	m.Metadata.CreationTimestamp = time.Date(2025, 1, 1, 0, 0, created, 0, time.UTC)
	return m
}

var ssh = model.GatewayAccessSpec{SSH: true}

// tick runs one reconcile pass with a fresh Controller (as after a restart)
// and carries the written status back onto the Machines.
func tick(t *testing.T, f *fakeAPI, cfg MachineGateway, machines ...*model.Machine) {
	t.Helper()
	c := gwController(t, f, cfg)
	in := make([]model.Machine, 0, len(machines))
	for _, m := range machines {
		in = append(in, *m)
	}
	c.reconcileMachineAccess(context.Background(), in, testNodes())
	for _, m := range machines {
		st := f.statusPatch(m.Namespace(), m.Metadata.Name)
		if st == nil {
			continue
		}
		m.Status.Conditions, m.Status.Access = nil, nil
		for _, raw := range st["conditions"].([]any) {
			c := raw.(map[string]any)
			str := func(k string) string { s, _ := c[k].(string); return s }
			m.Status.Conditions = append(m.Status.Conditions, model.Condition{Type: str("type"), Status: str("status"), Reason: str("reason"), Message: str("message")})
		}
		if a, ok := st["access"].(map[string]any); ok {
			m.Status.Access = &model.AccessStatus{}
			for _, e := range a["gateway"].([]any) {
				p, _ := e.(map[string]any)["protocol"].(string)
				m.Status.Access.Gateway = append(m.Status.Access.Gateway, model.GatewayEndpointStatus{Protocol: p})
			}
		}
	}
}

func hasRoute(f *fakeAPI, ns, name string) bool {
	_, ok := f.objs[routesPrefix+ns+"/tcproutes/"+name]
	return ok
}

func published(m model.Machine) []string {
	var out []string
	if m.Status.Access != nil {
		for _, e := range m.Status.Access.Gateway {
			out = append(out, e.Protocol)
		}
	}
	return out
}

func wantReady(t *testing.T, m model.Machine) {
	t.Helper()
	c, _ := model.FindCondition(m.Status.Conditions, model.ConditionGatewayReady)
	if c.Status != "True" || len(published(m)) == 0 {
		t.Fatalf("%s: want ready and published, got %+v %v", m.Metadata.Name, c, published(m))
	}
}

func wantInUse(t *testing.T, m model.Machine, contains ...string) {
	t.Helper()
	c, _ := model.FindCondition(m.Status.Conditions, model.ConditionGatewayReady)
	if c.Status != "False" || c.Reason != model.ReasonListenerInUse {
		t.Fatalf("%s: want ListenerInUse, got %+v", m.Metadata.Name, c)
	}
	for _, s := range contains {
		if !strings.Contains(c.Message, s) {
			t.Fatalf("%s: message %q lacks %q", m.Metadata.Name, c.Message, s)
		}
	}
}

// Two Machines created together: only the older one gets a route, in either
// listing order, and it stays that way across restarts. The other recovers
// when the first lets go.
func TestSharedListenerOneOwnerAndRecovery(t *testing.T) {
	f := acceptingAPI()
	gatewayWith(f, "TCP", "ssh")
	a, b := vm("default", "zz-first", 1, ssh), vm("default", "aa-second", 2, ssh)
	for range 3 {
		tick(t, f, gwCfg, &b, &a)
		wantReady(t, a)
		wantInUse(t, b, `listener "ssh"`, `Machine "zz-first" (ssh)`, "published automatically")
		if hasRoute(f, "default", "aa-second-gw-ssh") || len(published(b)) != 0 {
			t.Fatal("the second Machine must have no route and advertise nothing")
		}
	}
	a.Spec.Access = nil
	tick(t, f, gwCfg, &a, &b) // releases
	tick(t, f, gwCfg, &a, &b) // takes over
	wantReady(t, b)
	if hasRoute(f, "default", "zz-first-gw-ssh") || !hasRoute(f, "default", "aa-second-gw-ssh") {
		t.Fatal("listener not handed over")
	}
}

// The state an earlier version left behind: two routes on one listener. The
// holder is the one Setura serves (oldest route, then namespace/name), not the
// oldest Machine; the other route is removed.
func TestSharedListenerExistingRoutesFollowSeturaOrder(t *testing.T) {
	for _, tc := range []struct{ name, tA, tB, loser string }{
		{"older route wins", "2026-01-02T00:00:00Z", "2026-01-01T00:00:00Z", "a"},
		{"tie goes to namespace/name", "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z", "b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := acceptingAPI()
			gatewayWith(f, "TCP", "ssh", "other")
			a, b := vm("default", "a", 1, ssh), vm("default", "b", 2, ssh)
			// Give each its own listener first, then force both onto "ssh".
			b.Spec.Access.Gateway = &model.GatewayAccessSpec{SSH: true, SSHListener: "other"}
			tick(t, f, gwCfg, &a, &b)
			b.Spec.Access.Gateway = &model.GatewayAccessSpec{SSH: true}
			for n, ts := range map[string]string{"a": tc.tA, "b": tc.tB} {
				r := f.objs[routesPrefix+"default/tcproutes/"+n+"-gw-ssh"]
				r["metadata"].(map[string]any)["creationTimestamp"] = ts
				r["spec"].(map[string]any)["parentRefs"] = []any{map[string]any{"name": "edge", "namespace": "gw", "sectionName": "ssh"}}
			}
			tick(t, f, gwCfg, &a, &b)
			lose, win := a, b
			if tc.loser == "b" {
				lose, win = b, a
			}
			wantInUse(t, lose)
			wantReady(t, win)
			if hasRoute(f, "default", tc.loser+"-gw-ssh") || len(published(lose)) != 0 {
				t.Fatal("loser kept its route or address")
			}
		})
	}
}

// An older route that moves onto a listener keeps its age, so Setura would
// serve it: it must not be moved there.
func TestSharedListenerOlderRouteCannotMoveOntoTakenListener(t *testing.T) {
	f := acceptingAPI()
	gatewayWith(f, "TCP", "ssh", "other")
	a := vm("default", "a", 1, model.GatewayAccessSpec{SSH: true, SSHListener: "other"})
	b := vm("default", "b", 2, ssh)
	tick(t, f, gwCfg, &a, &b)
	a.Spec.Access.Gateway = &model.GatewayAccessSpec{SSH: true, SSHListener: "ssh"}
	tick(t, f, gwCfg, &a, &b)
	wantInUse(t, a)
	wantReady(t, b)
	if hasRoute(f, "default", "a-gw-ssh") {
		t.Fatal("a's route must be gone")
	}
}

func TestSharedListenerSameMachineSSHAndRDP(t *testing.T) {
	f := acceptingAPI()
	gatewayWith(f, "TCP", "one")
	m := vm("default", "vm1", 1, model.GatewayAccessSpec{SSH: true, RDP: true, SSHListener: "one", RDPListener: "one"})
	tick(t, f, gwCfg, &m)
	tick(t, f, gwCfg, &m)
	wantInUse(t, m, "rdp:", "this Machine's ssh route")
	if got := published(m); len(got) != 1 || got[0] != "ssh" || hasRoute(f, "default", "vm1-gw-rdp") {
		t.Fatalf("want only ssh, got %v", got)
	}
}

func TestSharedListenerAcrossNamespacesDoesNotNameTheOther(t *testing.T) {
	f := acceptingAPI()
	gatewayWith(f, "TCP", "ssh")
	a, b := vm("secret-tenant", "secret-vm", 1, ssh), vm("team-b", "vm", 2, ssh)
	tick(t, f, gwCfg, &a, &b)
	tick(t, f, gwCfg, &a, &b)
	wantReady(t, a)
	wantInUse(t, b, "a route in another namespace")
	if c, _ := model.FindCondition(b.Status.Conditions, model.ConditionGatewayReady); strings.Contains(c.Message, "secret") {
		t.Fatalf("leaks the other tenant: %q", c.Message)
	}
}

func foreignRoute(f *fakeAPI, ns, created string, parent map[string]any) {
	f.objs[routesPrefix+ns+"/tcproutes/theirs"] = map[string]any{
		"metadata": map[string]any{"name": "theirs", "namespace": ns, "creationTimestamp": created},
		"spec": map[string]any{"parentRefs": []any{parent},
			"rules": []any{map[string]any{"backendRefs": []any{map[string]any{"name": "x", "port": 22}}}}},
	}
}

func TestSharedListenerForeignRoute(t *testing.T) {
	for name, parent := range map[string]map[string]any{
		"sectionName": {"name": "edge", "namespace": "gw", "sectionName": "ssh"},
		"no section":  {"name": "edge", "namespace": "gw"},
		"by port":     {"name": "edge", "namespace": "gw", "port": 2000},
	} {
		t.Run(name, func(t *testing.T) {
			f := acceptingAPI()
			gatewayWith(f, "TCP", "ssh")
			foreignRoute(f, "default", "2020-01-01T00:00:00Z", parent)
			m := vm("default", "vm1", 1, ssh)
			tick(t, f, gwCfg, &m)
			wantInUse(t, m, `TCPRoute "theirs"`)
			if hasRoute(f, "default", "vm1-gw-ssh") || !hasRoute(f, "default", "theirs") {
				t.Fatal("wrong routes")
			}
			delete(f.objs, routesPrefix+"default/tcproutes/theirs")
			tick(t, f, gwCfg, &m)
			wantReady(t, m)
			// A newer foreign route does not take the listener from us.
			foreignRoute(f, "default", "2030-01-01T00:00:00Z", parent)
			tick(t, f, gwCfg, &m)
			wantReady(t, m)
		})
	}
}

// Routes that cannot attach must not block anyone.
func TestSharedListenerIgnoresRoutesThatCannotAttach(t *testing.T) {
	f := acceptingAPI()
	gatewayWith(f, "TCP", "ssh")
	f.objs["/apis/gateway.networking.k8s.io/v1/namespaces/gw/gateways/edge"]["spec"] = map[string]any{"listeners": []any{map[string]any{
		"name": "ssh", "port": 2000, "protocol": "TCP",
		"allowedRoutes": map[string]any{"namespaces": map[string]any{"from": "Selector",
			"selector": map[string]any{"matchLabels": map[string]any{"kubernetes.io/metadata.name": "default"}}}},
	}}}
	foreignRoute(f, "intruder", "2020-01-01T00:00:00Z", map[string]any{"name": "edge", "namespace": "gw", "sectionName": "ssh"})
	m := vm("default", "vm1", 1, ssh)
	tick(t, f, gwCfg, &m)
	wantReady(t, m)
}

func TestSharedListenerChartDefaultAndManagedReservation(t *testing.T) {
	f := acceptingAPI()
	managedGateway(f, true)
	cfg := gwCfg
	cfg.ManageListeners = true
	a := vm("default", "owner", 2, ssh)
	// Older than the listener's owner, naming its managed listener.
	b := vm("default", "squatter", 1, model.GatewayAccessSpec{SSH: true, SSHListener: managedListenerName("default", "owner", "ssh")})
	tick(t, f, cfg, &b, &a)
	wantInUse(t, b, `Machine "owner" (ssh)`)
	if hasRoute(f, "default", "squatter-gw-ssh") || !hasRoute(f, "default", "owner-gw-ssh") {
		t.Fatal("managed listener must go to the Machine it was made for")
	}
}

func TestSharedTLSListenerByHostname(t *testing.T) {
	f := newFakeAPI()
	gatewayWith(f, "TLS", "rdp")
	cfg := gwCfg
	cfg.RouteKind, cfg.RDPListener = "TLSRoute", "rdp"
	rdp := func(host string) model.GatewayAccessSpec {
		return model.GatewayAccessSpec{RDP: true, Hostname: host}
	}
	a := vm("default", "a", 1, rdp("a.example.test"))
	b := vm("default", "b", 2, rdp("b.example.test"))
	c := vm("default", "c", 3, rdp("A.example.test"))
	tick(t, f, cfg, &a, &b, &c)
	tick(t, f, cfg, &a, &b, &c)
	for name, want := range map[string]bool{"a": true, "b": true, "c": false} {
		if _, ok := f.objs[routesPrefix+"default/tlsroutes/"+name+"-gw-rdp"]; ok != want {
			t.Fatalf("route of %s: exists=%v, want %v", name, ok, want)
		}
	}
	wantInUse(t, c, `hostname "a.example.test"`, "distinct spec.access.gateway.hostname")
}

func TestSharedListenerUnknownOwnershipFailsClosed(t *testing.T) {
	f := acceptingAPI()
	gatewayWith(f, "TCP", "ssh")
	f.listFails = true
	m := vm("default", "vm1", 1, ssh)
	tick(t, f, gwCfg, &m)
	c, _ := model.FindCondition(m.Status.Conditions, model.ConditionGatewayReady)
	if c.Status != "False" || c.Reason != model.ReasonGatewayReconcileErr || hasRoute(f, "default", "vm1-gw-ssh") {
		t.Fatalf("got %+v", c)
	}
}

// A Machine that cannot publish yet does not hold the listener.
func TestSharedListenerNotReadyMachineDoesNotHold(t *testing.T) {
	f := acceptingAPI()
	gatewayWith(f, "TCP", "ssh")
	a, b := vm("default", "a", 1, ssh), vm("default", "b", 2, ssh)
	a.Spec.Network.Forwards = nil
	tick(t, f, gwCfg, &a, &b)
	wantReady(t, b)
}

// A route left behind while its Machine could not publish (nothing in status)
// is still removed when access is withdrawn, so it cannot hold the listener.
func TestSharedListenerOrphanRouteRemoved(t *testing.T) {
	f := acceptingAPI()
	gatewayWith(f, "TCP", "ssh")
	a, b := vm("default", "a", 1, ssh), vm("default", "b", 2, ssh)
	tick(t, f, gwCfg, &a)
	a.Status.Access, a.Spec.Access = nil, nil
	tick(t, f, gwCfg, &a, &b)
	tick(t, f, gwCfg, &a, &b)
	wantReady(t, b)
}

func TestWebhookRejectsTakenListener(t *testing.T) {
	f := acceptingAPI()
	gatewayWith(f, "TCP", "ssh", "free")
	a := vm("other", "secret-vm", 1, ssh)
	tick(t, f, gwCfg, &a)
	c := gwController(t, f, gwCfg)

	if msg := c.checkGatewayListeners(context.Background(), vm("default", "b", 2, ssh)); !strings.Contains(msg, "another namespace") || strings.Contains(msg, "secret") {
		t.Fatalf("msg %q", msg)
	}
	for name, m := range map[string]model.Machine{
		"free listener": vm("default", "b", 2, model.GatewayAccessSpec{SSH: true, SSHListener: "free"}),
		"the owner":     a,
	} {
		if msg := c.checkGatewayListeners(context.Background(), m); msg != "" {
			t.Fatalf("%s: %s", name, msg)
		}
	}
	both := vm("default", "b", 2, model.GatewayAccessSpec{SSH: true, RDP: true, SSHListener: "free", RDPListener: "free"})
	if msg := c.checkGatewayListeners(context.Background(), both); !strings.Contains(msg, "this Machine's ssh route") {
		t.Fatalf("msg %q", msg)
	}
	f.listFails = true
	if msg := c.checkGatewayListeners(context.Background(), vm("default", "b", 2, ssh)); msg != "" {
		t.Fatalf("must allow when it cannot tell: %q", msg)
	}
	f.listFails = false

	// Through the handler: create is denied; an unrelated update is not.
	req := func(op string, oldM, newM model.Machine) admission.Decision {
		r, _ := http.NewRequest(http.MethodPost, "/validate-machine", nil)
		ar := &admission.Request{Operation: op, Namespace: "default", Object: mustJSON(t, newM), OldObject: mustJSON(t, oldM)}
		ar.Resource.Resource = "machines"
		return c.validateMachine(r, ar)
	}
	b := vm("default", "b", 2, ssh)
	if d := req(admission.OperationUpdate, vm("default", "b", 2, model.GatewayAccessSpec{}), b); d.Allowed {
		t.Fatal("update adding a taken listener must be denied")
	}
	if d := req(admission.OperationUpdate, b, b); !d.Allowed {
		t.Fatalf("unchanged request must pass: %+v", d)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A route without sectionName sits on every listener, including ones other
// routes hold.
func TestSharedListenerRouteWithoutSectionName(t *testing.T) {
	f := acceptingAPI()
	gatewayWith(f, "TCP", "ssh", "rdp")
	m := vm("default", "vm1", 1, model.GatewayAccessSpec{SSH: true, RDP: true})
	tick(t, f, gwCfg, &m) // gwCfg has no default rdp listener
	wantInUse(t, m, `listener "ssh"`, "spec.access.gateway.rdpListener")
	if hasRoute(f, "default", "vm1-gw-rdp") {
		t.Fatal("rdp route must not exist")
	}
}

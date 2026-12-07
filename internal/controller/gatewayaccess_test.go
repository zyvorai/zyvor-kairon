// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// fakeAPI is a tiny in-memory API server: collections accept POST, objects
// GET/PUT/PATCH(merge)/DELETE, Machine patches are recorded.
type fakeAPI struct {
	mu          sync.Mutex
	objs        map[string]map[string]any
	gwServed    bool
	machinePat  map[string]map[string]any // path -> merged patch body
	routeStatus map[string]any            // injected into created routes
	clock       int                       // creationTimestamp of the next POST
	listFails   bool                      // route list is forbidden
}

func newFakeAPI() *fakeAPI {
	return &fakeAPI{objs: map[string]map[string]any{}, machinePat: map[string]map[string]any{}, gwServed: true}
}

func merge(dst, src map[string]any) {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				merge(dm, sm)
				continue
			}
		}
		dst[k] = v
	}
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := r.URL.Path
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	switch {
	case path == "/apis/gateway.networking.k8s.io/v1alpha2":
		if !f.gwServed {
			http.Error(w, "nf", http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"resources": []any{map[string]any{"name": "tcproutes"}, map[string]any{"name": "tlsroutes"}}})
	case r.Method == http.MethodGet && (path == "/apis/gateway.networking.k8s.io/v1alpha2/tcproutes" || path == "/apis/gateway.networking.k8s.io/v1alpha2/tlsroutes"):
		if f.listFails {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		items := []any{}
		for p, o := range f.objs {
			if strings.Contains(p, path[strings.LastIndex(path, "/"):]+"/") {
				items = append(items, o)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	case strings.Contains(path, "/machines/"):
		if f.machinePat[path] == nil {
			f.machinePat[path] = map[string]any{}
		}
		merge(f.machinePat[path], body)
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPost:
		name := body["metadata"].(map[string]any)["name"].(string)
		body["metadata"].(map[string]any)["uid"] = "uid-" + name
		f.clock++
		body["metadata"].(map[string]any)["creationTimestamp"] = time.Date(2026, 1, 1, 0, 0, f.clock, 0, time.UTC).Format(time.RFC3339)
		if f.routeStatus != nil && strings.Contains(path, "tcproutes") {
			body["status"] = f.routeStatus
		}
		f.objs[path+"/"+name] = body
		_ = json.NewEncoder(w).Encode(body)
	case r.Method == http.MethodGet:
		o, ok := f.objs[path]
		if !ok {
			http.Error(w, "nf", http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(o)
	case r.Method == http.MethodPatch:
		o, ok := f.objs[path]
		if !ok {
			http.Error(w, "nf", http.StatusNotFound)
			return
		}
		merge(o, body)
		if sp, ok := body["spec"].(map[string]any); ok {
			for k, v := range sp {
				o["spec"].(map[string]any)[k] = v // arrays replace
			}
		}
	case r.Method == http.MethodPut:
		f.objs[path] = body
		_ = json.NewEncoder(w).Encode(body)
	case r.Method == http.MethodDelete:
		delete(f.objs, path)
	}
}

func (f *fakeAPI) statusPatch(ns, name string) map[string]any {
	p := f.machinePat["/apis/kairon.zyvor.dev/v1/namespaces/"+ns+"/machines/"+name+"/status"]
	if p == nil {
		return nil
	}
	return p["status"].(map[string]any)
}

func gwController(t *testing.T, f *fakeAPI, cfg MachineGateway) *Controller {
	t.Helper()
	s := httptest.NewServer(f)
	t.Cleanup(s.Close)
	kc, err := kube.New(s.URL, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	kc.HTTP = s.Client()
	return &Controller{Kube: kc, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), MachineGateway: cfg}
}

func accessMachine(g *model.GatewayAccessSpec, forwards ...model.PortForward) model.Machine {
	return model.Machine{
		Metadata: model.ObjectMeta{Name: "vm1", Namespace: "default", UID: "m-uid"},
		Spec:     model.MachineSpec{NodeName: "n1", Access: &model.AccessSpec{Gateway: g}, Network: model.NetworkSpec{Forwards: forwards}},
		Status:   model.MachineStatus{Phase: "Running", NodeName: "n1", RuntimeID: "r"},
	}
}

func testNodes() []model.Node {
	n := model.Node{Metadata: model.ObjectMeta{Name: "n1"}}
	n.Status.Addresses = []model.NodeAddress{{Type: "InternalIP", Address: "10.0.0.5"}}
	return []model.Node{n}
}

var gwCfg = MachineGateway{Enabled: true, ParentName: "edge", ParentNamespace: "gw", SSHListener: "ssh"}

func condOf(st map[string]any, typ string) map[string]any {
	for _, c := range st["conditions"].([]any) {
		if c.(map[string]any)["type"] == typ {
			return c.(map[string]any)
		}
	}
	return nil
}

func TestGatewayAccessCreatesServiceSliceAndRoute(t *testing.T) {
	f := newFakeAPI()
	f.routeStatus = map[string]any{"parents": []any{map[string]any{
		"parentRef":  map[string]any{"name": "edge"},
		"conditions": []any{map[string]any{"type": "Accepted", "status": "True"}},
	}}}
	f.objs["/apis/gateway.networking.k8s.io/v1/namespaces/gw/gateways/edge"] = map[string]any{
		"spec":   map[string]any{"listeners": []any{map[string]any{"name": "ssh", "port": 2222}}},
		"status": map[string]any{"addresses": []any{map[string]any{"value": "203.0.113.7"}}},
	}
	c := gwController(t, f, gwCfg)
	m := accessMachine(&model.GatewayAccessSpec{SSH: true, Hostname: "vm1.example.test"}, model.PortForward{HostPort: 20022, GuestPort: 22})
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())

	svc := f.objs["/api/v1/namespaces/default/services/vm1-gw-ssh"]
	if svc == nil {
		t.Fatalf("no service: %v", f.objs)
	}
	owner := svc["metadata"].(map[string]any)["ownerReferences"].([]any)[0].(map[string]any)
	if owner["kind"] != "Machine" || owner["uid"] != "m-uid" {
		t.Fatalf("owner=%v", owner)
	}
	if svc["spec"].(map[string]any)["selector"] != nil {
		t.Fatal("service must be selector-less")
	}
	if _, ok := svc["metadata"].(map[string]any)["labels"].(map[string]any)[kube.LabelExposeMachine]; ok {
		t.Fatal("must not carry the expose label (that controller would repoint it at the guest IP)")
	}
	sl := f.objs["/apis/discovery.k8s.io/v1/namespaces/default/endpointslices/vm1-gw-ssh-kairon"]
	ep := sl["endpoints"].([]any)[0].(map[string]any)
	if ep["addresses"].([]any)[0] != "10.0.0.5" || ep["conditions"].(map[string]any)["ready"] != true {
		t.Fatalf("endpoint=%v", ep)
	}
	if sl["ports"].([]any)[0].(map[string]any)["port"].(float64) != 20022 {
		t.Fatalf("slice ports=%v", sl["ports"])
	}
	route := f.objs["/apis/gateway.networking.k8s.io/v1alpha2/namespaces/default/tcproutes/vm1-gw-ssh"]
	pr := route["spec"].(map[string]any)["parentRefs"].([]any)[0].(map[string]any)
	if pr["name"] != "edge" || pr["namespace"] != "gw" || pr["sectionName"] != "ssh" {
		t.Fatalf("parentRef=%v", pr)
	}
	st := f.statusPatch("default", "vm1")
	if c := condOf(st, "GatewayReady"); c["status"] != "True" {
		t.Fatalf("cond=%v", c)
	}
	e := st["access"].(map[string]any)["gateway"].([]any)[0].(map[string]any)
	if e["address"] != "203.0.113.7" || e["port"].(float64) != 2222 || e["hostname"] != "vm1.example.test" || e["hostPort"].(float64) != 20022 {
		t.Fatalf("access=%v", e)
	}
}

func TestGatewayAccessCRDsMissingIsConditionNotCrash(t *testing.T) {
	f := newFakeAPI()
	f.gwServed = false
	c := gwController(t, f, gwCfg)
	m := accessMachine(&model.GatewayAccessSpec{SSH: true}, model.PortForward{HostPort: 20022, GuestPort: 22})
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	cd := condOf(f.statusPatch("default", "vm1"), "GatewayReady")
	if cd["status"] != "False" || cd["reason"] != "GatewayAPINotInstalled" {
		t.Fatalf("cond=%v", cd)
	}
	for p := range f.objs {
		if strings.Contains(p, "services") || strings.Contains(p, "routes") {
			t.Fatalf("created %s without Gateway API", p)
		}
	}
}

func TestGatewayAccessDisabledDoesNothingButReports(t *testing.T) {
	f := newFakeAPI()
	c := gwController(t, f, MachineGateway{})
	m := accessMachine(&model.GatewayAccessSpec{SSH: true})
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	if cd := condOf(f.statusPatch("default", "vm1"), "GatewayReady"); cd["reason"] != "MachineGatewayDisabled" {
		t.Fatalf("cond=%v", cd)
	}
	if len(f.objs) != 0 {
		t.Fatalf("disabled feature wrote %v", f.objs)
	}
}

func TestGatewayAccessNoAccessRequestNoWrites(t *testing.T) {
	f := newFakeAPI()
	c := gwController(t, f, gwCfg)
	m := accessMachine(nil)
	m.Spec.Access = nil
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	if len(f.objs) != 0 || len(f.machinePat) != 0 {
		t.Fatalf("unexpected writes %v %v", f.objs, f.machinePat)
	}
}

func TestGatewayAccessMissingForwardExplainsFix(t *testing.T) {
	f := newFakeAPI()
	c := gwController(t, f, gwCfg)
	m := accessMachine(&model.GatewayAccessSpec{SSH: true})
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	cd := condOf(f.statusPatch("default", "vm1"), "GatewayReady")
	if cd["reason"] != "ForwardMissing" || !strings.Contains(cd["message"].(string), "guestPort: 22") {
		t.Fatalf("cond=%v", cd)
	}
	if len(f.objs) != 0 {
		t.Fatalf("created objects without a forward: %v", f.objs)
	}
}

func TestGatewayAccessAutoForwardPicksFreePort(t *testing.T) {
	f := newFakeAPI()
	cfg := gwCfg
	cfg.AutoForwardMin, cfg.AutoForwardMax = 20000, 20010
	c := gwController(t, f, cfg)
	m := accessMachine(&model.GatewayAccessSpec{SSH: true, AutoForward: true})
	other := accessMachine(nil)
	other.Metadata.Name = "other"
	other.Spec.Access = nil
	other.Spec.Network.Forwards = []model.PortForward{{HostPort: 20000, GuestPort: 80}}
	c.reconcileMachineAccess(context.Background(), []model.Machine{m, other}, testNodes())
	p := f.machinePat["/apis/kairon.zyvor.dev/v1/namespaces/default/machines/vm1"]
	fw := p["spec"].(map[string]any)["network"].(map[string]any)["forwards"].([]any)
	if len(fw) != 1 || fw[0].(map[string]any)["hostPort"].(float64) != 20001 || fw[0].(map[string]any)["guestPort"].(float64) != 22 {
		t.Fatalf("forwards=%v", fw)
	}
	// Route is created against the new port; not Ready until a Gateway accepts it.
	if cd := condOf(f.statusPatch("default", "vm1"), "GatewayReady"); cd["reason"] != "RoutePending" {
		t.Fatalf("cond=%v", cd)
	}
}

func TestGatewayAccessRejectedRoute(t *testing.T) {
	f := newFakeAPI()
	f.routeStatus = map[string]any{"parents": []any{map[string]any{
		"parentRef":  map[string]any{"name": "edge"},
		"conditions": []any{map[string]any{"type": "Accepted", "status": "False", "reason": "NotAllowedByListeners", "message": "no"}},
	}}}
	c := gwController(t, f, gwCfg)
	m := accessMachine(&model.GatewayAccessSpec{SSH: true}, model.PortForward{HostPort: 20022, GuestPort: 22})
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	cd := condOf(f.statusPatch("default", "vm1"), "GatewayReady")
	if cd["reason"] != "RouteNotAccepted" || !strings.Contains(cd["message"].(string), "NotAllowedByListeners") {
		t.Fatalf("cond=%v", cd)
	}
}

func TestGatewayAccessRepointsWhenForwardChangesAndCleansUpWhenRemoved(t *testing.T) {
	f := newFakeAPI()
	c := gwController(t, f, gwCfg)
	m := accessMachine(&model.GatewayAccessSpec{SSH: true}, model.PortForward{HostPort: 20022, GuestPort: 22})
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	m.Spec.Network.Forwards[0].HostPort = 20033
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	svc := f.objs["/api/v1/namespaces/default/services/vm1-gw-ssh"]
	if tp := svc["spec"].(map[string]any)["ports"].([]any)[0].(map[string]any)["targetPort"].(float64); tp != 20033 {
		t.Fatalf("targetPort=%v", tp)
	}
	sl := f.objs["/apis/discovery.k8s.io/v1/namespaces/default/endpointslices/vm1-gw-ssh-kairon"]
	if sl["ports"].([]any)[0].(map[string]any)["port"].(float64) != 20033 {
		t.Fatal("slice not repointed")
	}

	// Request withdrawn: status still lists ssh, so objects are removed.
	m.Spec.Access = nil
	m.Status.Access = &model.AccessStatus{Gateway: []model.GatewayEndpointStatus{{Protocol: "ssh"}}}
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	for p := range f.objs {
		if strings.Contains(p, "vm1-gw-ssh") && !strings.Contains(p, "endpointslices") {
			t.Fatalf("%s not deleted", p)
		}
	}
}

func TestForwardsPendingCondition(t *testing.T) {
	m := accessMachine(nil, model.PortForward{HostPort: 20022, GuestPort: 22})
	m.Spec.Access = nil
	if _, ok := forwardsPendingCondition(m); ok {
		t.Fatal("unrecorded runtimes must not be judged")
	}
	m.Status.AppliedForwardsRecorded = true
	if c, ok := forwardsPendingCondition(m); !ok || c.Status != "True" {
		t.Fatalf("want pending, got %v %v", c, ok)
	}
	m.Status.AppliedForwards = []model.PortForward{{HostPort: 20022, GuestPort: 22, Protocol: "tcp"}}
	if _, ok := forwardsPendingCondition(m); ok {
		t.Fatal("tcp default must equal explicit tcp")
	}

	f := newFakeAPI()
	c := gwController(t, f, MachineGateway{})
	m.Status.AppliedForwards = nil
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	if cd := condOf(f.statusPatch("default", "vm1"), "ForwardsPending"); cd == nil || cd["status"] != "True" {
		t.Fatalf("cond=%v", cd)
	}
}

const gwPath = "/apis/gateway.networking.k8s.io/v1/namespaces/gw/gateways/edge"

func managedGateway(f *fakeAPI, annotated bool, listeners ...any) {
	meta := map[string]any{"resourceVersion": "7"}
	if annotated {
		meta["annotations"] = map[string]any{AnnotationManageListeners: "true"}
	}
	f.objs[gwPath] = map[string]any{"metadata": meta, "spec": map[string]any{"listeners": listeners}}
}

func listenerNames(f *fakeAPI) map[string]float64 {
	out := map[string]float64{}
	for _, l := range f.objs[gwPath]["spec"].(map[string]any)["listeners"].([]any) {
		lm := l.(map[string]any)
		out[lm["name"].(string)] = lm["port"].(float64)
	}
	return out
}

func TestManagedListenerAllocatedAndGarbageCollected(t *testing.T) {
	f := newFakeAPI()
	foreign := map[string]any{"name": "web", "port": float64(30000), "protocol": "TCP"}
	managedGateway(f, true, foreign)
	cfg := gwCfg
	cfg.ManageListeners, cfg.ListenerPortMin, cfg.ListenerPortMax = true, 30000, 30010
	c := gwController(t, f, cfg)
	m := accessMachine(&model.GatewayAccessSpec{SSH: true}, model.PortForward{HostPort: 20022, GuestPort: 22})
	m2 := m
	m2.Metadata.Name = "vm2"
	c.reconcileMachineAccess(context.Background(), []model.Machine{m, m2}, testNodes())

	got := listenerNames(f)
	if got["web"] != 30000 || got["kairon-default-vm1-ssh"] != 30001 || got["kairon-default-vm2-ssh"] != 30002 {
		t.Fatalf("listeners=%v", got)
	}
	l := f.objs[gwPath]["spec"].(map[string]any)["listeners"].([]any)[1].(map[string]any)
	sel := l["allowedRoutes"].(map[string]any)["namespaces"].(map[string]any)["selector"].(map[string]any)["matchLabels"].(map[string]any)
	if sel["kubernetes.io/metadata.name"] != "default" {
		t.Fatalf("allowedRoutes=%v", l["allowedRoutes"])
	}
	route := f.objs["/apis/gateway.networking.k8s.io/v1alpha2/namespaces/default/tcproutes/vm1-gw-ssh"]
	if sn := route["spec"].(map[string]any)["parentRefs"].([]any)[0].(map[string]any)["sectionName"]; sn != "kairon-default-vm1-ssh" {
		t.Fatalf("sectionName=%v", sn)
	}
	e := f.statusPatch("default", "vm1")["access"].(map[string]any)["gateway"].([]any)[0].(map[string]any)
	if e["port"].(float64) != 30001 || e["managed"] != true || e["listener"] != "kairon-default-vm1-ssh" {
		t.Fatalf("status=%v", e)
	}

	// vm2 withdrawn (deleted or request removed): only its listener goes.
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	got = listenerNames(f)
	if len(got) != 2 || got["web"] != 30000 || got["kairon-default-vm1-ssh"] != 30001 {
		t.Fatalf("after withdraw: %v", got)
	}
	// Everything withdrawn: our listeners all go, the foreign one never does.
	m.Spec.Access = nil
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	if got = listenerNames(f); len(got) != 1 || got["web"] != 30000 {
		t.Fatalf("after full withdraw: %v", got)
	}
}

func TestManagedListenerRefusesUnannotatedGateway(t *testing.T) {
	f := newFakeAPI()
	managedGateway(f, false)
	cfg := gwCfg
	cfg.ManageListeners = true
	c := gwController(t, f, cfg)
	m := accessMachine(&model.GatewayAccessSpec{SSH: true}, model.PortForward{HostPort: 20022, GuestPort: 22})
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	if cd := condOf(f.statusPatch("default", "vm1"), "GatewayReady"); cd["reason"] != "GatewayNotManaged" {
		t.Fatalf("cond=%v", cd)
	}
	if len(listenerNames(f)) != 0 {
		t.Fatal("edited a Gateway that is not ours")
	}
}

func TestManagedListenerExplicitListenerIsNotAllocated(t *testing.T) {
	f := newFakeAPI()
	managedGateway(f, true)
	cfg := gwCfg
	cfg.ManageListeners = true
	c := gwController(t, f, cfg)
	m := accessMachine(&model.GatewayAccessSpec{SSH: true, SSHListener: "mine"}, model.PortForward{HostPort: 20022, GuestPort: 22})
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	if len(listenerNames(f)) != 0 {
		t.Fatalf("allocated despite an explicit listener: %v", listenerNames(f))
	}
}

func TestTLSRouteRejectedForSSH(t *testing.T) {
	f := newFakeAPI()
	cfg := gwCfg
	cfg.RouteKind = "TLSRoute"
	c := gwController(t, f, cfg)
	m := accessMachine(&model.GatewayAccessSpec{SSH: true, Hostname: "a.example"}, model.PortForward{HostPort: 20022, GuestPort: 22})
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	cd := condOf(f.statusPatch("default", "vm1"), "GatewayReady")
	if cd["reason"] != "RouteKindUnsupported" {
		t.Fatalf("cond=%v", cd)
	}
	if len(f.objs) != 0 {
		t.Fatalf("created %v", f.objs)
	}
}

func TestTLSRouteStillServesRDP(t *testing.T) {
	f := newFakeAPI()
	cfg := gwCfg
	cfg.RouteKind, cfg.RDPListener = "TLSRoute", "tls"
	c := gwController(t, f, cfg)
	m := accessMachine(&model.GatewayAccessSpec{RDP: true, Hostname: "a.example"}, model.PortForward{HostPort: 23389, GuestPort: 3389})
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	r := f.objs["/apis/gateway.networking.k8s.io/v1alpha2/namespaces/default/tlsroutes/vm1-gw-rdp"]
	if r == nil || r["spec"].(map[string]any)["hostnames"].([]any)[0] != "a.example" {
		t.Fatalf("route=%v", r)
	}
}

func TestGatewayAccessBridgedUsesGuestIP(t *testing.T) {
	f := newFakeAPI()
	c := gwController(t, f, gwCfg)
	m := accessMachine(&model.GatewayAccessSpec{SSH: true, RDP: true, RDPListener: "rdp"})
	m.Spec.Network.Mode = "macvtap"
	m.Status.GuestIPs = []string{"169.254.1.1", "192.168.5.9"}
	m.Status.GuestIP = "169.254.1.1"
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	for proto, port := range map[string]float64{"ssh": 22, "rdp": 3389} {
		sl := f.objs["/apis/discovery.k8s.io/v1/namespaces/default/endpointslices/vm1-gw-"+proto+"-kairon"]
		if sl == nil {
			t.Fatalf("no slice for %s (forward is not needed for bridged guests)", proto)
		}
		ep := sl["endpoints"].([]any)[0].(map[string]any)
		if ep["addresses"].([]any)[0] != "192.168.5.9" || sl["ports"].([]any)[0].(map[string]any)["port"].(float64) != port {
			t.Fatalf("%s slice=%v", proto, sl)
		}
	}
	svc := f.objs["/api/v1/namespaces/default/services/vm1-gw-ssh"]
	if svc["spec"].(map[string]any)["ports"].([]any)[0].(map[string]any)["targetPort"].(float64) != 22 {
		t.Fatal("targetPort must be the guest port")
	}
	e := f.statusPatch("default", "vm1")["access"].(map[string]any)["gateway"].([]any)[0].(map[string]any)
	if e["guestIP"] != "192.168.5.9" || e["nodeIP"] != nil {
		t.Fatalf("status=%v", e)
	}
	// Guest IP moves (restart/migration): the slice follows on the next tick.
	m.Status.GuestIPs = []string{"192.168.5.77"}
	m.Status.GuestIP = "192.168.5.77"
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	sl := f.objs["/apis/discovery.k8s.io/v1/namespaces/default/endpointslices/vm1-gw-ssh-kairon"]
	if sl["endpoints"].([]any)[0].(map[string]any)["addresses"].([]any)[0] != "192.168.5.77" {
		t.Fatal("slice did not follow the guest IP")
	}
}

func TestGatewayAccessBridgedWithoutRoutableGuestIP(t *testing.T) {
	f := newFakeAPI()
	c := gwController(t, f, gwCfg)
	m := accessMachine(&model.GatewayAccessSpec{SSH: true})
	m.Spec.Network.Mode = "tap"
	m.Status.GuestIP = "169.254.1.1"
	c.reconcileMachineAccess(context.Background(), []model.Machine{m}, testNodes())
	if cd := condOf(f.statusPatch("default", "vm1"), "GatewayReady"); cd["reason"] != "GuestAddressUnknown" {
		t.Fatalf("cond=%v", cd)
	}
}

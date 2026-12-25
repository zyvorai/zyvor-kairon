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
	"path"
	"sort"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

type reservationAPI struct {
	pods    map[string]model.Pod
	noOwner bool
}

// sizes renders each placeholder as node:cpu/memory, sorted.
func (f *reservationAPI) sizes() string {
	out := make([]string, 0, len(f.pods))
	for _, p := range f.pods {
		r := p.Spec.Containers[0].Resources.Requests
		out = append(out, p.Spec.NodeName+":"+r["cpu"]+"/"+r["memory"])
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func newReservationController(t *testing.T) (*Controller, *reservationAPI) {
	t.Helper()
	f := &reservationAPI{pods: map[string]model.Pod{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/configmaps/"+ReservationOwnerName) && !f.noOwner:
			_, _ = w.Write([]byte(`{"metadata":{"name":"kairon-reservations","uid":"owner-uid"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pods"):
			list := make([]model.Pod, 0, len(f.pods))
			for _, p := range f.pods {
				list = append(list, p)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": list})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pods"):
			var p model.Pod
			_ = json.NewDecoder(r.Body).Decode(&p)
			p.Status.Phase = "Running"
			f.pods[p.Metadata.Name] = p
		case r.Method == http.MethodDelete:
			delete(f.pods, path.Base(r.URL.Path))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/events"):
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	kc, err := kube.New(srv.URL, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	kc.HTTP = srv.Client()
	return &Controller{Kube: kc, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Reservation: CapacityReservation{Enabled: true, Namespace: "kairon-system"}}, f
}

func reserveNodes(cordoned bool) []model.Node {
	a, b := maintNode("a", nil), maintNode("b", nil)
	a.Status.Allocatable = map[string]string{"cpu": "8", "memory": "16Gi"}
	b.Status.Allocatable = map[string]string{"cpu": "8", "memory": "16Gi"}
	a.Spec.Unschedulable = cordoned
	return []model.Node{a, b}
}

func sized(name, node, cpu, mem string) model.Machine {
	m := maintMachine(name, node)
	m.Spec.Resources = model.ResourceSpec{CPU: cpu, Memory: mem}
	return m
}

func (c *Controller) reserveTick(nodes []model.Node, migrations []model.MachineMigration, machines ...model.Machine) {
	c.reconcileCapacityReservations(context.Background(), machines, nodes, migrations, nil)
}

func TestReservationFollowsTheMachine(t *testing.T) {
	c, f := newReservationController(t)
	nodes := reserveNodes(false)
	m := sized("vm", "a", "2", "4Gi")
	c.reserveTick(nodes, nil, m)
	c.reserveTick(nodes, nil, m)
	if got := f.sizes(); got != "a:2000m/4096Mi" {
		t.Fatalf("created %q", got)
	}
	for _, p := range f.pods {
		if p.Metadata.Namespace != "kairon-system" || p.Metadata.Labels[model.LabelCapacityReservation] == "" {
			t.Fatalf("placeholder metadata %+v", p.Metadata)
		}
	}

	// Grow: top up. Shrink: replace, one pass apart.
	m.Spec.Resources.CPU = "3"
	c.reserveTick(nodes, nil, m)
	if got := f.sizes(); got != "a:1000m/ a:2000m/4096Mi" {
		t.Fatalf("after grow %q", got)
	}
	m.Spec.Resources.CPU = "1"
	c.reserveTick(nodes, nil, m)
	c.reserveTick(nodes, nil, m)
	if got := f.sizes(); got != "a:1000m/4096Mi" {
		t.Fatalf("after shrink %q", got)
	}

	// Stopping keeps it until the VM is gone.
	m.Spec.PowerState = "Stopped"
	m.Status.RuntimeID, m.Status.Phase = "r1", "Running"
	c.reserveTick(nodes, nil, m)
	if len(f.pods) != 1 {
		t.Fatalf("released while the VM still runs: %q", f.sizes())
	}
	m.Status.Phase = "Stopped"
	c.reserveTick(nodes, nil, m)
	if len(f.pods) != 0 {
		t.Fatalf("stopped Machine still reserved: %q", f.sizes())
	}
}

func TestReservationOnBothMigrationNodes(t *testing.T) {
	c, f := newReservationController(t)
	m := sized("vm", "a", "2", "4Gi")
	mig := model.MachineMigration{Metadata: model.ObjectMeta{Name: "mig", Namespace: m.Namespace()},
		Spec:   model.MachineMigrationSpec{MachineName: "vm"},
		Status: model.MachineMigrationStatus{Phase: "Running", SourceNode: "a", TargetNode: "b"}}
	c.reserveTick(reserveNodes(false), []model.MachineMigration{mig}, m)
	if got := f.sizes(); got != "a:2000m/4096Mi b:2000m/4096Mi" {
		t.Fatalf("during migration %q", got)
	}
	m.Spec.NodeName = "b"
	mig.Status.Phase = "Succeeded"
	c.reserveTick(reserveNodes(false), []model.MachineMigration{mig}, m)
	if got := f.sizes(); got != "b:2000m/4096Mi" {
		t.Fatalf("after migration %q", got)
	}
}

// An upgrade finds a node already filled twice: reserve what is left, leave
// every Pod and Machine alone, and reserve the rest as room appears.
func TestReservationOnOvercommittedNode(t *testing.T) {
	c, f := newReservationController(t)
	workload := model.Pod{Spec: model.PodSpec{NodeName: "a", Containers: []model.PodContainer{{Name: "c",
		Resources: model.PodResources{Requests: map[string]string{"cpu": "7", "memory": "15Gi"}}}}}}
	c.usage.pods = []model.Pod{workload}
	m := sized("vm", "a", "4", "4Gi")
	c.reserveTick(reserveNodes(false), nil, m)
	if got := f.sizes(); got != "a:1000m/1024Mi" {
		t.Fatalf("clamped %q", got)
	}
	c.reserveTick(reserveNodes(false), nil, m)
	if len(f.pods) != 1 {
		t.Fatalf("no room left, must not add Pods: %q", f.sizes())
	}
	c.usage.pods = nil
	c.reserveTick(reserveNodes(false), nil, m)
	if got := f.sizes(); got != "a:1000m/1024Mi a:3000m/3072Mi" {
		t.Fatalf("top-up %q", got)
	}
}

// Placeholders ask for shared vCPUs divided by the node's CPU ratio, and are
// resized when the ratio changes.
func TestReservationFollowsCPUOvercommit(t *testing.T) {
	c, f := newReservationController(t)
	nodes := reserveNodes(false)
	nodes[0].Metadata.Annotations = map[string]string{model.AnnotationCPUOvercommitRatio: "4"}
	m := sized("vm", "a", "4", "4Gi")
	c.reserveTick(nodes, nil, m)
	if got := f.sizes(); got != "a:1000m/4096Mi" {
		t.Fatalf("at 4:1 %q", got)
	}
	nodes[0].Metadata.Annotations = nil
	c.reserveTick(nodes, nil, m)
	if got := f.sizes(); got != "a:1000m/4096Mi a:3000m/" {
		t.Fatalf("ratio removed %q", got)
	}
}

func TestReservationCordonOwnerAndUnknownPods(t *testing.T) {
	c, f := newReservationController(t)
	m := sized("vm", "a", "2", "4Gi")
	// A drain evicted it: not put back while cordoned.
	c.reserveTick(reserveNodes(true), nil, m)
	if len(f.pods) != 0 {
		t.Fatalf("created on a cordoned node: %q", f.sizes())
	}
	f.noOwner = true
	c.reserveTick(reserveNodes(false), nil, m)
	if len(f.pods) != 0 {
		t.Fatal("created an ownerless placeholder")
	}
	f.noOwner = false
	c.reserveTick(reserveNodes(false), nil, m)
	// Stale ones go even when Pods cannot be listed; nothing new is made.
	c.usage.err = io.ErrUnexpectedEOF
	c.reserveTick(reserveNodes(false), nil, sized("other", "b", "1", "1Gi"))
	if len(f.pods) != 0 {
		t.Fatalf("got %q", f.sizes())
	}
}

// Without the Pod list nothing new may be placed.
func TestReconcileRefusesPlacementWhenPodsCannotBeListed(t *testing.T) {
	var message string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{{Metadata: model.ObjectMeta{Name: "db", Namespace: "prod"}, Spec: model.MachineSpec{PowerState: "Running"}}}})
		case r.URL.Path == "/api/v1/nodes":
			_ = json.NewEncoder(w).Encode(model.NodeList{Items: []model.Node{maintNode("a", nil)}})
		case r.URL.Path == "/api/v1/pods":
			http.Error(w, "forbidden", http.StatusForbidden)
		case r.Method == http.MethodPatch:
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), `"nodeName"`) {
				t.Errorf("placed anyway: %s", body)
			}
			message += string(body)
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	kc, _ := kube.New(srv.URL, "", "", false)
	kc.HTTP = srv.Client()
	ctl := &Controller{Kube: kc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := ctl.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(message, "cannot list Pods") {
		t.Fatalf("status = %s", message)
	}
}

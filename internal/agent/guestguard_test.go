// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/model"
)

var metadataGuard = []string{"169.254.169.254/32", "fd00:ec2::254/128", "168.63.129.16/32"}

func TestMergeDenyCIDRs(t *testing.T) {
	p := model.VmNetworkPolicy{DefaultAllow: true, DenyCidrs: []string{"10.0.0.0/8", "169.254.169.254/32"}}
	got := mergeDenyCIDRs(p, metadataGuard)
	want := []string{"10.0.0.0/8", "169.254.169.254/32", "fd00:ec2::254/128", "168.63.129.16/32"}
	if !slices.Equal(got.DenyCidrs, want) {
		t.Fatalf("DenyCidrs = %v, want %v", got.DenyCidrs, want)
	}
	if len(p.DenyCidrs) != 2 {
		t.Fatalf("input modified: %v", p.DenyCidrs)
	}
	if out := mergeDenyCIDRs(p, nil); !slices.Equal(out.DenyCidrs, p.DenyCidrs) {
		t.Fatalf("no guard must leave the policy alone, got %v", out.DenyCidrs)
	}
}

func TestWithGuestGuardV4Only(t *testing.T) {
	a := &Agent{GuestDenyCIDRs: metadataGuard}
	full := a.withGuestGuard(model.VmNetworkPolicy{DefaultAllow: true, DenyCidrs: []string{"10.0.0.0/8"}})
	v4 := a.withGuestGuardV4Only(full)
	want := []string{"10.0.0.0/8", "169.254.169.254/32", "168.63.129.16/32"}
	if !slices.Equal(v4.DenyCidrs, want) {
		t.Fatalf("DenyCidrs = %v, want %v", v4.DenyCidrs, want)
	}
}

// guardFlux is a FluxVM stand-in holding one policy per VM.
type guardFlux struct {
	mu      sync.Mutex
	policy  map[string]fluxvm.WireVmNetworkPolicy
	posts   int
	reject6 bool
}

func (g *guardFlux) server(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		id := "vm-1"
		if r.URL.Path != "/v1/vms/"+id+"/network/policy" {
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodPost:
			var body fluxvm.WireVmNetworkPolicy
			_ = json.NewDecoder(r.Body).Decode(&body)
			if g.reject6 {
				for _, c := range body.DenyCidrs {
					if c == "fd00:ec2::254/128" {
						http.Error(w, `{"error":"ipv6 needs ebpf"}`, http.StatusBadRequest)
						return
					}
				}
			}
			g.posts++
			g.policy[id] = body
			_, _ = w.Write([]byte(`{}`))
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(g.policy[id])
		}
	}))
}

func guardAgent(fs *httptest.Server) *Agent {
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	return &Agent{NodeName: "worker-1", Flux: fc, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), GuestDenyCIDRs: metadataGuard}
}

func tapMachine() model.Machine {
	return model.Machine{
		Metadata: model.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:     model.MachineSpec{NodeName: "worker-1", PowerState: "Running", Network: model.NetworkSpec{Mode: "tap"}},
		Status:   model.MachineStatus{Phase: "Running", RuntimeID: "vm-1", NodeName: "worker-1"},
	}
}

func TestEnforceGuestGuardAddsDenyKeepsExistingPolicy(t *testing.T) {
	g := &guardFlux{policy: map[string]fluxvm.WireVmNetworkPolicy{"vm-1": {DefaultAllow: true, AllowPorts: []string{"tcp/443"}}}}
	fs := g.server(t)
	defer fs.Close()
	a := guardAgent(fs)
	a.enforceGuestGuard(context.Background(), nil, []model.Machine{tapMachine()})
	got := g.policy["vm-1"]
	if !slices.Equal(got.DenyCidrs, metadataGuard) {
		t.Fatalf("DenyCidrs = %v, want %v", got.DenyCidrs, metadataGuard)
	}
	if !got.DefaultAllow || !slices.Equal(got.AllowPorts, []string{"tcp/443"}) {
		t.Fatalf("existing policy not kept: %+v", got)
	}
	// A second tick finds the guard in place and writes nothing.
	posts := g.posts
	a.enforceGuestGuard(context.Background(), nil, []model.Machine{tapMachine()})
	if g.posts != posts {
		t.Fatalf("guard rewritten on second tick: %d posts", g.posts-posts)
	}
}

func TestEnforceGuestGuardSkips(t *testing.T) {
	user := tapMachine()
	user.Spec.Network.Mode = "user"
	other := tapMachine()
	other.Spec.NodeName = "worker-2"
	halted := tapMachine()
	halted.Status.Phase = "Halted"
	selected := tapMachine()
	selected.Metadata.Labels = map[string]string{"app": "web"}
	pol := model.MachineNetworkPolicy{
		Metadata: model.ObjectMeta{Name: "p", Namespace: "default"},
		Spec:     model.MachineNetworkPolicySpec{Selector: map[string]string{"app": "web"}},
	}
	g := &guardFlux{policy: map[string]fluxvm.WireVmNetworkPolicy{}}
	fs := g.server(t)
	defer fs.Close()
	a := guardAgent(fs)
	a.enforceGuestGuard(context.Background(), []model.MachineNetworkPolicy{pol}, []model.Machine{user, other, halted, selected})
	if g.posts != 0 {
		t.Fatalf("guard pushed to a machine it must skip (%d posts)", g.posts)
	}
	// Off by default in the binary: no guard, no traffic at all.
	a.GuestDenyCIDRs = nil
	a.enforceGuestGuard(context.Background(), nil, []model.Machine{tapMachine()})
	if g.posts != 0 {
		t.Fatal("pushed with no guard configured")
	}
}

func TestPushVMPolicyCarriesGuardIntoSelectedPolicy(t *testing.T) {
	g := &guardFlux{policy: map[string]fluxvm.WireVmNetworkPolicy{}}
	fs := g.server(t)
	defer fs.Close()
	a := guardAgent(fs)
	confirmed, err := a.pushVMPolicy(context.Background(), "vm-1", model.VmNetworkPolicy{DefaultAllow: false, AllowCidrs: []string{"10.0.0.0/8"}})
	if err != nil || !confirmed {
		t.Fatalf("confirmed=%v err=%v", confirmed, err)
	}
	if !slices.Equal(g.policy["vm-1"].DenyCidrs, metadataGuard) {
		t.Fatalf("DenyCidrs = %v", g.policy["vm-1"].DenyCidrs)
	}
}

func TestPushVMPolicyFallsBackToIPv4GuardWhenIPv6Refused(t *testing.T) {
	g := &guardFlux{policy: map[string]fluxvm.WireVmNetworkPolicy{}, reject6: true}
	fs := g.server(t)
	defer fs.Close()
	a := guardAgent(fs)
	confirmed, err := a.pushVMPolicy(context.Background(), "vm-1", model.VmNetworkPolicy{DefaultAllow: true})
	if err != nil || !confirmed {
		t.Fatalf("confirmed=%v err=%v", confirmed, err)
	}
	want := []string{"169.254.169.254/32", "168.63.129.16/32"}
	if !slices.Equal(g.policy["vm-1"].DenyCidrs, want) {
		t.Fatalf("DenyCidrs = %v, want %v", g.policy["vm-1"].DenyCidrs, want)
	}
	// The next tick sees the IPv4 guard in place and writes nothing more.
	posts := g.posts
	a.enforceGuestGuard(context.Background(), nil, []model.Machine{tapMachine()})
	if g.posts != posts {
		t.Fatalf("guard rewritten after IPv4 fallback: %d posts", g.posts-posts)
	}
}

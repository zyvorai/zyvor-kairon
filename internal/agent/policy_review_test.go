// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/tenantfence"
)

// policyRig is a FluxVM that stores policies per runtime and an apiserver
// that keeps the last policy status written.
type policyRig struct {
	t       *testing.T
	stored  map[string]fluxvm.WireVmNetworkPolicy
	posts   []string
	fail    func(runtimeID string, p fluxvm.WireVmNetworkPolicy) int
	status  model.MachineNetworkPolicyStatus
	patches int
	kube    *kube.Client
	flux    *fluxvm.Client
}

func newPolicyRig(t *testing.T) *policyRig {
	r := &policyRig{t: t, stored: map[string]fluxvm.WireVmNetworkPolicy{}}
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		id := strings.Split(strings.TrimPrefix(req.URL.Path, "/v1/vms/"), "/")[0]
		if req.Method != http.MethodPost {
			p, ok := r.stored[id]
			if !ok {
				http.NotFound(w, req)
				return
			}
			_ = json.NewEncoder(w).Encode(p)
			return
		}
		var p fluxvm.WireVmNetworkPolicy
		_ = json.NewDecoder(req.Body).Decode(&p)
		r.posts = append(r.posts, id)
		if r.fail != nil {
			if code := r.fail(id, p); code != 0 {
				http.Error(w, "refused", code)
				return
			}
		}
		r.stored[id] = p
	}))
	t.Cleanup(fs.Close)
	ks := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		if !strings.HasSuffix(req.URL.Path, "/status") {
			return
		}
		var body struct {
			Status model.MachineNetworkPolicyStatus `json:"status"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		r.status, r.patches = body.Status, r.patches+1
	}))
	t.Cleanup(ks.Close)
	r.kube, _ = kube.New(ks.URL, "", "", false)
	r.kube.HTTP = ks.Client()
	r.flux = fluxvm.New(fs.URL, "")
	r.flux.HTTP = fs.Client()
	return r
}

func (r *policyRig) agent(node string) *Agent {
	return &Agent{NodeName: node, Kube: r.kube, Flux: r.flux, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// reconcile runs one pass of p on a, carrying the shared status.
func (r *policyRig) reconcile(a *Agent, p model.MachineNetworkPolicy, all []model.MachineNetworkPolicy, machines []model.Machine) {
	r.t.Helper()
	p.Status = r.status
	if err := a.reconcileMachineNetworkPolicy(context.Background(), p, all, machines); err != nil {
		r.t.Fatal(err)
	}
}

func testMachine(name, node, runtimeID string) model.Machine {
	return model.Machine{
		Metadata: model.ObjectMeta{Name: name, Namespace: "default", Labels: map[string]string{"app": "web"}},
		Spec:     model.MachineSpec{NodeName: node},
		Status:   model.MachineStatus{Phase: "Running", RuntimeID: runtimeID},
	}
}

func testPolicy(name string, spec model.VmNetworkPolicy) model.MachineNetworkPolicy {
	return model.MachineNetworkPolicy{
		Metadata: model.ObjectMeta{Name: name, Namespace: "default", Finalizers: []string{model.FinalizerNetworkPolicy}},
		Spec:     model.MachineNetworkPolicySpec{Selector: map[string]string{"app": "web"}, Policy: spec},
	}
}

// An unchanged policy is written again after rewriteInterval, so FQDN rules
// are resolved again and a lost attachment is repaired.
func TestNetworkPolicyIsRewrittenAfterInterval(t *testing.T) {
	r := newPolicyRig(t)
	a := r.agent("worker-1")
	p := testPolicy("p", model.VmNetworkPolicy{AllowFqdns: []string{"example.com"}})
	machines := []model.Machine{testMachine("web", "worker-1", "vm-1")}
	r.reconcile(a, p, nil, machines)
	r.reconcile(a, p, nil, machines)
	rec := a.written["policy/vm-1"]
	rec.at = time.Now().Add(-rewriteInterval)
	a.written["policy/vm-1"] = rec
	r.reconcile(a, p, nil, machines)
	if len(r.posts) != 2 || r.patches != 1 {
		t.Fatalf("posts = %d, patches = %d", len(r.posts), r.patches)
	}
}

// A node whose Machines are fine must not overwrite another node's failure.
func TestNetworkPolicyStatusKeepsOtherNodesFailure(t *testing.T) {
	r := newPolicyRig(t)
	r.fail = func(id string, _ fluxvm.WireVmNetworkPolicy) int {
		if id == "vm-b" {
			return http.StatusInternalServerError
		}
		return 0
	}
	a, b := r.agent("node-a"), r.agent("node-b")
	p := testPolicy("p", model.VmNetworkPolicy{})
	machines := []model.Machine{testMachine("a", "node-a", "vm-a"), testMachine("b", "node-b", "vm-b")}
	for range 3 {
		r.reconcile(a, p, nil, machines)
		r.reconcile(b, p, nil, machines)
	}
	settled := r.patches
	r.reconcile(a, p, nil, machines)
	r.reconcile(b, p, nil, machines)
	if r.patches != settled {
		t.Fatalf("the status keeps changing: %+v", r.status)
	}
	if r.status.Phase != "Error" || r.status.EffectiveSynced || r.status.ObservedMachines != 1 || !strings.Contains(r.status.Message, "default/b") {
		t.Fatalf("status = %+v", r.status)
	}
	// Once b applies, both nodes agree on success.
	r.fail = nil
	r.reconcile(b, p, nil, machines)
	r.reconcile(a, p, nil, machines)
	if r.status.Phase != "Applied" || !r.status.EffectiveSynced || r.status.ObservedMachines != 2 || len(r.status.MachineIssues) != 0 {
		t.Fatalf("status = %+v", r.status)
	}
}

// After a selector edit each node still resets its own Machines.
func TestNetworkPolicySelectorEditResetsEveryNode(t *testing.T) {
	r := newPolicyRig(t)
	a, b := r.agent("node-a"), r.agent("node-b")
	p := testPolicy("p", model.VmNetworkPolicy{})
	machines := []model.Machine{testMachine("a", "node-a", "vm-a"), testMachine("b", "node-b", "vm-b")}
	r.reconcile(a, p, nil, machines)
	r.reconcile(b, p, nil, machines)
	p.Spec.Selector = map[string]string{"app": "nothing"}
	r.reconcile(a, p, nil, machines)
	if !slices.Equal(r.status.AppliedMachines, []string{"b"}) {
		t.Fatalf("node-a dropped node-b's Machine: %+v", r.status)
	}
	r.reconcile(b, p, nil, machines)
	if !r.stored["vm-a"].DefaultAllow || !r.stored["vm-b"].DefaultAllow || len(r.status.AppliedMachines) != 0 {
		t.Fatalf("stored = %+v, status = %+v", r.stored, r.status)
	}
}

// Only a refused policy blocks the VM, and an allow list counts as
// restrictive even with defaultAllow set.
func TestNetworkPolicyBlocksOnlyWhenRefused(t *testing.T) {
	for _, tc := range []struct {
		name    string
		code    int
		policy  model.VmNetworkPolicy
		blocked bool
	}{
		{name: "refused allow list", code: http.StatusBadRequest, policy: model.VmNetworkPolicy{DefaultAllow: true, AllowCidrs: []string{"10.0.0.0/8"}}, blocked: true},
		{name: "refused deny list", code: http.StatusBadRequest, policy: model.VmNetworkPolicy{DefaultAllow: true, DenyCidrs: []string{"10.0.0.0/8"}}},
		{name: "server error", code: http.StatusInternalServerError, policy: model.VmNetworkPolicy{AllowCidrs: []string{"10.0.0.0/8"}}},
		{name: "rate limited", code: http.StatusTooManyRequests, policy: model.VmNetworkPolicy{AllowCidrs: []string{"10.0.0.0/8"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newPolicyRig(t)
			// Only the policy itself fails; a deny-all fallback would be taken.
			r.fail = func(string, fluxvm.WireVmNetworkPolicy) int {
				if len(r.posts) == 1 {
					return tc.code
				}
				return 0
			}
			r.reconcile(r.agent("worker-1"), testPolicy("p", tc.policy), nil, []model.Machine{testMachine("web", "worker-1", "vm-1")})
			stored, ok := r.stored["vm-1"]
			if ok != tc.blocked || (ok && stored.DefaultAllow) || r.status.Phase != "Error" {
				t.Fatalf("stored = %+v (%v), status = %+v", stored, ok, r.status)
			}
			// A VM nothing was written to has nothing to reset later.
			if got := len(r.status.AppliedMachines) == 1; got != tc.blocked {
				t.Fatalf("appliedMachines = %q", r.status.AppliedMachines)
			}
		})
	}
}

// Two policies selecting one Machine must not take turns writing it.
func TestOverlappingPoliciesDoNotAlternate(t *testing.T) {
	r := newPolicyRig(t)
	a := r.agent("worker-1")
	first := testPolicy("a-first", model.VmNetworkPolicy{})
	last := testPolicy("b-last", model.VmNetworkPolicy{DefaultAllow: true})
	all := []model.MachineNetworkPolicy{first, last}
	machines := []model.Machine{testMachine("web", "worker-1", "vm-1")}
	for range 3 {
		r.status = model.MachineNetworkPolicyStatus{}
		r.reconcile(a, first, all, machines)
		if r.status.EffectiveSynced || r.status.ObservedMachines != 0 || !strings.Contains(r.status.Message, "b-last") {
			t.Fatalf("overridden status = %+v", r.status)
		}
		r.status = model.MachineNetworkPolicyStatus{}
		r.reconcile(a, last, all, machines)
	}
	if len(r.posts) != 1 || !r.stored["vm-1"].DefaultAllow {
		t.Fatalf("posts = %d, stored = %+v", len(r.posts), r.stored["vm-1"])
	}
}

// A fenced Machine under default-deny gets one document, written once.
func TestDefaultDenyAndTenantFenceWriteOnce(t *testing.T) {
	r := newPolicyRig(t)
	a := r.agent("worker-1")
	a.NetworkDefaultDeny = true
	a.tenantDenies = map[string][]string{"default\x00acme": {"10.9.0.0/16"}}
	m := testMachine("web", "worker-1", "vm-1")
	m.Spec.Tenant = "acme"
	m.Metadata.Annotations = map[string]string{tenantfence.AnnFence: "true"}
	for range 3 {
		a.enforceNetworkDefaultDeny(context.Background(), nil, []model.Machine{m})
		a.enforceTenantFence(context.Background(), nil, []model.Machine{m})
	}
	if len(r.posts) != 1 || r.stored["vm-1"].DefaultAllow || len(r.stored["vm-1"].DenyCidrs) != 1 {
		t.Fatalf("posts = %d, stored = %+v", len(r.posts), r.stored["vm-1"])
	}
}

func TestSecurityGroupIsNotRewrittenEveryPass(t *testing.T) {
	upserts, statuses := 0, 0
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			upserts++
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer fs.Close()
	ks := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { statuses++ }))
	defer ks.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc}
	g := model.NetworkSecurityGroup{Metadata: model.ObjectMeta{Name: "web", Namespace: "default", Finalizers: []string{model.FinalizerNetworkGroup}}}
	for range 3 {
		if err := a.reconcileSecurityGroup(context.Background(), g); err != nil {
			t.Fatal(err)
		}
	}
	g.Spec.Priority = 5
	if err := a.reconcileSecurityGroup(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	if upserts != 2 || statuses != 2 {
		t.Fatalf("upserts = %d, status writes = %d, want 2 and 2", upserts, statuses)
	}
}

func TestEdgeSkipsPortRulesItCannotCompile(t *testing.T) {
	p := testPolicy("p", model.VmNetworkPolicy{AllowPorts: []string{"443", "8000-8100", "udp/53"}})
	spec := mergeSelectingPolicy(buildEdgeSpec(testMachine("web", "worker-1", "vm-1"), ""), p)
	if !slices.Equal(spec.AllowPorts, []string{"tcp/443", "udp/53"}) {
		t.Fatalf("allowPorts = %q", spec.AllowPorts)
	}
}

// A download that failed after transferring the image is not repeated on every
// resync.
func TestFailedImageDownloadBacksOff(t *testing.T) {
	requests := 0
	is := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		_, _ = w.Write([]byte("not the pinned bytes"))
	}))
	defer is.Close()
	a := &Agent{ImageCacheDir: t.TempDir()}
	img := model.ImageSpec{Source: &model.ImageSource{HTTPURL: is.URL + "/a.img"}, Digest: model.ImageDigestPrefix + strings.Repeat("a", 64)}
	for range 3 {
		if _, err := a.fetchToCache(context.Background(), img); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
			t.Fatalf("err = %v", err)
		}
	}
	// An edited source is tried at once.
	img.Source.HTTPURL = is.URL + "/b.img"
	_, _ = a.fetchToCache(context.Background(), img)
	if requests != 2 {
		t.Fatalf("requests = %d, want 2", requests)
	}
}

// A failure that cost no transfer, such as a cache directory that cannot be
// written, is retried at once, so fixing it takes effect.
func TestCheapImageFailureIsRetriedAtOnce(t *testing.T) {
	body := []byte("disk")
	status := http.StatusNotFound
	is := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	defer is.Close()
	cache := filepath.Join(t.TempDir(), "cache")
	if err := os.WriteFile(cache, nil, 0o600); err != nil { // a file where the directory belongs
		t.Fatal(err)
	}
	a := &Agent{ImageCacheDir: cache}
	sum := sha256.Sum256(body)
	img := model.ImageSpec{Source: &model.ImageSource{HTTPURL: is.URL + "/a.img"}, Digest: model.ImageDigestPrefix + hex.EncodeToString(sum[:])}
	if _, err := a.fetchToCache(context.Background(), img); err == nil {
		t.Fatal("want a cache error")
	}
	if err := os.Remove(cache); err != nil {
		t.Fatal(err)
	}
	if _, err := a.fetchToCache(context.Background(), img); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("after fixing the cache: %v", err)
	}
	status = http.StatusOK
	if _, err := a.fetchToCache(context.Background(), img); err != nil {
		t.Fatalf("after the server recovered: %v", err)
	}
}

// A runtime that keeps failing to start is retried after startRetryDelay, and
// the Machine keeps reporting why meanwhile.
func TestFailedRuntimeRestartBacksOff(t *testing.T) {
	m := pausedMachine("Running")
	var status model.MachineStatus
	ks := fakeKubeForMachine(t, &m, &status)
	defer ks.Close()
	starts := 0
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1":
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Status: "failed"})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/vms/vm-1/start":
			starts++
			http.Error(w, "no space left on device", http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fs.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	kc.HTTP = ks.Client()
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for range 3 {
		if err := a.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		if status.Phase != "Error" || !strings.Contains(status.Message, "no space left") {
			t.Fatalf("status = %+v", status)
		}
	}
	if starts != 1 {
		t.Fatalf("starts = %d, want 1", starts)
	}
}

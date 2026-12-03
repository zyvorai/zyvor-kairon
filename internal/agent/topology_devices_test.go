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
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/model"
)

// recFlux records every request and fails the ones whose "METHOD path"
// is listed in fail.
type recFlux struct {
	mu     sync.Mutex
	calls  []string
	bodies []string
	fail   map[string]int
	numa   string
}

func newFakeFluxAgent(t *testing.T, f *recFlux) *Agent {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.Path
		f.mu.Lock()
		f.calls = append(f.calls, key)
		f.bodies = append(f.bodies, string(b))
		code := f.fail[key]
		f.mu.Unlock()
		if code != 0 {
			http.Error(w, `{"error":"refused"}`, code)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/numa") {
			_, _ = io.WriteString(w, f.numa)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	return &Agent{NodeName: "w1", Flux: fluxvm.New(srv.URL, ""), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestTopologyVFIODevices(t *testing.T) {
	ctx := context.Background()
	alloc := func(devs ...model.AllocatedDevice) model.Machine {
		return model.Machine{Spec: model.MachineSpec{TopologyAllocation: &model.TopologyAllocation{Devices: devs}}}
	}
	f := &recFlux{}
	a := newFakeFluxAgent(t, f)
	a.VFIOAllowlist = map[string]struct{}{"0000:3b:00.0": {}}

	if got, err := a.topologyVFIODevices(ctx, model.Machine{}); got != nil || err != nil {
		t.Fatalf("no allocation: %v %v", got, err)
	}
	got, err := a.topologyVFIODevices(ctx, alloc(
		model.AllocatedDevice{Name: "nic", BDF: "3B:00.0"},
		model.AllocatedDevice{Name: "gpu", Parent: "0000:41:00.0", Profile: "nvidia-558", UUID: "ABC-123"},
	))
	if err != nil || !reflect.DeepEqual(got, []string{"0000:3b:00.0", "abc-123"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	if !reflect.DeepEqual(f.calls, []string{"GET /v1/host/topology", "POST /v1/host/pci/bind", "POST /v1/host/mdev"}) {
		t.Fatalf("calls: %v", f.calls)
	}
	var mdev map[string]string
	_ = json.Unmarshal([]byte(f.bodies[2]), &mdev)
	if mdev["parent"] != "0000:41:00.0" || mdev["type"] != "nvidia-558" || mdev["uuid"] != "ABC-123" {
		t.Fatalf("mdev create body: %v", mdev)
	}

	if _, err := a.topologyVFIODevices(ctx, alloc(model.AllocatedDevice{Name: "x", BDF: "zz"})); err == nil || !strings.Contains(err.Error(), "invalid PCI BDF") {
		t.Fatalf("bad BDF: %v", err)
	}
	if _, err := a.topologyVFIODevices(ctx, alloc(model.AllocatedDevice{Name: "x", BDF: "0000:99:00.0"})); err == nil || !strings.Contains(err.Error(), "allowlist") {
		t.Fatalf("a device outside the allowlist must never be bound: %v", err)
	}
	if len(f.calls) != 3 {
		t.Fatal("refused devices must not reach FluxVM")
	}

	f.fail = map[string]int{"POST /v1/host/pci/bind": 500}
	if _, err := a.topologyVFIODevices(ctx, alloc(model.AllocatedDevice{Name: "nic", BDF: "0000:3b:00.0"})); err == nil || !strings.Contains(err.Error(), "vfio-pci") {
		t.Fatalf("bind failure: %v", err)
	}
	f.fail = map[string]int{"POST /v1/host/mdev": 500}
	if _, err := a.topologyVFIODevices(ctx, alloc(model.AllocatedDevice{Name: "gpu", Parent: "p", Profile: "t", UUID: "u"})); err == nil || !strings.Contains(err.Error(), "vGPU") {
		t.Fatalf("mdev failure: %v", err)
	}
}

func TestReleaseMediatedDevices(t *testing.T) {
	ctx := context.Background()
	f := &recFlux{}
	a := newFakeFluxAgent(t, f)
	if err := a.releaseMediatedDevices(ctx, model.Machine{}); err != nil || len(f.calls) != 0 {
		t.Fatalf("no allocation: %v %v", err, f.calls)
	}
	m := model.Machine{Spec: model.MachineSpec{TopologyAllocation: &model.TopologyAllocation{Devices: []model.AllocatedDevice{
		{Name: "nic", BDF: "0000:3b:00.0"}, // passthrough: stays bound, nothing to remove
		{Name: "gpu", UUID: "ABC-123"},
	}}}}
	if err := a.releaseMediatedDevices(ctx, m); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.calls, []string{"DELETE /v1/host/mdev/abc-123"}) {
		t.Fatalf("only the mediated device is removed, lower-cased: %v", f.calls)
	}
	f.fail = map[string]int{"DELETE /v1/host/mdev/abc-123": 500}
	if err := a.releaseMediatedDevices(ctx, m); err == nil || !strings.Contains(err.Error(), "remove vGPU") {
		t.Fatalf("remove failure: %v", err)
	}
}

func TestAppliedTopologyBranches(t *testing.T) {
	ctx := context.Background()
	f := &recFlux{numa: `{"nodes":[{"host_node":1,"vcpus":[0,1],"host_cpus":[8,9],"memory_mib":1024}],
	  "vcpus":[{"vcpu":0,"host_node":1,"host_cpus":[8,9]},{"vcpu":1,"host_node":1,"host_cpus":[8,9]}],
	  "memdevs":[{"host_nodes":[1],"policy":"bind"}]}`}
	a := newFakeFluxAgent(t, f)
	rec := &fluxvm.Record{IDValue: "vm-1"}
	numaAlloc := &model.TopologyAllocation{NUMANodes: []model.AllocatedNUMANode{{ID: 1, CPUs: "8-9", MemoryMiB: 1024}}}
	mk := func(alloc *model.TopologyAllocation) model.Machine {
		return model.Machine{Spec: model.MachineSpec{TopologyAllocation: alloc}}
	}

	if got := a.appliedTopology(ctx, mk(nil), rec, nil); got != nil {
		t.Fatalf("no allocation means nothing applied: %+v", got)
	}
	if got := a.appliedTopology(ctx, mk(numaAlloc), nil, nil); got != nil {
		t.Fatalf("no VM record yet: %+v", got)
	}
	// Devices only: FluxVM is not asked about NUMA.
	got := a.appliedTopology(ctx, mk(&model.TopologyAllocation{}), rec, []string{"0000:3b:00.0"})
	if got == nil || len(got.NUMANodes) != 0 || len(got.Devices) != 1 || len(f.calls) != 0 {
		t.Fatalf("devices-only: %+v calls=%v", got, f.calls)
	}
	got = a.appliedTopology(ctx, mk(numaAlloc), rec, nil)
	if got == nil || len(got.NUMANodes) != 1 || got.NUMANodes[0].HostNode != 1 || got.NUMANodes[0].Policy != "bind" || got.Message != "" {
		t.Fatalf("live NUMA: %+v", got)
	}
	if !reflect.DeepEqual(f.calls, []string{"GET /v1/vms/vm-1/numa"}) {
		t.Fatalf("calls: %v", f.calls)
	}
	// A FluxVM read failure keeps what was reported before.
	prev := &model.AppliedTopology{Message: "previous"}
	m := mk(numaAlloc)
	m.Status.AppliedTopology = prev
	f.fail = map[string]int{"GET /v1/vms/vm-1/numa": 503}
	if got := a.appliedTopology(ctx, m, rec, nil); got != prev {
		t.Fatalf("read failure must keep the previous value, got %+v", got)
	}
}

func TestParseMdevParentsAndMergeBDFs(t *testing.T) {
	if ParseMdevParents("") != nil || ParseMdevParents(" , ,") != nil {
		t.Error("empty means every parent (nil)")
	}
	got := ParseMdevParents(" 0000:41:00.0, 0000:41:00.0 ,0000:CA:00.0")
	if len(got) != 2 {
		t.Fatalf("dedupe and lower-case: %v", got)
	}
	if _, ok := got["0000:ca:00.0"]; !ok {
		t.Errorf("parents are lower-cased: %v", got)
	}
	if m := mergeBDFs([]string{"b", "a"}, []string{"a", "c"}); !reflect.DeepEqual(m, []string{"a", "b", "c"}) {
		t.Errorf("mergeBDFs = %v", m)
	}
	if m := mergeBDFs(nil, nil); len(m) != 0 {
		t.Errorf("mergeBDFs(nil,nil) = %v", m)
	}
}

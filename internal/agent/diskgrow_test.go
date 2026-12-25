// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/model"
)

type diskFlux struct {
	sizeGiB uint64
	refuse  bool
	lists   int
	resizes []uint64
}

func (f *diskFlux) agent(t *testing.T) *Agent {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1/disks":
			f.lists++
			_, _ = fmt.Fprintf(w, `{"items":[{"name":"root","size_bytes":%d}]}`, f.sizeGiB<<30)
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/vms/vm-1/disks/root":
			var body struct {
				SizeGiB uint64 `json:"size_gib"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.resizes = append(f.resizes, body.SizeGiB)
			if f.refuse {
				http.Error(w, `{"error":"root disk resize needs the default qcow2 storage backend"}`, http.StatusBadRequest)
				return
			}
			f.sizeGiB = body.SizeGiB
			_, _ = fmt.Fprintf(w, `{"name":"root","size_bytes":%d}`, f.sizeGiB<<30)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	fc := fluxvm.New(srv.URL, "")
	fc.HTTP = srv.Client()
	return &Agent{Flux: fc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func diskMachine(size string) model.Machine {
	m := model.Machine{Metadata: model.ObjectMeta{Name: "vm", Namespace: "default"}}
	m.Spec.Image.DiskSize = size
	return m
}

func runningRec(backend string) *fluxvm.Record {
	return &fluxvm.Record{UUID: "vm-1", Status: "running", Backend: backend}
}

func rootCondition(s model.MachineStatus) string {
	c, ok := model.FindCondition(s.Conditions, model.ConditionRootDiskResized)
	if !ok {
		return ""
	}
	return c.Status + "/" + c.Reason
}

func TestRootDiskGrowsOnceWhenDiskSizeIsRaised(t *testing.T) {
	f := &diskFlux{sizeGiB: 20}
	a, status := f.agent(t), model.MachineStatus{}
	grow := func(size string) {
		t.Helper()
		if err := a.reconcileRootDiskGrowth(context.Background(), diskMachine(size), runningRec("qemu"), &status, false); err != nil {
			t.Fatal(err)
		}
	}
	grow("20Gi")
	grow("20Gi")
	if f.lists != 1 || len(f.resizes) != 0 || status.RootDiskSizeGiB != 20 || rootCondition(status) != "" {
		t.Fatalf("unchanged: lists=%d resizes=%v status=%+v", f.lists, f.resizes, status)
	}
	grow("60Gi")
	grow("60Gi")
	grow("30Gi") // never shrinks
	if len(f.resizes) != 1 || f.resizes[0] != 60 || status.RootDiskSizeGiB != 60 || rootCondition(status) != "True/Grown" {
		t.Fatalf("grown: resizes=%v status=%+v", f.resizes, status)
	}
}

func TestRootDiskGrowthSkips(t *testing.T) {
	a := (&diskFlux{}).agent(t)
	status := model.MachineStatus{RootDiskSizeGiB: 20}
	for name, c := range map[string]struct {
		m     model.Machine
		rec   *fluxvm.Record
		fresh bool
		want  uint64
	}{
		"no diskSize": {diskMachine(""), runningRec("qemu"), false, 20},
		"not running": {diskMachine("60Gi"), &fluxvm.Record{UUID: "vm-1", Status: "stopped"}, false, 20},
		"new disk":    {diskMachine("60Gi"), runningRec("qemu"), true, 0},
	} {
		s := status
		if err := a.reconcileRootDiskGrowth(context.Background(), c.m, c.rec, &s, c.fresh); err != nil {
			t.Fatal(name, err)
		}
		if s.RootDiskSizeGiB != c.want {
			t.Errorf("%s: size = %d, want %d", name, s.RootDiskSizeGiB, c.want)
		}
	}
}

func TestRootDiskGrowthUnsupported(t *testing.T) {
	volume := diskMachine("60Gi")
	volume.Spec.Volumes = []model.MachineVolume{{Name: "root", ClaimName: "c"}}
	for name, c := range map[string]struct {
		m   model.Machine
		rec *fluxvm.Record
	}{
		"flux-vm": {diskMachine("60Gi"), runningRec("flux-vm")},
		"volume":  {volume, runningRec("qemu")},
	} {
		f := &diskFlux{sizeGiB: 20}
		a, status := f.agent(t), model.MachineStatus{}
		for range 3 {
			if err := a.reconcileRootDiskGrowth(context.Background(), c.m, c.rec, &status, false); err != nil {
				t.Fatal(name, err)
			}
		}
		if f.lists != 1 || len(f.resizes) != 0 || rootCondition(status) != "False/GrowthNotSupported" {
			t.Errorf("%s: lists=%d resizes=%v condition=%q", name, f.lists, f.resizes, rootCondition(status))
		}
	}
}

func TestRootDiskGrowthRefusalIsNotRetriedEveryPass(t *testing.T) {
	f := &diskFlux{sizeGiB: 20, refuse: true}
	a, status := f.agent(t), model.MachineStatus{}
	for range 3 {
		if err := a.reconcileRootDiskGrowth(context.Background(), diskMachine("60Gi"), runningRec("qemu"), &status, false); err == nil {
			t.Fatal("want the refusal")
		}
	}
	if len(f.resizes) != 1 || status.RootDiskSizeGiB != 20 || rootCondition(status) != "False/ResizeFailed" {
		t.Fatalf("resizes=%v status=%+v", f.resizes, status)
	}
}

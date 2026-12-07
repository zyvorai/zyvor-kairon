// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/model"
)

func fwdAgent(t *testing.T, status int, got *[]fluxvm.RecordForward) *Agent {
	t.Helper()
	calls := 0
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPut || r.URL.Path != "/v1/vms/vm-1/network/forwards" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		var body struct {
			Forwards []fluxvm.RecordForward `json:"forwards"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if got != nil {
			*got = body.Forwards
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"added":1,"removed":0,"applied_live":true}`)
	}))
	t.Cleanup(fs.Close)
	fc := fluxvm.New(fs.URL, "")
	fc.HTTP = fs.Client()
	return &Agent{Flux: fc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func fwdMachine(spec, applied []model.PortForward, recorded bool) model.Machine {
	return model.Machine{
		Metadata: model.ObjectMeta{Name: "vm", Namespace: "default"},
		Spec:     model.MachineSpec{Network: model.NetworkSpec{Forwards: spec}},
		Status:   model.MachineStatus{AppliedForwards: applied, AppliedForwardsRecorded: recorded},
	}
}

func recWith(f ...fluxvm.RecordForward) *fluxvm.Record {
	r := &fluxvm.Record{UUID: "vm-1"}
	r.Request.Network.Forwards = f
	return r
}

var (
	ssh   = model.PortForward{HostPort: 20022, GuestPort: 22}
	rdp   = model.PortForward{HostPort: 23389, GuestPort: 3389}
	stack = fluxvm.RecordForward{HostPort: 2222, GuestPort: 22, Protocol: "tcp", HostAddr: "127.0.0.1"}
)

func TestReconcileForwardsNoopWhenApplied(t *testing.T) {
	a := fwdAgent(t, 500, nil) // any call fails the test via the 500 and the path check
	m := fwdMachine([]model.PortForward{ssh}, []model.PortForward{ssh}, true)
	_, _, err := a.reconcileForwards(context.Background(), m, recWith())
	if err != nil {
		t.Fatalf("called FluxVM: %v", err)
	}
}

func TestReconcileForwardsHotAddKeepsFluxVMOwnForwards(t *testing.T) {
	var sent []fluxvm.RecordForward
	a := fwdAgent(t, 200, &sent)
	m := fwdMachine([]model.PortForward{ssh, rdp}, []model.PortForward{ssh}, true)
	cur := recWith(fluxvm.RecordForward{HostPort: 20022, GuestPort: 22, Protocol: "tcp"}, stack)
	applied, recorded, err := a.reconcileForwards(context.Background(), m, cur)
	if err != nil || !recorded || len(applied) != 2 {
		t.Fatalf("applied=%v recorded=%v err=%v", applied, recorded, err)
	}
	if len(sent) != 3 {
		t.Fatalf("sent=%v", sent)
	}
	foundStack, foundRDP := false, false
	for _, f := range sent {
		foundStack = foundStack || (f.HostAddr == "127.0.0.1" && f.HostPort == 2222)
		foundRDP = foundRDP || f.GuestPort == 3389
	}
	if !foundStack || !foundRDP {
		t.Fatalf("must keep the loopback forward with its address and add rdp: %v", sent)
	}
}

func TestReconcileForwardsRemovesOnlyWhatKaironAppliedBefore(t *testing.T) {
	var sent []fluxvm.RecordForward
	a := fwdAgent(t, 200, &sent)
	m := fwdMachine(nil, []model.PortForward{ssh}, true) // ssh dropped from the spec
	cur := recWith(fluxvm.RecordForward{HostPort: 20022, GuestPort: 22, Protocol: "tcp"}, stack)
	applied, _, err := a.reconcileForwards(context.Background(), m, cur)
	if err != nil || len(applied) != 0 {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	if len(sent) != 1 || sent[0].HostPort != 2222 {
		t.Fatalf("sent=%v", sent)
	}
}

func TestReconcileForwardsOldFluxVMLeavesPending(t *testing.T) {
	a := fwdAgent(t, 404, nil)
	m := fwdMachine([]model.PortForward{ssh}, nil, true)
	applied, recorded, err := a.reconcileForwards(context.Background(), m, recWith())
	if !errors.Is(err, fluxvm.ErrForwardsUnsupported) {
		t.Fatalf("err=%v", err)
	}
	if len(applied) != 0 || !recorded {
		t.Fatalf("status must stay as it was: %v %v", applied, recorded)
	}
}

func TestReconcileForwardsAdoptsLegacyRuntimeThatAlreadyMatches(t *testing.T) {
	a := fwdAgent(t, 500, nil)
	m := fwdMachine([]model.PortForward{ssh}, nil, false)
	applied, recorded, err := a.reconcileForwards(context.Background(), m, recWith(fluxvm.RecordForward{HostPort: 20022, GuestPort: 22}))
	if err != nil || !recorded || len(applied) != 1 {
		t.Fatalf("applied=%v recorded=%v err=%v", applied, recorded, err)
	}
}

func TestReconcileForwardsSkipsNonUserMode(t *testing.T) {
	a := fwdAgent(t, 500, nil)
	m := fwdMachine([]model.PortForward{ssh}, nil, true)
	m.Spec.Network.Mode = "tap"
	if _, _, err := a.reconcileForwards(context.Background(), m, recWith()); err != nil {
		t.Fatal(err)
	}
}

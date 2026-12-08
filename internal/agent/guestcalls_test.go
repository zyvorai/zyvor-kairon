// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// A guest agent that never answers must not hold up the pass: another
// Machine's power change is acted on at once.
func TestSilentGuestAgentDoesNotStallThePass(t *testing.T) {
	machine := func(name, id, power string, agent bool, annotations map[string]string) model.Machine {
		return model.Machine{
			Metadata: model.ObjectMeta{Name: name, Namespace: "p", Finalizers: []string{model.Finalizer}, Annotations: annotations},
			Spec: model.MachineSpec{NodeName: "w", Image: model.ImageSpec{Path: "/i.qcow2"}, Resources: model.ResourceSpec{CPU: "1", Memory: "1Gi"},
				Network: model.NetworkSpec{Mode: "user"}, PowerState: power, GuestAgent: model.GuestAgentSpec{Enabled: agent}},
			Status: model.MachineStatus{RuntimeID: id, Phase: "Running", NodeName: "w"},
		}
	}
	// demo also has a freeze pending, a second call the guest never answers.
	frozen := map[string]string{model.AnnotationFsFreezeUntil: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
	machines := []model.Machine{machine("demo", "vm-a", "Running", true, frozen), machine("other", "vm-b", "Paused", false, nil)}
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines" {
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: machines})
			return
		}
		if r.Method != http.MethodPatch && r.Method != http.MethodPost {
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer ks.Close()
	release := make(chan struct{})
	var queries, freezes, pauses atomic.Int32
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/vms/vm-a/qga/network-interfaces":
			queries.Add(1)
			<-release
			_, _ = w.Write([]byte(`[{"name":"eth0","ip-addresses":[{"ip-address":"10.0.2.15","ip-address-type":"ipv4"}]}]`))
		case "/v1/vms/vm-a/qga/fsfreeze":
			freezes.Add(1)
			<-release
			http.Error(w, "timed out", http.StatusInternalServerError)
		case "/v1/vms/vm-b/pause":
			pauses.Add(1)
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-b", Status: "paused"})
		case "/v1/vms/vm-a", "/v1/vms/vm-b":
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: strings.TrimPrefix(r.URL.Path, "/v1/vms/"), Status: "running"})
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer fs.Close()
	var released bool
	unblock := func() {
		if !released {
			released = true
			close(release)
		}
	}
	defer unblock()

	kc, _ := kube.New(ks.URL, "", "", false)
	kicked := make(chan struct{}, 1)
	a := &Agent{NodeName: "w", Kube: kc, Flux: fluxvm.New(fs.URL, ""), DefaultBackend: "qemu",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), kick: func() { kicked <- struct{}{} }}

	for pass := range 3 {
		start := time.Now()
		if err := a.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		// Only the first pass waits, guestCallWait for each of the two
		// calls; unfixed, every pass takes the client's 20s timeout.
		if d := time.Since(start); d >= 6*guestCallWait {
			t.Fatalf("pass %d took %s with a silent guest agent", pass, d)
		}
	}
	if got := pauses.Load(); got != 3 {
		t.Fatalf("other Machine paused %d times in 3 passes", got)
	}
	if queries.Load() != 1 || freezes.Load() != 1 {
		t.Fatalf("outstanding calls must not be repeated: queries=%d freezes=%d", queries.Load(), freezes.Load())
	}

	// The agent comes up: the late answer wakes the loop and is picked up.
	unblock()
	select {
	case <-kicked:
	case <-time.After(5 * time.Second):
		t.Fatal("a late answer did not wake the loop")
	}
	var status model.MachineStatus
	if err := a.projectNetworkStatus(context.Background(), machines[0], &fluxvm.Record{UUID: "vm-a"}, &status); err != nil {
		t.Fatal(err)
	}
	if status.GuestIP != "10.0.2.15" || queries.Load() != 1 {
		t.Fatalf("GuestIP=%q queries=%d", status.GuestIP, queries.Load())
	}
}

func TestGuestQueryBacksOffAndForgetsOldProcess(t *testing.T) {
	var queries atomic.Int32
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries.Add(1)
		http.Error(w, "no agent", http.StatusInternalServerError)
	}))
	defer fs.Close()
	a := &Agent{Flux: fluxvm.New(fs.URL, "")}
	m := model.Machine{Metadata: model.ObjectMeta{Name: "db", Namespace: "p"}}
	rec := &fluxvm.Record{UUID: "vm-a", PID: 1}
	for range 3 {
		if _, ok := a.guestInterfaces(context.Background(), m, rec); ok {
			t.Fatal("answered")
		}
	}
	if got := queries.Load(); got != 1 {
		t.Fatalf("a failed query was repeated at once: %d queries", got)
	}
	// A restarted VM is asked again without waiting out the delay.
	rec.PID = 2
	a.guestInterfaces(context.Background(), m, rec)
	if got := queries.Load(); got != 2 {
		t.Fatalf("queries=%d after a restart", got)
	}
	a.pruneGuestQueries(nil)
	if len(a.guests.queries) != 0 {
		t.Fatal("entry kept for a Machine that left")
	}
}

func TestReportPassLogsSlowPhases(t *testing.T) {
	var buf bytes.Buffer
	a := &Agent{Log: slog.New(slog.NewTextHandler(&buf, nil))}
	fast := newPassTimer()
	fast.mark("list")
	a.reportPass(fast)
	if buf.Len() != 0 {
		t.Fatalf("fast pass logged: %s", buf.String())
	}
	slow := newPassTimer()
	slow.start = slow.start.Add(-slowPass)
	slow.last = slow.start
	slow.mark("machines")
	slow.sawMachine("p/demo", time.Second)
	a.reportPass(slow)
	for _, want := range []string{"slow reconcile pass", "machines=", "slowestMachine=p/demo"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("log %q lacks %q", buf.String(), want)
		}
	}
}

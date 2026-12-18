// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
)

func TestRolloutStateDaemonSet(t *testing.T) {
	mk := func(gen, obs int64, desired, updated, ready int) *rolloutObject {
		o := &rolloutObject{}
		o.Metadata.Generation = gen
		o.Status.ObservedGeneration = obs
		o.Status.DesiredNumberScheduled = desired
		o.Status.UpdatedNumberScheduled = updated
		o.Status.NumberReady = ready
		return o
	}
	cases := []struct {
		name string
		o    *rolloutObject
		want bool
	}{
		{"one node, no ready pod (what Helm --wait lets through)", mk(1, 1, 1, 1, 0), false},
		{"one node, ready", mk(1, 1, 1, 1, 1), true},
		{"old pod ready, new not updated", mk(2, 2, 1, 0, 1), false},
		{"spec not observed yet", mk(2, 1, 1, 1, 1), false},
		{"no capable node: nothing to wait for", mk(1, 1, 0, 0, 0), true},
	}
	for _, c := range cases {
		if got, _ := rolloutState("daemonsets", c.o); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRolloutStateDeployment(t *testing.T) {
	two := 2
	zero := 0
	mk := func(spec *int, gen, obs int64, replicas, updated, ready int) *rolloutObject {
		o := &rolloutObject{}
		o.Spec.Replicas = spec
		o.Metadata.Generation = gen
		o.Status.ObservedGeneration = obs
		o.Status.Replicas = replicas
		o.Status.UpdatedReplicas = updated
		o.Status.ReadyReplicas = ready
		return o
	}
	cases := []struct {
		name string
		o    *rolloutObject
		want bool
	}{
		{"default one replica, ready", mk(nil, 1, 1, 1, 1, 1), true},
		{"default one replica, not ready", mk(nil, 1, 1, 1, 1, 0), false},
		{"rolling: old and new pods both counted", mk(nil, 2, 2, 2, 1, 1), false},
		{"two replicas, one ready", mk(&two, 1, 1, 2, 2, 1), false},
		{"two replicas, both ready", mk(&two, 1, 1, 2, 2, 2), true},
		{"scaled to zero", mk(&zero, 1, 1, 0, 0, 0), true},
	}
	for _, c := range cases {
		if got, _ := rolloutState("deployments", c.o); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// fakeRolloutAPI serves the controller Deployment as ready and the node DaemonSet as not ready until `readyAfter` GETs of it.
func fakeRolloutAPI(t *testing.T, readyAfter int32, missingNode bool) (*kube.Client, *int32) {
	t.Helper()
	var nodeGets int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/deployments/kairon-controller"):
			_, _ = fmt.Fprint(w, `{"metadata":{"generation":1},"spec":{"replicas":1},"status":{"observedGeneration":1,"replicas":1,"updatedReplicas":1,"readyReplicas":1}}`)
		case strings.HasSuffix(r.URL.Path, "/daemonsets/kairon-node"):
			if missingNode {
				http.NotFound(w, r)
				return
			}
			n := atomic.AddInt32(&nodeGets, 1)
			ready := 0
			if n > readyAfter {
				ready = 1
			}
			_, _ = fmt.Fprintf(w, `{"metadata":{"generation":1},"status":{"observedGeneration":1,"desiredNumberScheduled":1,"updatedNumberScheduled":1,"numberReady":%d}}`, ready)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &kube.Client{BaseURL: srv.URL, HTTP: srv.Client()}, &nodeGets
}

func TestWaitWorkloadsRolledOutWaitsForTheNode(t *testing.T) {
	kc, gets := fakeRolloutAPI(t, 2, false)
	if err := waitWorkloadsRolledOut(context.Background(), kc, "kairon-system", 5*time.Second, 5*time.Millisecond); err != nil {
		t.Fatalf("expected success once the node is ready: %v", err)
	}
	if n := atomic.LoadInt32(gets); n < 3 {
		t.Fatalf("returned after %d GETs of the DaemonSet; it must keep polling while 0 pods are ready", n)
	}
}

func TestWaitWorkloadsRolledOutTimesOutNamingTheWorkload(t *testing.T) {
	kc, _ := fakeRolloutAPI(t, 1<<30, false)
	err := waitWorkloadsRolledOut(context.Background(), kc, "kairon-system", 80*time.Millisecond, 5*time.Millisecond)
	if err == nil {
		t.Fatal("expected a timeout")
	}
	for _, want := range []string{"kairon-node", "ready 0/1", "timed out"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "kairon-controller") {
		t.Errorf("the ready controller must not be listed: %v", err)
	}
}

func TestWaitWorkloadsRolledOutSkipsAbsentWorkloads(t *testing.T) {
	kc, _ := fakeRolloutAPI(t, 0, true)
	if err := waitWorkloadsRolledOut(context.Background(), kc, "kairon-system", time.Second, 5*time.Millisecond); err != nil {
		t.Fatalf("a 404 workload (binary or systemd node) must not block --wait: %v", err)
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zyvorai/kairon/internal/kaironctl/style"
	"github.com/zyvorai/kairon/internal/kube"
)

// Helm's own --wait counts a DaemonSet as ready when numberReady >= desired - maxUnavailable. The chart's DaemonSet
// uses the default maxUnavailable of 1, so on a one-node cluster Helm returns while kairon-node has no ready pod, and
// the next `kaironctl doctor` or `selftest` reports "Node agent ready 0/1". After Helm succeeds, --wait therefore also
// waits for the controller Deployment and the node DaemonSet to finish rolling out.

// rolloutTargets are the workloads `install --wait` and `upgrade --wait` wait for.
var rolloutTargets = []struct{ Kind, Name string }{
	{"deployments", "kairon-controller"},
	{"daemonsets", "kairon-node"},
}

// waitReadyFn is overridden in tests.
var waitReadyFn = func(ctx context.Context, h *helmInstallOpts) error {
	kc, err := newKubeClient()
	if err != nil {
		return err
	}
	return waitWorkloadsRolledOut(ctx, kc, h.Namespace, h.Timeout, 2*time.Second)
}

type rolloutObject struct {
	Metadata struct {
		Generation int64 `json:"generation"`
	} `json:"metadata"`
	Spec struct {
		Replicas *int `json:"replicas"`
	} `json:"spec"`
	Status struct {
		ObservedGeneration     int64 `json:"observedGeneration"`
		Replicas               int   `json:"replicas"`
		UpdatedReplicas        int   `json:"updatedReplicas"`
		ReadyReplicas          int   `json:"readyReplicas"`
		DesiredNumberScheduled int   `json:"desiredNumberScheduled"`
		UpdatedNumberScheduled int   `json:"updatedNumberScheduled"`
		NumberReady            int   `json:"numberReady"`
	} `json:"status"`
}

// rolloutState reports whether the workload has finished rolling out, with a short status for the timeout message.
func rolloutState(kind string, o *rolloutObject) (bool, string) {
	if o.Status.ObservedGeneration < o.Metadata.Generation {
		return false, "the controller has not seen the latest spec yet"
	}
	if kind == "daemonsets" {
		s := o.Status
		if s.DesiredNumberScheduled == 0 {
			// No node carries the kairon.zyvor.dev/capable label (yet): there is nothing to wait for.
			return true, "no capable node"
		}
		ok := s.UpdatedNumberScheduled == s.DesiredNumberScheduled && s.NumberReady == s.DesiredNumberScheduled
		return ok, fmt.Sprintf("ready %d/%d, updated %d/%d", s.NumberReady, s.DesiredNumberScheduled, s.UpdatedNumberScheduled, s.DesiredNumberScheduled)
	}
	want := 1
	if o.Spec.Replicas != nil {
		want = *o.Spec.Replicas
	}
	s := o.Status
	if want == 0 {
		return true, "scaled to zero"
	}
	// Replicas == UpdatedReplicas means the old ReplicaSet's pods are gone.
	ok := s.UpdatedReplicas == want && s.Replicas == want && s.ReadyReplicas >= want
	return ok, fmt.Sprintf("ready %d/%d, updated %d/%d", s.ReadyReplicas, want, s.UpdatedReplicas, want)
}

// waitWorkloadsRolledOut polls until every rolloutTargets workload that exists has rolled out, or the timeout passes.
func waitWorkloadsRolledOut(ctx context.Context, kc *kube.Client, ns string, timeout, interval time.Duration) error {
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	style.Log(style.EmojiInfo, "Waiting for kairon-controller and kairon-node to be ready…")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	last := map[string]string{} // the latest real status per workload, for the timeout message
	for {
		pending := map[string]string{}
		interrupted := false
		for _, t := range rolloutTargets {
			var o rolloutObject
			path := fmt.Sprintf("/apis/apps/v1/namespaces/%s/%s/%s", ns, t.Kind, t.Name)
			if err := kubeGetJSON(ctx, kc, path, &o); err != nil {
				var ae *kube.APIError
				switch {
				case errors.As(err, &ae) && ae.StatusCode == 404:
					delete(last, t.Name)
					continue // not part of this install (for example a binary/systemd node)
				case ctx.Err() != nil:
					// The overall deadline cut this request off: keep the last real status instead of that error,
					// and do not count the workload as ready.
					interrupted = true
					if d, ok := last[t.Name]; ok {
						pending[t.Name] = d
					}
				default:
					pending[t.Name] = err.Error()
					last[t.Name] = err.Error()
				}
				continue
			}
			if ok, detail := rolloutState(t.Kind, &o); !ok {
				pending[t.Name] = detail
				last[t.Name] = detail
			} else {
				delete(last, t.Name)
			}
		}
		if len(pending) == 0 && !interrupted {
			return nil
		}
		select {
		case <-ctx.Done():
			var parts []string
			for _, t := range rolloutTargets {
				if d, ok := pending[t.Name]; ok {
					parts = append(parts, fmt.Sprintf("%s: %s", t.Name, d))
				}
			}
			if len(parts) == 0 {
				parts = append(parts, "no workload status could be read before the deadline")
			}
			return fmt.Errorf("timed out after %s waiting for the rollout (%s); see kaironctl logs node --previous and kaironctl events", timeout, strings.Join(parts, "; "))
		case <-time.After(interval):
		}
	}
}

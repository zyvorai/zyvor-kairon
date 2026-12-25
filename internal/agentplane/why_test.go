// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agentplane

import (
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

var now = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

func TestWhy(t *testing.T) {
	old, young := now.Add(-time.Hour), now.Add(-time.Minute)
	machine := func(edit func(*DiagnoseFacts)) DiagnoseFacts {
		f := DiagnoseFacts{Kind: "Machine", Name: "m", Phase: "Pending", PowerState: "Running", Created: old, Now: now}
		edit(&f)
		return f
	}
	cond := func(typ, status, reason, msg string) []FactCondition {
		return []FactCondition{{Type: typ, Status: status, Reason: reason, Message: msg, Since: young}}
	}
	for name, tc := range map[string]struct {
		facts    DiagnoseFacts
		fine     bool
		known    bool
		waiting  bool
		sentence string
		evidence string
	}{
		"running": {facts: machine(func(f *DiagnoseFacts) { f.Phase = "Running" }), fine: true},
		"stopped as asked": {facts: machine(func(f *DiagnoseFacts) {
			f.Phase, f.PowerState, f.Conditions = "Stopped", "Stopped", cond("Ready", "False", "PoweredOff", "")
		}), fine: true},
		"on its way down": {facts: machine(func(f *DiagnoseFacts) { f.Phase, f.PowerState = "Running", "Stopped" }), fine: true},
		"unschedulable": {facts: machine(func(f *DiagnoseFacts) {
			f.Conditions = cond("Scheduled", "False", "Unschedulable", "no ready node matches")
		}), known: true, sentence: "No node can take it: no ready node matches."},
		"quota": {facts: machine(func(f *DiagnoseFacts) {
			f.Conditions = cond("Scheduled", "False", "QuotaBlocked", "quota q: cpu")
		}), known: true, sentence: "MachineQuota"},
		"image": {facts: machine(func(f *DiagnoseFacts) { f.Message = `waiting for MachineImage "x"` }), known: true, sentence: `MachineImage "x"`},
		"agent error": {facts: machine(func(f *DiagnoseFacts) {
			f.Phase, f.NodeName, f.Conditions = "Error", "n1", cond("Ready", "False", "ReconcileFailed", "boom")
		}), known: true, sentence: "kairon-node on n1 could not bring it to the requested state: boom."},
		"node down hides a stale Running": {facts: machine(func(f *DiagnoseFacts) {
			f.Phase, f.NodeName, f.Node = "Running", "n1", &NodeFact{Name: "n1", Found: true, Ready: "Unknown"}
		}), known: true, sentence: "node n1 is not Ready", evidence: "node n1: Ready=Unknown"},
		"just created":   {facts: machine(func(f *DiagnoseFacts) { f.Created = young }), known: true, waiting: true},
		"no status":      {facts: machine(func(f *DiagnoseFacts) {}), sentence: "unknown"},
		"placed, silent": {facts: machine(func(f *DiagnoseFacts) { f.NodeName = "n1" }), sentence: "unknown"},
		"failed, silent": {facts: machine(func(f *DiagnoseFacts) {
			f.Phase, f.Events = "Failed", []FactEvent{{Type: "Warning", Reason: "Odd", Message: "raw text"}}
		}), sentence: "unknown", evidence: "event Odd (x1): raw text"},
		"deleting, node unreachable": {facts: machine(func(f *DiagnoseFacts) {
			f.DeletedAt, f.Finalizers, f.NodeName = old, []string{model.Finalizer}, "n1"
			f.Conditions = cond("NodeUnreachable", "True", "AgentLivenessStale", "")
		}), known: true, sentence: "node n1 is unreachable"},
		"deleting, foreign finalizer": {facts: machine(func(f *DiagnoseFacts) { f.DeletedAt, f.Finalizers = old, []string{"x/y"} }), known: true, sentence: "x/y"},
		"deleting, teardown error": {facts: machine(func(f *DiagnoseFacts) {
			f.DeletedAt, f.Finalizers = old, []string{model.Finalizer}
			f.Conditions = cond("Ready", "False", "ReconcileFailed", "refusing to delete")
		}), known: true, sentence: "refusing to delete"},
		"deleting, silent":  {facts: machine(func(f *DiagnoseFacts) { f.DeletedAt, f.Finalizers = old, []string{model.Finalizer} }), sentence: "unknown"},
		"migration blocked": {facts: DiagnoseFacts{Kind: "Migration", Phase: "Blocked", Message: "no target"}, known: true, sentence: "no target"},
		"migration done":    {facts: DiagnoseFacts{Kind: "Migration", Phase: "Succeeded"}, fine: true},
		"migration slow":    {facts: DiagnoseFacts{Kind: "Migration", Phase: "Running", Created: old, Now: now}, sentence: "unknown"},
		"snapshot failed":   {facts: DiagnoseFacts{Kind: "Snapshot", Phase: "Failed", Message: "class missing"}, known: true, sentence: "class missing"},
		"snapshot done":     {facts: DiagnoseFacts{Kind: "Snapshot", Phase: "Succeeded"}, fine: true},
	} {
		t.Run(name, func(t *testing.T) {
			v := Why(tc.facts)
			if tc.fine {
				if v != nil {
					t.Fatalf("want nothing, got %+v", v)
				}
				return
			}
			if v == nil {
				t.Fatal("want a verdict")
			}
			if v.Known != tc.known || v.Waiting != tc.waiting || !strings.Contains(v.Sentence, tc.sentence) || v.Fix == "" {
				t.Fatalf("got %+v", v)
			}
			if !strings.Contains(strings.Join(v.Evidence, "\n"), tc.evidence) {
				t.Fatalf("evidence %q lacks %q", v.Evidence, tc.evidence)
			}
		})
	}
}

func TestDiagnoseDoesNotCallAFailedReadHealthy(t *testing.T) {
	d := Diagnose(DiagnoseFacts{Kind: "Machine", Name: "m", Phase: "Running", PowerState: "Running", Unread: []string{"events (not permitted)"}})
	if d.Healthy || !strings.Contains(d.Summary, "could not read events (not permitted)") {
		t.Fatalf("got %+v", d)
	}
}

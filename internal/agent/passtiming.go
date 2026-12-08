// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"strings"
	"time"
)

// slowPass is how long a reconcile pass may take before its phases are
// logged: a power change waits for the pass in progress.
const slowPass = 2 * time.Second

type passPhase struct {
	name string
	d    time.Duration
}

// passTimer splits one reconcile pass into phases.
type passTimer struct {
	start, last time.Time
	phases      []passPhase
	machine     string
	machineTime time.Duration
}

func newPassTimer() *passTimer {
	now := time.Now()
	return &passTimer{start: now, last: now}
}

// mark ends the phase running since the previous mark.
func (t *passTimer) mark(name string) {
	now := time.Now()
	t.phases = append(t.phases, passPhase{name, now.Sub(t.last)})
	t.last = now
}

// sawMachine keeps the slowest Machine of the pass.
func (t *passTimer) sawMachine(name string, d time.Duration) {
	if d > t.machineTime {
		t.machine, t.machineTime = name, d
	}
}

// reportPass publishes the phase durations and logs them for a slow pass.
func (a *Agent) reportPass(t *passTimer) {
	parts := make([]string, 0, len(t.phases))
	for _, p := range t.phases {
		if a.Metrics != nil {
			a.Metrics.ObserveReconcilePhase(p.name, p.d)
		}
		parts = append(parts, p.name+"="+p.d.Round(time.Millisecond).String())
	}
	total := t.last.Sub(t.start)
	if total < slowPass {
		return
	}
	a.log().Warn("slow reconcile pass", "total", total.Round(time.Millisecond).String(), "phases", strings.Join(parts, " "),
		"slowestMachine", t.machine, "slowestMachineTime", t.machineTime.Round(time.Millisecond).String())
}

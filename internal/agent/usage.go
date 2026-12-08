// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"fmt"
	"hash/fnv"
	"sync"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/model"
)

// DefaultUsageRefreshInterval is how often kairon-node writes
// status.resourceUsage when nothing else changed.
const DefaultUsageRefreshInterval = time.Minute

// usageSettle is how long after a start no sample is published: the first
// reads see only a few MiB of what the VM is about to hold.
const usageSettle = 30 * time.Second

// sampleUsage reads the runtime's stats into status. Best effort and purely
// observational: on failure (e.g. a FluxVM without the endpoint) it returns
// nil and leaves status alone.
func (a *Agent) sampleUsage(ctx context.Context, runtimeID string, status *model.MachineStatus) *fluxvm.Stats {
	stats, err := a.Flux.GetStats(ctx, runtimeID)
	if err != nil {
		return nil
	}
	status.ResourceUsage = &model.ResourceUsage{
		CPUPercent: stats.CPUUsagePercent, MemoryBytes: stats.MemoryUsageBytes,
		DiskReadBytes: stats.DiskReadBytes, DiskWriteBytes: stats.DiskWriteBytes,
		SampleTime: time.Now().UTC().Format(time.RFC3339),
	}
	return stats
}

// holdBootUsage keeps samples out of status for usageSettle after m's runtime
// started, which also clears what an earlier run left there. Prometheus still
// gets them.
func (a *Agent) holdBootUsage(m model.Machine, started bool, status *model.MachineStatus, now time.Time) {
	switch m.Status.Phase {
	case "Pending", "Starting", "Halted", "Stopped", "Hibernated":
		started = true // e.g. an asynchronous create that is now Running
	}
	key := m.Namespace() + "/" + m.Metadata.Name
	a.usage.mu.Lock()
	if started {
		if a.usage.started == nil {
			a.usage.started = map[string]time.Time{}
		}
		a.usage.started[key] = now
		delete(a.usage.written, key) // write as soon as it has settled
	}
	at, ok := a.usage.started[key]
	held := ok && now.Sub(at) < usageSettle
	if !held {
		delete(a.usage.started, key)
	}
	a.usage.mu.Unlock()
	if held {
		if a.Metrics != nil {
			a.Metrics.ObserveMachineResourceUsage(m.Namespace(), m.Metadata.Name, status.ResourceUsage)
		}
		status.ResourceUsage = nil
	}
}

// ValidateUsageRefreshInterval rejects intervals that would hammer the API
// server, or let samples pass model.UsageMaxAge between two refreshes.
func ValidateUsageRefreshInterval(d time.Duration) error {
	if d != 0 && (d < 10*time.Second || d > 2*time.Minute) {
		return fmt.Errorf("--usage-refresh-interval must be 0 or between 10s and 2m, got %s", d)
	}
	return nil
}

// usageRounds tracks which Machines had usage written in the current round.
// Rounds are shared by every Machine on the node: each write wakes this
// node's reconcile through its own watch, so refreshes spread over the
// interval would keep it reconciling back to back. Kept in memory as well as
// read from sampleTime, which an API server with an old CRD drops.
type usageRounds struct {
	mu      sync.Mutex
	round   int64
	written map[string]bool
	started map[string]time.Time // recent starts, see holdBootUsage
}

// usageRound numbers the interval at falls in, offset by node name so the
// nodes of a cluster do not all write at the same moment.
func (a *Agent) usageRound(at time.Time) int64 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(a.NodeName))
	offset := time.Duration(h.Sum32()) % a.UsageRefreshInterval
	return at.Add(offset).UnixNano() / int64(a.UsageRefreshInterval)
}

// noteUsageWritten records that usage is now stored for m's current round.
func (a *Agent) noteUsageWritten(m model.Machine, usage *model.ResourceUsage) {
	if a.UsageRefreshInterval <= 0 || usage == nil {
		return
	}
	at, err := time.Parse(time.RFC3339, usage.SampleTime)
	if err != nil {
		return
	}
	round := a.usageRound(at)
	a.usage.mu.Lock()
	defer a.usage.mu.Unlock()
	if round > a.usage.round || a.usage.written == nil {
		a.usage.round, a.usage.written = round, map[string]bool{}
	}
	if round == a.usage.round {
		a.usage.written[m.Namespace()+"/"+m.Metadata.Name] = true
	}
}

// refreshUsage writes only status.resourceUsage, for a sample taken this
// tick whose Machine has nothing stored for the current round. Best effort:
// a failed write is retried next tick and never fails the reconcile.
func (a *Agent) refreshUsage(ctx context.Context, m model.Machine, usage *model.ResourceUsage) {
	if a.UsageRefreshInterval <= 0 || usage == nil {
		return
	}
	at, err := time.Parse(time.RFC3339, usage.SampleTime)
	if err != nil {
		return
	}
	round := a.usageRound(at)
	if old := m.Status.ResourceUsage; old != nil {
		if old.SampleTime == usage.SampleTime {
			return // carried over, not a new sample
		}
		if prev, err := time.Parse(time.RFC3339, old.SampleTime); err == nil && a.usageRound(prev) == round {
			return
		}
	}
	a.usage.mu.Lock()
	done := a.usage.round == round && a.usage.written[m.Namespace()+"/"+m.Metadata.Name]
	a.usage.mu.Unlock()
	if done {
		return
	}
	if err := a.Kube.PatchMachineStatusFields(ctx, m.Namespace(), m.Metadata.Name, map[string]any{"resourceUsage": usage}); err != nil {
		a.log().Warn("resource usage write failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", err)
		return
	}
	a.noteUsageWritten(m, usage)
}

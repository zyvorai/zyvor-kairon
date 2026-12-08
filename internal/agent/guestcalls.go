// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"sync"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/model"
)

// A guest agent that is not there does not refuse a call: FluxVM waits for a
// reply (30s) until kairon-node's own client gives up (20s). Reconcile is
// serial, so a call made on the loop holds up every Machine on the node.
// Calls into a guest therefore run in their own goroutine, and the loop
// waits only briefly for them: long enough for an agent that is there.
const guestCallWait = 500 * time.Millisecond

// A guest that did not answer is asked for its addresses again after
// guestQueryRetryMin, doubling up to guestQueryRetryMax.
const (
	guestQueryRetryMin = 10 * time.Second
	guestQueryRetryMax = time.Minute
)

type guestState struct {
	mu sync.Mutex
	// busy holds the keys of offLoop calls still running.
	busy map[string]bool
	// queries is keyed by "namespace/name".
	queries map[string]*guestQuery
}

// guestQuery is the address query of one VMM process.
type guestQuery struct {
	runtimeID string
	pid       int
	// done is nil when no query is outstanding. ifaces and err are only
	// read after it is closed.
	done     chan struct{}
	ifaces   []fluxvm.QgaNetworkInterface
	err      error
	failures int
	retryAt  time.Time
}

// guestInterfaces asks rec's guest agent for its network interfaces without
// letting a silent agent hold up the loop. answered is false while there is
// no answer yet; a late answer is returned by a later pass.
func (a *Agent) guestInterfaces(ctx context.Context, m model.Machine, rec *fluxvm.Record) (ifaces []fluxvm.QgaNetworkInterface, answered bool) {
	key := m.Namespace() + "/" + m.Metadata.Name
	a.guests.mu.Lock()
	if a.guests.queries == nil {
		a.guests.queries = map[string]*guestQuery{}
	}
	q := a.guests.queries[key]
	// A new runtime or VMM process must not receive the old one's answer.
	if q == nil || q.runtimeID != rec.ID() || q.pid != rec.PID {
		q = &guestQuery{runtimeID: rec.ID(), pid: rec.PID}
		a.guests.queries[key] = q
	}
	a.guests.mu.Unlock()

	// Only the reconcile goroutine touches q beyond what the query writes.
	var wait time.Duration
	if q.done == nil {
		if time.Now().Before(q.retryAt) {
			return nil, false
		}
		if q.failures == 0 {
			wait = guestCallWait
		}
		done := make(chan struct{})
		q.done = done
		go func(id string, kick func()) {
			start := time.Now()
			ifaces, err := a.Flux.QGANetworkInterfaces(ctx, id)
			q.ifaces, q.err = ifaces, err
			close(done)
			// Nobody was waiting any more: publish the answer promptly.
			if err == nil && time.Since(start) >= guestCallWait && kick != nil {
				kick()
			}
		}(rec.ID(), a.kick)
	}
	if !closedWithin(q.done, wait) {
		return nil, false
	}
	q.done = nil
	if q.err != nil {
		q.failures++
		delay := guestQueryRetryMin << min(q.failures-1, 8)
		q.retryAt = time.Now().Add(min(delay, guestQueryRetryMax))
		a.log().Debug("qga guest IP resolution failed, will retry", "machine", m.Metadata.Name, "error", q.err)
		return nil, false
	}
	q.failures, q.retryAt = 0, time.Time{}
	return q.ifaces, true
}

// pruneGuestQueries forgets Machines that left this node.
func (a *Agent) pruneGuestQueries(machines []model.Machine) {
	keep := make(map[string]bool, len(machines))
	for _, m := range machines {
		keep[m.Namespace()+"/"+m.Metadata.Name] = true
	}
	a.guests.mu.Lock()
	defer a.guests.mu.Unlock()
	for key := range a.guests.queries {
		if !keep[key] {
			delete(a.guests.queries, key)
		}
	}
}

// offLoop runs fn in its own goroutine and waits up to guestCallWait for it.
// While fn runs, further calls with the same key do nothing, which keeps the
// calls for one key in order. fn must not touch state owned by the loop.
func (a *Agent) offLoop(key string, fn func()) {
	a.guests.mu.Lock()
	if a.guests.busy[key] {
		a.guests.mu.Unlock()
		return
	}
	if a.guests.busy == nil {
		a.guests.busy = map[string]bool{}
	}
	a.guests.busy[key] = true
	a.guests.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			a.guests.mu.Lock()
			delete(a.guests.busy, key)
			a.guests.mu.Unlock()
		}()
		fn()
	}()
	closedWithin(done, guestCallWait)
}

// closedWithin reports whether done is closed within d (0: already).
func closedWithin(done <-chan struct{}, d time.Duration) bool {
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-done:
			return true
		case <-t.C:
		}
	}
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package fluxvm

import (
	"context"
	"errors"
	"sync"
	"time"
)

// RestoreInProgress is the lock owner of a RestoreSnapshot call.
const RestoreInProgress = "restore"

// ErrRestoreInProgress refuses a second restore of the same VM.
var ErrRestoreInProgress = errors.New("a checkpoint restore of this VM is already in progress")

// runtimeLocks serialises the multi-step operations on one VM within this
// process. kairon-node's reconcile loop and its console relay share one
// Client, so a restore and the reconcile never act on a VM at the same time.
type runtimeLocks struct {
	mu    sync.Mutex
	owner map[string]string
}

// TryLockRuntime takes id for owner, or reports false when it is taken.
func (c *Client) TryLockRuntime(id, owner string) (release func(), ok bool) {
	l := &c.locks
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.owner[id] != "" {
		return nil, false
	}
	if l.owner == nil {
		l.owner = map[string]string{}
	}
	l.owner[id] = owner
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.owner, id)
	}, true
}

// RuntimeLockOwner is who holds id, or "".
func (c *Client) RuntimeLockOwner(id string) string {
	c.locks.mu.Lock()
	defer c.locks.mu.Unlock()
	return c.locks.owner[id]
}

// lockForRestore waits for a reconcile pass to let go of id.
func (c *Client) lockForRestore(ctx context.Context, id string) (func(), error) {
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if release, ok := c.TryLockRuntime(id, RestoreInProgress); ok {
			return release, nil
		}
		if c.RuntimeLockOwner(id) == RestoreInProgress {
			return nil, ErrRestoreInProgress
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

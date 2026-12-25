// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kube

import (
	"context"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

// ChangeMachineLifetime moves a Machine's expiry `extend` later, or with
// keepForever removes spec.lifecycle.maxLifetimeSeconds. It returns the
// Machine as changed. The patch carries the resourceVersion it was computed
// from, so two extensions cannot silently collapse into one; status writes
// bump that version often, hence the retries.
func (c *Client) ChangeMachineLifetime(ctx context.Context, ns, name string, extend time.Duration, keepForever bool) (model.Machine, error) {
	for attempt := 1; ; attempt++ {
		m, err := c.GetMachine(ctx, ns, name)
		if err != nil {
			return m, err
		}
		if m.Metadata.DeletionTimestamp != nil {
			return m, model.ErrBeingDeleted
		}
		var seconds int64
		if !keepForever {
			if seconds, err = m.ExtendedLifetimeSeconds(extend, time.Now()); err != nil {
				return m, err
			}
		} else if m.Spec.Lifecycle == nil || m.Spec.Lifecycle.MaxLifetimeSeconds == 0 {
			return m, nil
		}
		var value any // nil removes the field under JSON merge patch
		if !keepForever {
			value = seconds
		}
		patch := map[string]any{"spec": map[string]any{"lifecycle": map[string]any{"maxLifetimeSeconds": value}}}
		if m.Metadata.ResourceVersion != "" {
			patch["metadata"] = map[string]any{"resourceVersion": m.Metadata.ResourceVersion}
		}
		err = c.PatchMachine(ctx, ns, name, patch)
		if err == nil {
			// ExtendedLifetimeSeconds and ExpiresAt succeeded on a non-nil spec.lifecycle.
			l := *m.Spec.Lifecycle
			l.MaxLifetimeSeconds = seconds
			m.Spec.Lifecycle = &l
			return m, nil
		}
		if attempt >= 5 || !IsConflict(err) {
			return m, err
		}
	}
}

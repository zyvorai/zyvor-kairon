// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"errors"
	"testing"
	"time"
)

func TestExpiresAtAndExtension(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	machine := func(seconds int64, created time.Time) Machine {
		return Machine{
			Metadata: ObjectMeta{CreationTimestamp: created},
			Spec:     MachineSpec{Lifecycle: &LifecycleSpec{MaxLifetimeSeconds: seconds}},
		}
	}

	// Created an hour ago with 2h: 1h left. Adding 2h leaves 3h, so the
	// maximum becomes 4h (not 2h, and not 2h from now).
	m := machine(7200, now.Add(-time.Hour))
	at, ok := m.ExpiresAt()
	if !ok || !at.Equal(now.Add(time.Hour)) {
		t.Fatalf("expires %v %v", at, ok)
	}
	got, err := m.ExtendedLifetimeSeconds(2*time.Hour, now)
	if err != nil || got != 14400 {
		t.Fatalf("extended to %d, %v; want 14400", got, err)
	}
	m.Spec.Lifecycle.MaxLifetimeSeconds = got
	if at, _ = m.ExpiresAt(); !at.Equal(now.Add(3 * time.Hour)) {
		t.Fatalf("new expiry %v", at)
	}

	// Already past due (not deleted yet): the extension counts from now,
	// otherwise 1h on a Machine 5h over would still leave it expired.
	late := machine(3600, now.Add(-6*time.Hour))
	got, err = late.ExtendedLifetimeSeconds(time.Hour, now.Add(500*time.Millisecond))
	if err != nil || got != 7*3600+1 {
		t.Fatalf("overdue extended to %d, %v; want %d (rounded up)", got, err, 7*3600+1)
	}

	// A claimed pool member counts from the binding.
	claimed := machine(3600, now.Add(-24*time.Hour))
	claimed.Metadata.Annotations = map[string]string{AnnotationLifecycleStart: now.Add(-30 * time.Minute).Format(time.RFC3339)}
	if at, _ = claimed.ExpiresAt(); !at.Equal(now.Add(30 * time.Minute)) {
		t.Fatalf("claimed expires %v", at)
	}
	if got, err = claimed.ExtendedLifetimeSeconds(time.Hour, now); err != nil || got != 7200 {
		t.Fatalf("claimed extended to %d, %v", got, err)
	}

	warm := machine(60, now.Add(-time.Hour))
	warm.Metadata.Labels = map[string]string{LabelPoolState: PoolStateWarm}
	deleting := machine(60, now)
	deleting.Metadata.DeletionTimestamp = &now
	for name, tc := range map[string]struct {
		m    Machine
		want error
	}{
		"no lifecycle": {Machine{Metadata: ObjectMeta{CreationTimestamp: now}}, ErrNoExpiry},
		"zero":         {machine(0, now), ErrNoExpiry},
		"warm member":  {warm, ErrNoExpiry},
		"deleting":     {deleting, ErrBeingDeleted},
	} {
		if _, err := tc.m.ExtendedLifetimeSeconds(time.Hour, now); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}

	// A huge value must not overflow into "expired long ago".
	huge := machine(1<<62, now)
	if at, ok = huge.ExpiresAt(); !ok || !at.After(now) {
		t.Fatalf("huge lifetime expires %v", at)
	}
	if _, err := huge.ExtendedLifetimeSeconds(time.Hour, now); err == nil {
		t.Fatal("extending past the limit must fail")
	}
	for _, by := range []time.Duration{0, -time.Hour, MaxLifetimeLimit + time.Hour} {
		if _, err := m.ExtendedLifetimeSeconds(by, now); err == nil {
			t.Errorf("extension %s accepted", by)
		}
	}
}

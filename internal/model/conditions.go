// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"reflect"
	"slices"
	"time"
)

// FindCondition returns the first Condition of the given Type, if any.
func FindCondition(conditions []Condition, condType string) (Condition, bool) {
	for _, c := range conditions {
		if c.Type == condType {
			return c, true
		}
	}
	return Condition{}, false
}

// SetCondition upserts cond by Type, preserving other conditions in order.
// LastTransitionTime is bumped to now (UTC) only when Status or Reason
// change (or the type is new), so it means "since when has this been so,"
// not "when we last reconciled." A Message change alone does not move it:
// messages carry live numbers (CPU already assigned, error text), and timers
// such as the dashboard's unschedulable warning would never run out.
func SetCondition(conditions []Condition, cond Condition) []Condition {
	prev, found := FindCondition(conditions, cond.Type)
	if found && prev.Status == cond.Status && prev.Reason == cond.Reason {
		cond.LastTransitionTime = prev.LastTransitionTime
	} else if cond.LastTransitionTime.IsZero() {
		cond.LastTransitionTime = time.Now().UTC()
	}
	out := slices.Clone(conditions)
	replaced := false
	for i := range out {
		if out[i].Type == cond.Type {
			out[i] = cond
			replaced = true
		}
	}
	if !replaced {
		out = append(out, cond)
	}
	return out
}

// MachineStatusEqualIgnoringVolatile reports whether a and b describe the
// same meaningful Machine status. ResourceUsage is excluded: it is high-
// frequency observational data that must not drive continuous etcd writes.
// kairon-node refreshes it separately on a bounded interval.
func MachineStatusEqualIgnoringVolatile(a, b MachineStatus) bool {
	aCopy, bCopy := a, b
	aCopy.ResourceUsage = nil
	bCopy.ResourceUsage = nil
	return reflect.DeepEqual(aCopy, bCopy)
}

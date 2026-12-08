// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"encoding/json"
	"time"
)

// AnnotationRuntimeHold marks a Machine whose runtime somebody is stopping and
// starting on purpose, such as a VM-state checkpoint restore. Until it expires
// kairon-node leaves the runtime alone (deletion excepted): without it, the
// reconcile loop sees a stopped runtime for a Machine wanted Running and starts
// it in the middle of the operation. The value is a RuntimeHold in JSON. Whoever
// drives such an operation sets it before the first stop and removes it when
// done; if it dies first, the hold expires by itself.
const AnnotationRuntimeHold = "kairon.zyvor.dev/runtime-hold"

// MaxRuntimeHold is the furthest ahead a hold may expire. One claiming more is
// ignored, so a bad value cannot keep a Machine down.
const MaxRuntimeHold = 15 * time.Minute

// RuntimeHoldRestore is the Operation of a checkpoint restore.
const RuntimeHoldRestore = "restore"

// RuntimeHold is AnnotationRuntimeHold's value.
type RuntimeHold struct {
	Operation string    `json:"operation"`
	ID        string    `json:"id,omitempty"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// String is the annotation value.
func (h RuntimeHold) String() string {
	b, _ := json.Marshal(h)
	return string(b)
}

// ActiveRuntimeHold returns meta's hold if it is in force at now.
func ActiveRuntimeHold(meta ObjectMeta, now time.Time) (RuntimeHold, bool) {
	var h RuntimeHold
	if err := json.Unmarshal([]byte(meta.Annotations[AnnotationRuntimeHold]), &h); err != nil {
		return RuntimeHold{}, false
	}
	left := h.ExpiresAt.Sub(now)
	return h, left > 0 && left <= MaxRuntimeHold
}

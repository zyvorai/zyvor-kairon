// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"testing"
	"time"
)

func TestActiveRuntimeHold(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for value, want := range map[string]bool{
		RuntimeHold{Operation: "restore", ExpiresAt: now.Add(time.Minute)}.String():    true,
		RuntimeHold{Operation: "restore", ExpiresAt: now.Add(-time.Second)}.String():   false,
		RuntimeHold{Operation: "restore", ExpiresAt: now.Add(24 * time.Hour)}.String(): false,
		RuntimeHold{Operation: "restore"}.String():                                     false,
		"true": false,
		"":     false,
	} {
		meta := ObjectMeta{Annotations: map[string]string{AnnotationRuntimeHold: value}}
		if _, got := ActiveRuntimeHold(meta, now); got != want {
			t.Errorf("ActiveRuntimeHold(%q) = %v, want %v", value, got, want)
		}
	}
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

// Drain protection (docs/guides/node-drain.md).
const (
	// AnnotationEvictionStrategy, as an annotation or a label on a Machine,
	// says what happens to it when its node is cordoned or drained. The
	// annotation wins; the label exists because a MachineSet template
	// carries labels only.
	AnnotationEvictionStrategy = "kairon.zyvor.dev/eviction-strategy"
	// AnnotationDrainProtection set to DrainProtectionDisabled on a Node
	// releases its guard Pod whatever its Machines ask for.
	AnnotationDrainProtection = "kairon.zyvor.dev/drain-protection"
	DrainProtectionDisabled   = "disabled"
	// AnnotationEvictionAttemptedAt is the per-Machine retry cooldown for
	// drain-triggered migrations, RFC3339 UTC.
	AnnotationEvictionAttemptedAt = "kairon.zyvor.dev/eviction-attempted-at"
	// LabelDrainGuard marks a guard Pod and its PodDisruptionBudget; the
	// value identifies the node.
	LabelDrainGuard = "kairon.zyvor.dev/drain-guard"
	// AnnotationDrainNode and AnnotationDrainStatus on a guard Pod name its
	// node and say what is holding it.
	AnnotationDrainNode   = "kairon.zyvor.dev/drain-node"
	AnnotationDrainStatus = "kairon.zyvor.dev/drain-status"
)

// Values of AnnotationEvictionStrategy.
const (
	EvictionNone  = "none"
	EvictionBlock = "block"
	EvictionCold  = "cold"
	EvictionLive  = "live"
)

// ValidEvictionStrategy reports whether s is a known strategy.
func ValidEvictionStrategy(s string) bool {
	switch s {
	case EvictionNone, EvictionBlock, EvictionCold, EvictionLive:
		return true
	}
	return false
}

// EvictionStrategy is m's strategy, or fallback when m sets none. An unknown
// value is EvictionBlock: a typo must not remove protection.
func (m Machine) EvictionStrategy(fallback string) string {
	s := m.Metadata.Annotations[AnnotationEvictionStrategy]
	if s == "" {
		s = m.Metadata.Labels[AnnotationEvictionStrategy]
	}
	if s == "" {
		s = fallback
	}
	if s == "" {
		return EvictionNone
	}
	if !ValidEvictionStrategy(s) {
		return EvictionBlock
	}
	return s
}

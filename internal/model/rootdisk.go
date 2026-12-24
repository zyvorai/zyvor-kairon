// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// KeptDiskBlocksMove says why a Machine with a kept disk cannot be moved cold.
const KeptDiskBlocksMove = "the root disk exists only on the source node and a cold move would boot a new one from the image; set spec.image.onStop: Discard to allow that, or use a spec.volumes boot disk"

// spec.image.onStop values. Empty means Keep.
const (
	DiskOnStopKeep    = "Keep"
	DiskOnStopDiscard = "Discard"
)

// RootDiskStatus records the node-local root disk kairon-node is keeping for a
// Machine that boots from spec.image.
type RootDiskStatus struct {
	// NodeName is the node whose FluxVM holds the disk.
	NodeName string `json:"nodeName,omitempty"`
	// Image is a fingerprint of the spec.image the disk was made from.
	Image string `json:"image,omitempty"`
}

// KeepsRootDisk reports whether m's node-local root disk survives Stop. A
// spec.volumes disk is not node-local; sandboxes and ttlSeconds Machines are
// short-lived by design (FluxVM removes a VM with its TTL).
func (m Machine) KeepsRootDisk() bool {
	return len(m.Spec.Volumes) == 0 && m.Spec.Sandbox == nil && m.Spec.TTLSeconds == 0 &&
		m.Spec.Image.OnStop != DiskOnStopDiscard
}

// HasKeptDisk reports whether m has a disk that only one node holds, which
// moving m to another node would leave behind.
func (m Machine) HasKeptDisk() bool {
	if !m.KeepsRootDisk() {
		return false
	}
	if m.Status.RootDisk != nil {
		return true
	}
	// Ran before kairon-node recorded status.rootDisk.
	switch m.Status.Phase {
	case "Running", "Paused", "Halted", "Stopped":
		return m.Status.RuntimeID != ""
	}
	return false
}

// RootImageKey fingerprints what a root disk is made from. Fields that only
// tune the disk (diskSize, io) or its lifetime (onStop) do not count.
func RootImageKey(img ImageSpec) string {
	img.DiskSize, img.IO, img.OnStop, img.Storage = "", nil, "", ""
	raw, _ := json.Marshal(img)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

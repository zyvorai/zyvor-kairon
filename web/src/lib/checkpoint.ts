// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// One VM-state checkpoint as GET .../vm-snapshots returns it.
export interface Checkpoint {
  tag: string;
  created_at?: string;
  size_bytes?: number;
  has_memory?: boolean;
}

// Mirrors fluxvm.ValidSnapshotTag, which the server enforces.
export const validCheckpointTag = (tag: string): boolean => /^[A-Za-z0-9_-][A-Za-z0-9._-]{0,127}$/.test(tag);

// checkpointBlock says why checkpoints cannot be used at all here, or ''. The
// server enforces the same gates.
export function checkpointBlock(o: { consoleEnabled: boolean; admin: boolean; hasRuntime: boolean }): string {
  if (!o.consoleEnabled) return 'VM-state checkpoints need the console relay (console.enabled=true in the Helm values).';
  if (!o.admin) return 'VM-state checkpoints need an administrator account.';
  if (!o.hasRuntime) return 'This Machine has no runtime yet.';
  return '';
}

// restoreInProgress mirrors model.ActiveRuntimeHold for a checkpoint restore:
// kairon-ui marks the Machine while it stops and restarts it.
export function restoreInProgress(m: { metadata: { annotations?: Record<string, string> } }, now = Date.now()): boolean {
  try {
    const hold = JSON.parse(m.metadata.annotations?.['kairon.zyvor.dev/runtime-hold'] ?? '') as { operation?: string; expiresAt?: string };
    return hold.operation === 'restore' && Date.parse(hold.expiresAt ?? '') > now;
  } catch {
    return false;
  }
}

export const RESTORING_NOTE = 'Restoring a checkpoint: the VM is stopped and started again. Checkpoints are available once it finishes.';

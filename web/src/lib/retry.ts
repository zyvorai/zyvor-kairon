// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { Backup } from './backup';

export interface BackupRetry {
  quiesce?: string;
  mode?: string;
  parent?: string;
  policy?: string;
}

// backupRetry is the request that asks for a failed backup again through
// POST .../backups, or null when that route cannot express it (Atlas volumes,
// or an S3 target given directly rather than by a policy or parent).
export function backupRetry(b: Backup): BackupRetry | null {
  if (b.spec.atlas) return null;
  const quiesce = b.spec.quiesce || 'auto';
  if (!b.spec.target?.s3) return { quiesce };
  // A policy's target can always start a new full backup.
  if (b.spec.policyName) return { quiesce, policy: b.spec.policyName, mode: 'full' };
  if (b.spec.parent) return { quiesce, parent: b.spec.parent, mode: b.spec.mode || 'incremental' };
  return null;
}

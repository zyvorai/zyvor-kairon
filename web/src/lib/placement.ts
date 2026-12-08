// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { Machine } from '../types';

// unplacedReason says why a Machine with no node can be neither migrated nor
// snapshotted from the dashboard, or '' once it is placed.
export function unplacedReason(m: Machine): string {
  return m.spec.nodeName ? '' : 'Not placed on a node yet, so it cannot be migrated or snapshotted.';
}

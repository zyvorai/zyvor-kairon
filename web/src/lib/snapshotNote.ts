// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { MachineSnapshot } from '../types';

export const PVC_HINT = 'These machines boot from a local image. Snapshots need disks on a PVC with a CSI snapshot driver.';

/** The extra line shown under a snapshot's phase: status.message for Failed or not-yet-Ready snapshots, plus a PVC hint. */
export function snapshotNote(s: MachineSnapshot): { message: string; hint: string } | null {
  const message = s.status?.message?.trim() ?? '';
  if (!message) return null;
  if (s.status?.phase !== 'Failed' && s.status?.readyToUse) return null;
  return { message, hint: message.includes('PVC-backed') ? PVC_HINT : '' };
}

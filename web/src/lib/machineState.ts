// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { Machine } from '../types';
import { PVC_HINT } from './snapshotNote';

export const isDeleting = (m: { metadata: { deletionTimestamp?: string } }): boolean => !!m.metadata.deletionTimestamp;

// machinePhase is the phase the dashboard shows: an object being finalized says
// so (its status keeps the last phase until cleanup ends), and one nothing has
// reported on yet is Pending rather than Unknown.
export function machinePhase(m: Machine): string {
  if (isDeleting(m)) return 'Deleting';
  return m.status?.phase || 'Pending';
}

// rowPowerAction is the one power button a Machine's state allows, if any.
export function rowPowerAction(m: Machine): 'start' | 'stop' | 'resume' | null {
  if (isDeleting(m) || !m.status?.phase) return null;
  switch (m.status.phase) {
    case 'Running':
      return 'stop';
    case 'Paused':
      return 'resume';
    case 'Pending':
      // Already asked to run: Start would change nothing.
      return m.spec.powerState && m.spec.powerState !== 'Running' ? 'start' : null;
    default:
      return 'start';
  }
}

// snapshotBlock says why a MachineSnapshot of this Machine could only fail, or
// returns '' when one can be taken. Only PVC-backed spec.volumes are copied.
export function snapshotBlock(m: Machine): string {
  return m.spec.volumes?.length ? '' : `${m.metadata.name} has no PVC-backed volumes, so a snapshot of it can only fail. ${PVC_HINT}`;
}

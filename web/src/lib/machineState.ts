// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { Machine } from '../types';
import { unplacedReason } from './placement';
import { PVC_HINT } from './snapshotNote';

export const isDeleting = (m: { metadata: { deletionTimestamp?: string } }): boolean => !!m.metadata.deletionTimestamp;

// neverStarted mirrors model.Machine.NeverStarted: no node, no runtime and
// wanted in a power state the controller does not schedule, so no phase will be
// reported until it is started. There is nothing to resume: only Start works.
export function neverStarted(m: Machine): boolean {
  return !m.spec.nodeName && !m.status?.runtimeID && (!m.status?.phase || m.status.phase === 'Pending')
    && ['Stopped', 'Halted', 'Hibernated'].includes(m.spec.powerState ?? '');
}

// machinePhase is the phase the dashboard shows: an object being finalized says
// so (its status keeps the last phase until cleanup ends), one never started is
// Stopped, and any other that nothing has reported on yet is Pending rather
// than Unknown.
export function machinePhase(m: Machine): string {
  if (isDeleting(m)) return 'Deleting';
  if (neverStarted(m)) return 'Stopped';
  return m.status?.phase || 'Pending';
}

// rowPowerAction is the one power button a Machine's state allows, if any.
export function rowPowerAction(m: Machine): 'start' | 'stop' | 'resume' | null {
  if (isDeleting(m)) return null;
  if (neverStarted(m)) return 'start';
  if (!m.status?.phase) return null;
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

// snapshotBlock says why the dashboard offers no MachineSnapshot of this
// Machine, or '' when it does. It needs a node, and only PVC-backed
// spec.volumes are copied.
export function snapshotBlock(m: Machine): string {
  const unplaced = unplacedReason(m);
  if (unplaced) return unplaced;
  return m.spec.volumes?.length ? '' : `${m.metadata.name} has no PVC-backed volumes, so a snapshot of it can only fail. ${PVC_HINT}`;
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, it, expect } from 'vitest';
import { snapshotNote, PVC_HINT } from './snapshotNote';
import { MachineSnapshot } from '../types';

const snap = (status?: MachineSnapshot['status']): MachineSnapshot => ({ metadata: { name: 's' }, spec: { machineName: 'm' }, status });

describe('snapshotNote', () => {
  it('shows the message and PVC hint for a failed snapshot', () => {
    const n = snapshotNote(snap({ phase: 'Failed', message: 'machine has no PVC-backed spec.volumes to snapshot' }));
    expect(n).toEqual({ message: 'machine has no PVC-backed spec.volumes to snapshot', hint: PVC_HINT });
  });
  it('omits the hint for other messages', () => {
    expect(snapshotNote(snap({ phase: 'Failed', message: 'boom' }))).toEqual({ message: 'boom', hint: '' });
  });
  it('shows the message for not-yet-ready snapshots', () => {
    expect(snapshotNote(snap({ phase: 'Pending', readyToUse: false, message: 'waiting' }))?.message).toBe('waiting');
  });
  it('is null when ready, without a message, or without status', () => {
    expect(snapshotNote(snap({ phase: 'Ready', readyToUse: true, message: 'ok' }))).toBeNull();
    expect(snapshotNote(snap({ phase: 'Failed' }))).toBeNull();
    expect(snapshotNote(snap())).toBeNull();
  });
});

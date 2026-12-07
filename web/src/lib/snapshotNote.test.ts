// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, it, expect } from 'vitest';
import { deleteSnapshotBody, snapshotNote, PVC_HINT, RETAIN_ANNOTATION } from './snapshotNote';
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

describe('snapshot deletion', () => {
  it('says why a ready snapshot is still being deleted', () => {
    const s = snap({ phase: 'Succeeded', readyToUse: true, message: 'deletion is waiting: MachineSnapshotRestore r has not finished' });
    expect(snapshotNote(s)).toBeNull();
    s.metadata.deletionTimestamp = '2026-01-01T00:00:00Z';
    expect(snapshotNote(s)?.message).toContain('deletion is waiting');
  });
  it('warns that VolumeSnapshots are deleted, unless the snapshot retains them', () => {
    expect(deleteSnapshotBody(snap())).toContain('are deleted too');
    const kept = snap();
    kept.metadata.annotations = { [RETAIN_ANNOTATION]: 'Retain' };
    expect(deleteSnapshotBody(kept)).toContain('are kept');
    kept.metadata.annotations = { [RETAIN_ANNOTATION]: 'Delete' };
    expect(deleteSnapshotBody(kept)).toContain('are deleted too');
  });
});

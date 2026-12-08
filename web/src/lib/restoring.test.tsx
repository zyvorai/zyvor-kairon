// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { checkpointUnavailable } from '../components/CheckpointInstead';
import type { Machine } from '../types';
import { restoreInProgress } from './checkpoint';
import { machinePhase, rowPowerAction } from './machineState';

const vm = (expiresInMs?: number): Machine => ({
  metadata: {
    name: 'web',
    annotations: expiresInMs === undefined ? {} : { 'kairon.zyvor.dev/runtime-hold': JSON.stringify({ operation: 'restore', expiresAt: new Date(Date.now() + expiresInMs).toISOString() }) },
  },
  spec: { image: { path: '' }, resources: { cpu: '1', memory: '1Gi' }, nodeName: 'n1' },
  status: { phase: 'Running', runtimeID: 'vm-1' },
});

describe('a checkpoint restore in progress', () => {
  it('shows Restoring and offers neither a power action nor a checkpoint', () => {
    expect(machinePhase(vm(60_000))).toBe('Restoring');
    expect(rowPowerAction(vm(60_000))).toBeNull();
    expect(checkpointUnavailable(vm(60_000), { consoleEnabled: true, admin: true, viewer: false })).toMatch(/Restoring/);
  });
  it('ends when the mark is gone or expired', () => {
    for (const m of [vm(), vm(-1000)]) {
      expect(restoreInProgress(m)).toBe(false);
      expect(machinePhase(m)).toBe('Running');
    }
  });
});

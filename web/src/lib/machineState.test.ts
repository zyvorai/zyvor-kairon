// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import type { Machine } from '../types';
import { hasBeenPlaced, machinePhase, neverStarted, rowPowerAction, snapshotBlock } from './machineState';
import { machineNameError } from './machineName';
import { checkpointBlock, validCheckpointTag } from './checkpoint';
import { badgeClass } from './phase';

const vm = (phase?: string, extra: Partial<Machine['metadata']> = {}, spec: Partial<Machine['spec']> = {}): Machine => ({
  metadata: { name: 'a', ...extra },
  spec: { image: { path: '' }, resources: { cpu: '1', memory: '1Gi' }, powerState: 'Running', ...spec },
  status: phase ? { phase } : undefined,
});

describe('machine state', () => {
  it('shows a Machine without status as Pending with no power button', () => {
    expect(machinePhase(vm())).toBe('Pending');
    expect(rowPowerAction(vm())).toBeNull();
    expect(rowPowerAction(vm('Pending'))).toBeNull();
  });
  it('offers the button the phase allows', () => {
    expect(rowPowerAction(vm('Running'))).toBe('stop');
    expect(rowPowerAction(vm('Paused'))).toBe('resume');
    expect(rowPowerAction(vm('Stopped'))).toBe('start');
    expect(rowPowerAction(vm('Pending', {}, { powerState: 'Stopped' }))).toBe('start');
  });
  it('shows a never-started Machine as Stopped with Start', () => {
    for (const powerState of ['Stopped', 'Halted', 'Hibernated']) {
      // 'Stopped' is what the controller writes for it.
      for (const m of [vm(undefined, {}, { powerState }), vm('Pending', {}, { powerState }), vm('Stopped', {}, { powerState })]) {
        expect(neverStarted(m)).toBe(true);
        expect(machinePhase(m)).toBe('Stopped');
        expect(rowPowerAction(m)).toBe('start');
      }
    }
  });
  it('keeps the guest tools away from a Machine that was never placed', () => {
    expect(hasBeenPlaced(vm('Stopped', {}, { powerState: 'Stopped' }))).toBe(false);
    expect(hasBeenPlaced(vm('Pending', {}, { nodeName: 'n1' }))).toBe(false);
    expect(hasBeenPlaced(vm('Stopped', {}, { powerState: 'Stopped', nodeName: 'n1' }))).toBe(true);
    expect(hasBeenPlaced(vm('Running', {}, { nodeName: 'n1' }))).toBe(true);
  });
  it('leaves scheduled, Paused and running-wanted Machines alone', () => {
    // Paused is scheduled and booted paused; a placed one is about to be reported on.
    expect(machinePhase(vm(undefined, {}, { powerState: 'Paused' }))).toBe('Pending');
    expect(machinePhase(vm(undefined, {}, { powerState: 'Stopped', nodeName: 'n1' }))).toBe('Pending');
    expect(machinePhase(vm(undefined, {}, { powerState: undefined }))).toBe('Pending');
    expect(neverStarted(vm('Halted', {}, { powerState: 'Halted' }))).toBe(false);
    const withRuntime = vm('Pending', {}, { powerState: 'Stopped' });
    withRuntime.status!.runtimeID = 'r1';
    expect(machinePhase(withRuntime)).toBe('Pending');
  });
  it('shows a Machine being finalized as Deleting with no actions', () => {
    const m = vm('Running', { deletionTimestamp: '2026-01-01T00:00:00Z' });
    expect(machinePhase(m)).toBe('Deleting');
    expect(rowPowerAction(m)).toBeNull();
    expect(badgeClass('Deleting')).toBe('badge badge-warn');
  });
  it('blocks a snapshot without PVC-backed volumes, with the reason', () => {
    const volumes = [{ name: 'root', claimName: 'c' }];
    expect(snapshotBlock(vm('Running', {}, { nodeName: 'n1' }))).toMatch(/no PVC-backed volumes/);
    expect(snapshotBlock(vm('Running', {}, { nodeName: 'n1', volumes }))).toBe('');
    expect(snapshotBlock(vm('Pending', {}, { volumes }))).toMatch(/Not placed/);
  });
});

describe('machineNameError', () => {
  it('accepts DNS labels and leaves empty to "required"', () => {
    for (const n of ['', 'db', 'web-01', 'a'.repeat(63)]) expect(machineNameError(n)).toBe('');
  });
  it('rejects what the API server would', () => {
    for (const n of ['Bad Name!', 'UPPER', '-a', 'a-', 'a.b', 'a'.repeat(64)]) expect(machineNameError(n)).not.toBe('');
  });
});

describe('checkpoints', () => {
  it('validates tags like the server does', () => {
    expect(validCheckpointTag('before-upgrade.1')).toBe(true);
    for (const t of ['', '.x', 'a b', 'a/b', 'a'.repeat(129)]) expect(validCheckpointTag(t)).toBe(false);
  });
  it('says why they are unavailable', () => {
    expect(checkpointBlock({ consoleEnabled: false, admin: true, hasRuntime: true })).toMatch(/console relay/);
    expect(checkpointBlock({ consoleEnabled: true, admin: false, hasRuntime: true })).toMatch(/administrator/);
    expect(checkpointBlock({ consoleEnabled: true, admin: true, hasRuntime: false })).toMatch(/runtime/);
    expect(checkpointBlock({ consoleEnabled: true, admin: true, hasRuntime: true })).toBe('');
  });
});

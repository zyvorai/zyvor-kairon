// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import type { Machine } from '../types';
import { Backup, BackupRestore, backupKind, backupNowBlock, backupNowHelp, consistency, offerHalt, onNodeOnly, restoreOffered, restoreNote, restoreWarning, storedIn } from './backup';

const backup = (status: Backup['status'], spec: Partial<Backup['spec']> = {}): Backup => ({
  metadata: { name: 'b' },
  spec: { machineName: 'web', ...spec },
  status,
});
const local = backup({ phase: 'Succeeded', nodeName: 'n1', disk: { phase: 'Succeeded' } }, { quiesce: 'auto' });
const s3 = backup({ phase: 'Succeeded', nodeName: 'n1', disk: { phase: 'Succeeded', quiesced: true } }, { target: { s3: { bucket: 'k' } } });
const atlas = backup({ phase: 'Succeeded', volumes: [{}] }, { atlas: {} });

const vm = (phase: string, powerState = 'Running', spec: Partial<Machine['spec']> = {}): Machine => ({
  metadata: { name: 'web' },
  spec: { image: { path: '' }, resources: { cpu: '1', memory: '1Gi' }, nodeName: 'n1', powerState, ...spec },
  status: { phase },
});

describe('where a backup is and how consistent', () => {
  it('says a backup without a target is on its node only', () => {
    expect([backupKind(local), storedIn(local), onNodeOnly(local)]).toEqual(['local', 'node n1 only', true]);
    expect([backupKind(s3), storedIn(s3), onNodeOnly(s3)]).toEqual(['full', 's3://k', false]);
    expect([backupKind(atlas), storedIn(atlas), onNodeOnly(atlas)]).toEqual(['atlas', 'Atlas S3', false]);
  });
  it('shows the result rather than the requested quiesce mode', () => {
    expect(consistency(local)).toBe('crash-consistent');
    expect(consistency(s3)).toBe('filesystems frozen');
    expect(consistency(backup({ phase: 'Running' }))).toBe('requested: auto');
    expect(consistency(backup({ phase: 'Failed' }))).toBe('-');
  });
  it('names the node before backing up and blocks Machines it cannot copy', () => {
    expect(backupNowHelp('n1')).toMatch(/on node n1\. It is not copied off the node/);
    expect(backupNowBlock(vm('Running'))).toBe('');
    expect(backupNowBlock(vm('Running', 'Running', { volumes: [{ name: 'd' }] }))).toMatch(/boots from volumes/);
    expect(backupNowBlock(vm('Pending', 'Running', { nodeName: undefined }))).toMatch(/not placed/);
  });
});

describe('restore confirmation', () => {
  const text = (...a: Parameters<typeof restoreWarning>) => restoreWarning(...a).lines.join(' ');
  it('says what is lost, checkpoints included, and what it waits for', () => {
    const t = text(local, vm('Running'), ['before-upgrade'], '1 Jan 10:00');
    expect(t).toMatch(/overwritten with their contents as of 1 Jan 10:00/);
    expect(t).toMatch(/checkpoints of this Machine are deleted too/);
    expect(t).toMatch(/Checkpoints on it now: before-upgrade/);
    expect(t).toMatch(/Nothing is written until web is Halted/);
  });
  it('follows the Machine state', () => {
    expect(text(local, vm('Halted', 'Halted'), [], '')).toMatch(/no checkpoints right now.*starts right away/);
    expect(text(local, vm('Stopped', 'Stopped'), undefined, '')).toMatch(/restore will fail/);
  });
  it('overwrites nothing for Atlas volumes only', () => {
    const w = restoreWarning(atlas, vm('Running'), undefined, '');
    expect(w.overwrites).toBe(false);
    expect(w.lines).toEqual(['Atlas volumes are restored into new volumes; the existing ones are not changed.']);
  });
});

describe('pending restore', () => {
  const pending: BackupRestore = {
    metadata: { name: 'r' },
    spec: { backupName: 'b' },
    status: { phase: 'Running', message: 'waiting for disks (pending)', machineName: 'web', disk: { phase: 'Pending', message: 'waiting for kairon-node on n1' } },
  };
  it('offers Halt and says what it waits for', () => {
    expect(offerHalt(pending, vm('Running'))).toBe(true);
    expect(offerHalt(pending, vm('Paused', 'Paused'))).toBe(true);
    expect(restoreNote(pending, vm('Running'))).toBe('Waiting for web to be Halted. It is Running.');
  });
  it('stops offering once Halted is asked for, or the copy has started', () => {
    expect(offerHalt(pending, vm('Running', 'Halted'))).toBe(false);
    expect(offerHalt(pending, vm('Halted', 'Halted'))).toBe(false);
    expect(restoreNote(pending, vm('Halted', 'Halted'))).toBe('waiting for kairon-node on n1');
    expect(offerHalt({ ...pending, status: { phase: 'Succeeded', disk: { phase: 'Succeeded' } } }, vm('Running'))).toBe(false);
  });
});

describe('restoreOffered', () => {
  it('does not offer Restore for a Failed backup, which made no usable copy', () => {
    expect(restoreOffered(backup({ phase: 'Failed', message: 'No usable copy was made' }))).toBe(false);
    expect(restoreOffered(local)).toBe(true);
    expect(restoreOffered(backup({ phase: 'Running' }))).toBe(true);
  });
});

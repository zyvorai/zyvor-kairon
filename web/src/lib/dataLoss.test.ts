// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import type { Machine } from '../types';
import type { Backup } from './backup';
import { coldMigrationBody, deleteBackupBody, deleteMachineBody, evacuationBody, keptDiskBlock, parseReplicas, scaleDownBody, stopsMachine } from './dataLoss';

const machine = (name: string, volumes?: unknown[]) => ({ metadata: { name }, spec: { nodeName: 'n1', volumes, image: { onStop: 'Discard' } } }) as unknown as Machine;
const kept = (name: string) => ({ metadata: { name }, spec: { nodeName: 'n1', image: {} }, status: { phase: 'Running', runtimeID: 'rt' } }) as unknown as Machine;
const backup = (spec: object, status: object = {}) => ({ metadata: { name: 'b' }, spec: { machineName: 'web', ...spec }, status }) as unknown as Backup;

describe('cold migration and evacuation', () => {
  it('treats auto as cold', () => {
    expect([stopsMachine('auto'), stopsMachine('cold'), stopsMachine('live'), stopsMachine('adaptive')]).toEqual([true, true, false, false]);
  });
  it('names the disk that is lost', () => {
    expect(coldMigrationBody('web', machine('web'))).toMatch(/web has no volume.*lost/);
    expect(coldMigrationBody('db', machine('db', [{}]))).not.toMatch(/lost/);
    expect(coldMigrationBody('typo', undefined)).toMatch(/If it has no volume/);
    expect(evacuationBody('n1', [machine('web'), machine('db', [{}])])).toMatch(/every namespace.*in this view: web\.$/);
    expect(evacuationBody('n2', [machine('web')])).not.toMatch(/in this view/);
  });
});

describe('keptDiskBlock', () => {
  it('blocks what the controller would leave Blocked', () => {
    expect(keptDiskBlock('auto', kept('web'))).toMatch(/refused/);
    expect(keptDiskBlock('cold', kept('web'))).toMatch(/refused/);
    expect(keptDiskBlock('live', kept('web'))).toBe('');
    expect(keptDiskBlock('cold', machine('web'))).toBe('');
    expect(keptDiskBlock('cold', machine('db', [{}]))).toBe('');
  });
  it('allows a Machine that has no disk yet, and blocks one whose disk is recorded', () => {
    const never = { ...kept('new'), status: { phase: 'Pending' } } as Machine;
    expect(keptDiskBlock('cold', never)).toBe('');
    expect(keptDiskBlock('cold', { ...never, status: { phase: 'Error', rootDisk: { nodeName: 'n1' } } })).toMatch(/refused/);
  });
});

describe('deletion wording', () => {
  it('says a kept disk blocks a cold move and goes with a delete', () => {
    expect(coldMigrationBody('web', kept('web'))).toMatch(/refused/);
    expect(deleteMachineBody(kept('web'))).toMatch(/and its disk/);
  });
  it('does not claim PVC disks are destroyed', () => {
    expect(deleteMachineBody(machine('db', [{}]))).toMatch(/PersistentVolumeClaims are kept/);
    expect(deleteMachineBody(machine('web'))).toMatch(/and its disk/);
  });
  it('says which copy of a backup goes', () => {
    expect(deleteBackupBody(backup({}, { nodeName: 'n1', disk: {} }))).toMatch(/copy on node n1 is deleted/);
    expect(deleteBackupBody(backup({ target: { s3: { bucket: 'vm' } } }))).toMatch(/s3:\/\/vm.*Object Lock.*incrementals/);
    expect(deleteBackupBody(backup({ atlas: {} }))).toMatch(/^Atlas backups.*not deleted/);
  });
});

describe('scaling', () => {
  it('an empty or partial count is not zero', () => {
    expect([parseReplicas(''), parseReplicas(' '), parseReplicas('-1'), parseReplicas('1.5'), parseReplicas('0'), parseReplicas('3')]).toEqual([undefined, undefined, undefined, undefined, 0, 3]);
  });
  it('counts the Machines deleted', () => {
    expect(scaleDownBody(3, 2)).toMatch(/^1 Machine is deleted/);
    expect(scaleDownBody(3, 0)).toMatch(/^3 Machines are deleted/);
  });
});

describe('deleteMachineBody with Atlas volumes', () => {
  const withAtlas = (retain: boolean) => ({ spec: { volumes: [{ name: 'root', atlas: { retain } }] } }) as unknown as Parameters<typeof deleteMachineBody>[0];

  it('says an Atlas volume that is not retained goes with the Machine', () => {
    expect(deleteMachineBody(withAtlas(false))).toMatch(/Atlas volume .* with its data/);
    expect(deleteMachineBody(withAtlas(true))).toMatch(/are kept/);
  });
});

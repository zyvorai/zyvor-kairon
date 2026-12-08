// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, it, expect } from 'vitest';
import { migrateBlock, migrationUnavailable, singleNodeNote } from './migrate';
import type { KaironNode, Machine } from '../types';

const node = (name: string, ready = 'True', unschedulable = false): KaironNode => ({
  metadata: { name },
  spec: { unschedulable },
  status: { conditions: [{ type: 'Ready', status: ready }] },
});
const vm: Machine = { metadata: { name: 'a' }, spec: { nodeName: 'n1', image: { path: '' }, resources: { cpu: '1', memory: '1Gi' } } };

describe('migrateBlock', () => {
  it('blocks when no other node is Ready and schedulable', () => {
    expect(migrateBlock(vm, [node('n1')])).toMatch(/second Ready/);
    expect(migrateBlock(vm, [node('n1'), node('n2', 'False'), node('n3', 'True', true)])).toMatch(/second Ready/);
  });
  it('allows when another node could take it, or when it cannot tell', () => {
    expect(migrateBlock(vm, [node('n1'), node('n2')])).toBe('');
    expect(migrateBlock(vm, [])).toBe('');
  });
  it('blocks a Machine that has no node, whether or not the nodes are known', () => {
    const unplaced = { ...vm, spec: { ...vm.spec, nodeName: undefined } };
    expect(migrateBlock(unplaced, [node('n1'), node('n2')])).toMatch(/Not placed/);
    expect(migrateBlock(unplaced, [])).toMatch(/Not placed/);
  });
});

describe('singleNodeNote', () => {
  it('speaks up before a Machine is chosen only when nothing could receive one', () => {
    expect(singleNodeNote([node('n1')])).toMatch(/second Ready.*one node/);
    expect(singleNodeNote([node('n1'), node('n2', 'False')])).toMatch(/second Ready/);
    expect(singleNodeNote([node('n1'), node('n2')])).toBe('');
    expect(singleNodeNote([])).toBe('');
  });
});

describe('migrationUnavailable', () => {
  it('is set only when no migration could succeed', () => {
    expect(migrationUnavailable([node('n1')])).toMatch(/one node/);
    expect(migrationUnavailable([node('n1', 'False'), node('n2', 'True', true)])).toMatch(/second Ready/);
  });
  it('leaves moving a VM off a cordoned node possible', () => {
    expect(migrationUnavailable([node('n1', 'True', true), node('n2')])).toBe('');
  });
  it('says nothing while the nodes are unknown', () => {
    expect(migrationUnavailable([])).toBe('');
  });
});

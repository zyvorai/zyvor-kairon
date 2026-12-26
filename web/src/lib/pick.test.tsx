// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import Picker from '../components/Picker';
import ResourceTable from '../components/ResourceTable';
import type { Machine, MachineSnapshot } from '../types';
import { badgeClass } from './phase';
import { exportChoice, matchChoices, migrateChoice, snapshotChoice } from './pick';

const vm = (name: string, phase: string, spec: Partial<Machine['spec']> = {}): Machine => ({
  metadata: { name },
  spec: { image: { path: '' }, resources: { cpu: '1', memory: '1Gi' }, nodeName: 'n1', ...spec },
  status: { phase, runtimeID: 'rt' },
});

// Node has no localStorage.
beforeEach(() => vi.stubGlobal('localStorage', { getItem: () => null }));
afterEach(() => vi.unstubAllGlobals());

describe('what can be picked', () => {
  it('exports a Halted machine, or a Stopped one with a volume; a running one waits', () => {
    expect(exportChoice(vm('a', 'Halted')).state).toBe('ok');
    expect(exportChoice(vm('b', 'Stopped', { volumes: [{ name: 'root', claimName: 'c' }] })).state).toBe('ok');
    expect(exportChoice(vm('c', 'Stopped')).state).toBe('no');
    expect(exportChoice(vm('d', 'Running')).state).toBe('wait');
    expect(exportChoice(vm('e', 'Halted', { nodeName: undefined })).state).toBe('no');
    expect(exportChoice({ ...vm('f', 'Halted'), metadata: { name: 'f', deletionTimestamp: 'now' } }).state).toBe('no');
  });
  it('refuses a migration with nowhere to go', () => {
    const node = { metadata: { name: 'n1' }, status: { conditions: [{ type: 'Ready', status: 'True' }] } };
    expect(migrateChoice(vm('a', 'Running'), [node], 'cold')).toMatchObject({ state: 'no' });
    const two = [node, { ...node, metadata: { name: 'n2' } }];
    expect(migrateChoice(vm('a', 'Running', { volumes: [{ name: 'root', claimName: 'c' }] }), two, 'cold').state).toBe('ok');
    // Its disk is only on n1, so the controller would refuse a cold move.
    expect(migrateChoice(vm('a', 'Running'), two, 'cold').state).toBe('no');
  });
  it('rates snapshots by whether a restore can use them', () => {
    const snap = (status: MachineSnapshot['status']): MachineSnapshot => ({ metadata: { name: 's' }, spec: { machineName: 'web' }, status });
    expect(snapshotChoice(snap({ phase: 'Succeeded', readyToUse: true })).state).toBe('ok');
    expect(snapshotChoice(snap({ phase: 'Pending' })).state).toBe('wait');
    expect(snapshotChoice(snap({ phase: 'Failed' })).state).toBe('no');
  });
  it('lists usable entries first, filters by name, and offers all again once one is chosen', () => {
    const all = [exportChoice(vm('web', 'Stopped')), exportChoice(vm('web-2', 'Halted')), exportChoice(vm('db', 'Running'))];
    expect(matchChoices(all, '').map((c) => c.name)).toEqual(['web-2', 'db', 'web']);
    expect(matchChoices(all, 'We').map((c) => c.name)).toEqual(['web-2', 'web']);
    expect(matchChoices(all, 'db')).toHaveLength(3);
  });
});

describe('Picker', () => {
  const html = (value: string, choices: ReturnType<typeof exportChoice>[] | null) =>
    renderToStaticMarkup(<Picker label="Machine" noun="machine" value={value} onChange={() => {}} choices={choices} />);
  it('is a combobox that explains the chosen entry', () => {
    const out = html('db', [exportChoice(vm('db', 'Running'))]);
    expect(out).toContain('role="combobox"');
    expect(out).toContain('the export waits until you halt it');
  });
  it('says nothing about names while the list is unknown', () => {
    expect(html('db', null)).not.toContain('No machine');
  });
});

describe('an empty table', () => {
  const table = (props: { loading?: boolean; failed?: boolean }) =>
    renderToStaticMarkup(<ResourceTable items={[] as string[]} columns={[{ header: 'Name', render: (s) => s }]} keyFn={(s) => s} emptyText="Do this next" {...props} />);
  it('shows the next step instead of headers once the list is known to be empty', () => {
    expect(table({})).toContain('Do this next');
    expect(table({})).not.toContain('<th');
    expect(table({ loading: true })).not.toContain('Do this next');
    expect(table({ failed: true })).toContain('Could not load');
  });
});

describe('export phases', () => {
  it('colours Preparing as moving and Ready as done', () => {
    expect(badgeClass('Preparing')).toContain('badge-progress');
    expect(badgeClass('Ready')).toContain('badge-ok');
  });
});

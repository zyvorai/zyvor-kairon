// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import DeviceList from '../components/DeviceList';
import type { Machine } from '../types';
import { diskRows, nicRows, runtimeConfigError } from './hotplug';

const vm = (spec: Partial<Machine['spec']>, status: Machine['status'] = {}): Machine => ({
  metadata: { name: 'a' },
  spec: { image: { path: '' }, resources: { cpu: '1', memory: '1Gi' }, ...spec },
  status: { phase: 'Running', ...status },
});
const failed = (message: string) => [{ type: 'RuntimeConfigReady', status: 'False', reason: 'ReconcileFailed', message }];
const disks = [{ name: 'data', claimName: 'c1' }];
const states = (m: Machine) => diskRows(m).map((r) => [r.name, r.state]);

describe('disk states', () => {
  it('lists a requested disk before the node has done anything', () => {
    expect(states(vm({ disks }))).toEqual([['data', 'attaching']]);
    expect(diskRows(vm({ disks }))[0].detail).toBe('PVC c1');
  });
  it('reports attached', () => {
    expect(states(vm({ disks }, { attachedDisks: ['data'] }))).toEqual([['data', 'attached']]);
  });
  it('reports a failure with the readable reason, for that disk only', () => {
    const message = 'attach disk "data": get PersistentVolumeClaim c1: kubernetes GET /api/v1/namespaces/d/persistentvolumeclaims/c1: HTTP 404: persistentvolumeclaims "c1" not found';
    const rows = diskRows(vm({ disks: [...disks, { name: 'data2', claimName: 'c2' }] }, { conditions: failed(`hotplug cpu: no\n${message}`) }));
    expect(rows.map((r) => r.state)).toEqual(['failed', 'attaching']);
    expect(rows[0].reason).toBe('get PersistentVolumeClaim c1: persistentvolumeclaims "c1" not found');
  });
  it('treats a claim that is still binding as a wait', () => {
    const rows = diskRows(vm({ disks }, { conditions: failed('attach disk "data": PersistentVolumeClaim c1 is not Bound yet (phase="Pending")') }));
    expect(rows[0].state).toBe('attaching');
    expect(rows[0].reason).toContain('not Bound yet');
  });
  it('applies an error about the whole disk list to every unattached disk', () => {
    expect(states(vm({ disks }, { conditions: failed('list disks: boom') }))).toEqual([['data', 'failed']]);
  });
  it('shows a removed disk until it is unplugged', () => {
    expect(states(vm({ disks: [] }, { attachedDisks: ['data'] }))).toEqual([['data', 'detaching']]);
    expect(states(vm({}, { attachedDisks: ['data'], conditions: failed('detach disk "data": busy') }))).toEqual([['data', 'detach failed']]);
  });
  it('says nothing is applied while the Machine is not running', () => {
    const m = vm({ disks }, { phase: 'Stopped', conditions: failed('attach disk "data": old') });
    expect(states(m)).toEqual([['data', 'not running']]);
    expect(runtimeConfigError(m)).toBe('');
  });
});

describe('interface states', () => {
  const network = { mode: 'tap', extraInterfaces: [{ name: 'eth1', bridge: 'br9' }] };
  it('follows the same states', () => {
    expect(nicRows(vm({ network }))[0].state).toBe('attaching');
    expect(nicRows(vm({ network }, { attachedInterfaces: [{ name: 'eth1', bridge: 'br9' }] }))[0].state).toBe('attached');
    const row = nicRows(vm({ network }, { conditions: failed('hotplug interface "eth1": no such bridge') }))[0];
    expect([row.state, row.reason, row.detail]).toEqual(['failed', 'no such bridge', 'bridge br9']);
  });
});

describe('DeviceList', () => {
  const render = (m: Machine) => renderToStaticMarkup(createElement(DeviceList, { kind: 'disks', namespace: 'd', name: 'a', rows: diskRows(m) }));
  it('offers Detach per requested disk, and not for one already leaving', () => {
    expect(render(vm({ disks }))).toContain('aria-label="Detach disk data"');
    expect(render(vm({}, { attachedDisks: ['data'] }))).not.toContain('<button');
    expect(render(vm({}))).toBe('');
  });
});

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, it, expect, vi } from 'vitest';
import { machineVerbEntries, startEntries } from './CommandPalette';
import type { Machine } from '../types';

const baseVm = (name: string, phase: string): Machine => ({
  metadata: { name, namespace: 'default' },
  spec: { image: { path: '' }, resources: { cpu: '1', memory: '1Gi' } },
  status: { phase },
});

const vm = baseVm;

describe('startEntries', () => {
  it('opens stopped and never-started machines, and no others', () => {
    const never = vm('b', '');
    never.spec.powerState = 'Stopped';
    const open = vi.fn();
    const e = startEntries([vm('a', 'Running'), never, vm('c', 'Stopped'), vm('d', 'Halted'), vm('e', '')], open);
    expect(e.map((x) => x.label)).toEqual(['Start b', 'Start c']);
    e[0].run();
    expect(open).toHaveBeenCalledWith(never);
  });
});

describe('machineVerbEntries', () => {
  const vm = (name: string, phase: string): Machine => {
    const m = baseVm(name, phase);
    m.spec.nodeName = 'n1';
    m.spec.volumes = [{ name: 'd' }];
    return m;
  };
  it('offers migrate and snapshot only for Running machines', () => {
    const e = machineVerbEntries([vm('a', 'Running'), vm('b', 'Stopped')], () => {}, () => {});
    expect(e.map((x) => x.label)).toEqual(['Migrate a', 'Snapshot a']);
  });
  it('leaves out Snapshot where it can only fail, but keeps Migrate', () => {
    const bare = vm('a', 'Running');
    bare.spec.volumes = undefined;
    expect(machineVerbEntries([bare], () => {}, () => {}).map((x) => x.label)).toEqual(['Migrate a']);
  });
  it('offers neither for a Machine that is not placed yet', () => {
    expect(machineVerbEntries([vm('a', 'Pending'), vm('b', 'Stopped'), vm('c', '')], () => {}, () => {})).toEqual([]);
  });
  it('says in the hint when there is nowhere to migrate', () => {
    const placed = vm('a', 'Running');
    placed.spec.nodeName = 'n1';
    const [m] = machineVerbEntries([placed], () => {}, () => {}, [{ metadata: { name: 'n1' } }]);
    expect(m.hint).toMatch(/second Ready/);
  });
  it('routes each verb to its handler', () => {
    const mig = vi.fn();
    const snap = vi.fn();
    const [m, s] = machineVerbEntries([vm('a', 'Running')], mig, snap);
    m.run();
    s.run();
    expect(mig).toHaveBeenCalledWith('a');
    expect(snap).toHaveBeenCalledWith('a');
  });
});

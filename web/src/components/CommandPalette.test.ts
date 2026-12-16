// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, it, expect, vi } from 'vitest';
import { machineVerbEntries, startEntries } from './CommandPalette';
import type { KaironNode, Machine } from '../types';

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
  it('leaves out Migrate where there is nowhere to migrate, but keeps Snapshot', () => {
    const placed = vm('a', 'Running');
    const labels = machineVerbEntries([placed], () => {}, () => {}, [{ metadata: { name: 'n1' } }]).map((x) => x.label);
    expect(labels).toEqual(['Snapshot a']);
  });
  it('offers Migrate when another node can receive', () => {
    const ready = (name: string): KaironNode => ({ metadata: { name }, status: { conditions: [{ type: 'Ready', status: 'True' }] } });
    const labels = machineVerbEntries([vm('a', 'Running')], () => {}, () => {}, [ready('n1'), ready('n2')]).map((x) => x.label);
    expect(labels).toEqual(['Migrate a', 'Snapshot a']);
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

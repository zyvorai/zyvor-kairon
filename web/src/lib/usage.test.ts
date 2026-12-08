// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import type { Machine } from '../types';
import { currentUsage, isCurrentSample, machineCount, usageLabel, vmCPUTotal } from './usage';

const row = (node: string, cpuPercent: number) => ({ node, machines: 2, reporting: 2, cpuPercent, memoryBytes: 0 });

describe('node usage rollup', () => {
  it('is a sum over VMs, without the unplaced pseudo-node', () => {
    expect(vmCPUTotal([row('a', 140), row('b', 60), row('-', 0)])).toBe(200);
    expect(vmCPUTotal([row('-', 0)])).toBeUndefined();
    expect(usageLabel('-')).toBe('Not placed on a node');
  });
  it('does not report zero Machines when usage failed to load', () => {
    expect(machineCount(undefined, true)).toBe('-');
    expect(machineCount(undefined, false)).toBe(0);
  });
});

describe('resource usage freshness', () => {
  const now = Date.parse('2026-12-08T12:00:00Z');
  const machine = (sampleTime?: string, phase = 'Running') =>
    ({ status: { phase, resourceUsage: { memoryBytes: 7_700_000, sampleTime } } }) as unknown as Machine;
  it('shows a recent sample only', () => {
    expect(currentUsage(machine('2026-12-08T11:59:00Z'), now)?.memoryBytes).toBe(7_700_000);
    expect(currentUsage(machine('2026-12-08T11:50:00Z'), now)).toBeUndefined();
    expect(currentUsage(machine(undefined), now)).toBeUndefined();
    expect(currentUsage(machine('2026-12-08T11:59:00Z', 'Halted'), now)).toBeUndefined();
    expect(currentUsage(machine('2026-12-08T11:59:00Z', 'Starting'), now)).toBeUndefined();
    expect(isCurrentSample(undefined, now)).toBe(false);
  });
  it('leaves nodes without a current sample out of the VM CPU total', () => {
    expect(vmCPUTotal([{ ...row('a', 0), reporting: 0 }])).toBeUndefined();
  });
});

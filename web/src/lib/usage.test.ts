// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { machineCount, usageLabel, vmCPUTotal } from './usage';

const row = (node: string, cpuPercent: number) => ({ node, machines: 2, cpuPercent, memoryBytes: 0 });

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

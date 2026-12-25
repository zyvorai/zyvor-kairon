// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import type { Machine } from '../types';
import { machineCommand, machineCommandRows } from './MachineCommands';
import { mayBeStuck } from './WhyStuck';

const machine = (extra: { powerState?: string; phase?: string; deleting?: boolean }) =>
  ({
    metadata: { name: 'web', namespace: 'team-a', ...(extra.deleting ? { deletionTimestamp: '2026-12-25T00:00:00Z' } : {}) },
    spec: { image: { path: '/i' }, resources: { cpu: '2', memory: '2Gi' }, powerState: extra.powerState, disks: [{ name: 'd1', claimName: 'c' }] },
    status: { phase: extra.phase },
  }) as Machine;

describe('mayBeStuck', () => {
  it('asks only about Machines that are not where they were asked to be', () => {
    expect(mayBeStuck(machine({ phase: 'Running' }))).toBe(false);
    expect(mayBeStuck(machine({ powerState: 'Stopped', phase: 'Stopped' }))).toBe(false);
    expect(mayBeStuck(machine({ phase: 'Pending' }))).toBe(true);
    expect(mayBeStuck(machine({ powerState: 'Stopped', phase: 'Failed' }))).toBe(true);
    expect(mayBeStuck(machine({ phase: 'Running', deleting: true }))).toBe(true);
  });
});

describe('the Machine command list', () => {
  it('has a command or a reason for every row', () => {
    const m = machine({ phase: 'Running' });
    for (const row of machineCommandRows(m)) {
      const cli = machineCommand(m, row);
      expect(cli.command ?? cli.note, row[0]).toBeTruthy();
      expect(cli.command, row[0]).toBeTruthy();
      expect(cli.command, row[0]).toContain('-n team-a');
    }
  });
});

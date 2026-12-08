// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import type { Machine } from '../types';
import { forkBlock, forkCountValid } from './fork';

const m = (spec: object, status: object = { phase: 'Running' }) => ({ metadata: { name: 'm' }, spec, status }) as unknown as Machine;

describe('forkBlock', () => {
  it('mirrors the server refusals', () => {
    expect(forkBlock(m({}))).toBe('');
    expect(forkBlock(m({ runtime: { backend: 'flux-vm' } }))).toBe('');
    expect(forkBlock(m({ runtime: { backend: 'qemu' } }))).toMatch(/runs on qemu/);
    expect(forkBlock(m({}, { phase: 'Running', backend: 'qemu' }))).toMatch(/runs on qemu/);
    expect(forkBlock(m({}, { phase: 'Paused' }))).toMatch(/Running/);
    expect(forkBlock(m({ disks: [{}] }))).toMatch(/boot disk/);
    expect(forkBlock(m({ deviceClaims: ['gpu'] }))).toMatch(/boot disk/);
  });
  it('does not turn an empty or zero count into one', () => {
    expect(['', '0', '33', '1.5', '1', '32'].map(forkCountValid)).toEqual([false, false, false, false, true, true]);
  });
});

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import type { Machine } from '../types';
import { isNatAddress, reach } from './reach';

const mk = (net: Machine['spec']['network'], ip?: string): Machine => ({
  metadata: { name: 'm' },
  spec: { image: { path: '/x' }, resources: { cpu: '1', memory: '1Gi' }, network: net },
  status: { guestIP: ip },
});

describe('reach', () => {
  it('detects QEMU user-mode addresses', () => {
    expect(isNatAddress('10.0.2.15')).toBe(true);
    expect(isNatAddress('10.0.3.15')).toBe(false);
    expect(isNatAddress(undefined)).toBe(false);
  });
  it('shows forwarded ports for NAT machines', () => {
    const r = reach(mk({ mode: 'user', forwards: [{ hostPort: 2222, guestPort: 22 }, { hostPort: 8080, guestPort: 80 }] }, '10.0.2.15'));
    expect(r.kind).toBe('forwards');
    expect(r.label).toBe('NAT · 2222→22 +1');
    expect(r.hint).toContain(':8080');
  });
  it('labels NAT without forwards honestly', () => {
    expect(reach(mk({ mode: 'user' }, '10.0.2.15')).label).toBe('NAT only');
    expect(reach(mk(undefined, '10.0.2.15')).kind).toBe('nat');
  });
  it('shows a real address and a dash when unknown', () => {
    expect(reach(mk({ mode: 'tap' }, '192.168.1.5')).label).toBe('192.168.1.5');
    expect(reach(mk({ mode: 'tap' })).label).toBe('-');
    expect(reach(mk({ mode: 'user' })).kind).toBe('nat');
  });
});

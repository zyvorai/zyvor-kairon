// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import type { Machine } from '../types';
import { expiresAt, expiryAftermath, expiryText } from './expiry';
import { recreatePlan } from './recreate';

const created = '2026-12-25T10:00:00Z';
const now = Date.parse('2026-12-25T11:00:00Z');
const machine = (seconds?: number, labels?: Record<string, string>, annotations?: Record<string, string>): Machine =>
  ({
    metadata: { name: 'db', creationTimestamp: created, labels, annotations },
    spec: { image: { path: '/i' }, resources: { cpu: '1', memory: '1Gi' }, lifecycle: seconds === undefined ? undefined : { maxLifetimeSeconds: seconds } },
  }) as Machine;

describe('expiry', () => {
  it('counts from creation, or from the claim binding', () => {
    expect(expiryText(machine(7200), now)).toBe('expires in 1h 0m');
    expect(expiryText(machine(7200, {}, { 'kairon.zyvor.dev/lifecycle-start': '2026-12-25T10:30:00Z' }), now)).toBe('expires in 1h 30m');
    expect(expiryText(machine(60), now)).toBe('expired, deletion pending');
  });

  it('says nothing without a lifetime and does not count a warm member', () => {
    expect(expiryText(machine(), now)).toBe('');
    expect(expiryText(machine(0), now)).toBe('');
    const warm = machine(3600, { 'kairon.zyvor.dev/pool-state': 'warm' });
    expect(expiresAt(warm)).toBeUndefined();
    expect(expiryText(warm, now)).toContain('starts when claimed');
  });

  it('warns when expiry is not the end', () => {
    expect(expiryAftermath(machine(60, { 'kairon.zyvor.dev/machineset': 'web' }))).toContain('creates a replacement');
    expect(expiryAftermath(machine(60, { 'kairon.zyvor.dev/machineclaim': 'c1' }))).toContain('becomes Lost');
    expect(expiryAftermath(machine(undefined, { 'kairon.zyvor.dev/machineset': 'web' }))).toBe('');
  });

  it('carries an offered lifetime into a recreated Machine and reports others as lost', () => {
    expect(recreatePlan(machine(7200)).form.lifetime).toBe('7200');
    expect(recreatePlan(machine(7200)).lost).toEqual([]);
    expect(recreatePlan(machine(100)).form.lifetime).toBe('');
    expect(recreatePlan(machine(100)).lost).toEqual(['spec.lifecycle.maxLifetimeSeconds']);
  });
});

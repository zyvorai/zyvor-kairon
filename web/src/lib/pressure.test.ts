// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { formatStall, parsePressure, pressureSentence } from './pressure';

const rec = (avg10: number, total = 1500) => ({ avg10, avg60: 0.5, avg300: 0.1, total });

describe('parsePressure', () => {
  it('turns a PSI document into rows, skipping missing entries', () => {
    const rows = parsePressure({ cpu_some: rec(1.5), memory_some: null, io_some: rec(0), io_full: rec(0) })!;
    expect(rows.map((r) => `${r.resource}/${r.kind}`)).toEqual(['CPU/some', 'Disk I/O/some', 'Disk I/O/full']);
    expect(rows[0]).toMatchObject({ avg10: 1.5, avg60: 0.5, avg300: 0.1, totalUs: 1500 });
  });
  it('returns undefined for anything that is not PSI', () => {
    expect(parsePressure(undefined)).toBeUndefined();
    expect(parsePressure('x')).toBeUndefined();
    expect(parsePressure({})).toBeUndefined();
    expect(parsePressure({ cpu_some: 3 })).toBeUndefined();
  });
});

describe('formatStall', () => {
  it('scales microseconds', () => {
    expect([formatStall(12), formatStall(1500), formatStall(2_500_000), formatStall(120_000_000)]).toEqual(['12 µs', '1.5 ms', '2.5 s', '2.0 min']);
  });
});

describe('pressureSentence', () => {
  it('names the worst resource, or says there is none', () => {
    expect(pressureSentence(parsePressure({ cpu_some: rec(0.2), memory_full: rec(7.25) })!)).toBe('Highest pressure: Memory (full) at 7.3% over the last 10 seconds.');
    expect(pressureSentence(parsePressure({ cpu_some: rec(0.2) })!)).toContain('No resource is under pressure');
  });
});

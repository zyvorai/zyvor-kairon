// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, it, expect } from 'vitest';
import { ttlError, ttlSeconds } from './sessionTtl';

describe('ttlError', () => {
  it('accepts a positive whole number of minutes, or nothing', () => {
    for (const ok of ['1', '60', ' 90 ', '']) expect(ttlError(ok)).toBe('');
  });
  it('refuses what would otherwise be dropped and leave the session without an expiry', () => {
    for (const bad of ['0', '-5', '1.5', 'abc', '10m', '1e3', '99999999999999999999']) expect(ttlError(bad)).not.toBe('');
  });
});

describe('ttlSeconds', () => {
  it('converts minutes to seconds and leaves an empty box unset', () => {
    expect(ttlSeconds('60')).toBe(3600);
    expect(ttlSeconds(' 2 ')).toBe(120);
    expect(ttlSeconds('  ')).toBeUndefined();
  });
});

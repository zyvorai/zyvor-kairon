// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { priorityError } from './priority';

describe('priorityError', () => {
  it('accepts whole numbers that fit an int32', () => {
    for (const ok of ['0', '5', '-3', '2147483647', '-2147483648']) expect(priorityError(ok)).toBe('');
  });
  it('rejects anything else', () => {
    for (const bad of ['', ' ', '1.5', 'abc']) expect(priorityError(bad)).toBe('Priority must be a whole number');
    for (const big of ['2147483648', '-2147483649', '99999999999']) expect(priorityError(big)).toContain('between');
  });
});

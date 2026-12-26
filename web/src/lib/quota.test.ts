// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import type { MachineQuota } from '../types';
import { quotaInvalid } from './quota';

const quota = (status?: MachineQuota['status']): MachineQuota => ({ metadata: { name: 'q' }, spec: {}, status });

describe('quotaInvalid', () => {
  it('gives the reason only for a quota that is not enforced', () => {
    expect(quotaInvalid(quota({ conditions: [{ type: 'Valid', status: 'False', message: 'invalid maxTotalMemory' }] }))).toBe('invalid maxTotalMemory');
    expect(quotaInvalid(quota({ conditions: [{ type: 'Valid', status: 'False' }] }))).toBe('Its spec cannot be read.');
    expect(quotaInvalid(quota({ conditions: [{ type: 'Valid', status: 'True' }] }))).toBeUndefined();
    expect(quotaInvalid(quota())).toBeUndefined();
  });
});

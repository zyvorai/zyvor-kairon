// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { ApiError } from './errors';
import { batchError, evacuationResult } from './partial';

describe('evacuationResult', () => {
  it('a 206 body with an error is a failure, not "Queued N"', () => {
    const r = evacuationResult('n1', { created: ['m1'], error: 'create migration for default/db: denied' });
    expect(r.queued).toBe('');
    expect(r.error).toMatch(/stopped: create migration for default\/db: denied.*still there: m1\./);
  });
  it('says when there was nothing to move', () => {
    expect(evacuationResult('n1', { created: [] }).queued).toMatch(/nothing was queued/);
    expect(evacuationResult('n1', { created: ['a', 'b'] }).queued).toBe('Queued 2 migration(s) from n1.');
  });
});

describe('batchError', () => {
  it('names what a failed fork already created', () => {
    expect(batchError(new ApiError(409, '{"error":"create default/web-2: exists","created":["web-1"]}'))).toMatch(/exists.*still there: web-1\./);
    expect(batchError(new ApiError(409, '{"error":"no","created":[]}'))).not.toMatch(/still there/);
  });

  it('says which Machines were held back, and never that the node is empty', () => {
    const held = [{ namespace: 'default', name: 'db', reason: 'MachineDisruptionBudget default/keep has 0 disruptions allowed' }];
    const r = evacuationResult('n1', { created: [], skipped: held });
    expect(r.held).toEqual(held);
    expect(r.queued).toMatch(/^Nothing was queued\. 1 Machine\(s\) held back and still on n1/);
    expect(r.queued).not.toMatch(/No Machine is assigned/);
  });
});

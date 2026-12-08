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
});

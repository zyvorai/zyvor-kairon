// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { ApiError, readableError } from './errors';

describe('readableError', () => {
  it('unwraps the error body', () => {
    expect(readableError('{"error":"name is required"}')).toBe('name is required');
  });

  it('shows the Kubernetes message instead of its JSON status', () => {
    const status = JSON.stringify({ kind: 'Status', message: 'machines "a" already exists', code: 409 });
    const body = JSON.stringify({ error: `kubernetes POST /apis/x/v1/namespaces/default/machines: HTTP 409: ${status}` });
    expect(readableError(body)).toBe('Kubernetes: machines "a" already exists (HTTP 409)');
  });

  it('keeps a Kubernetes error whose body is not a status', () => {
    expect(readableError('{"error":"kubernetes GET /api/v1/pods: HTTP 500: boom"}')).toBe('kubernetes GET /api/v1/pods: HTTP 500: boom');
  });

  it('passes plain text through', () => {
    expect(readableError('Bad Gateway\n')).toBe('Bad Gateway');
  });
});

describe('ApiError', () => {
  it('reads as a sentence and keeps the raw body', () => {
    const e = new ApiError(428, '{"error":"approval required","approval_id":"1"}');
    expect(String(e)).toBe('approval required');
    expect(e.status).toBe(428);
    expect(e.body).toContain('approval_id');
  });
});

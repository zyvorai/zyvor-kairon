// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { ApiError, friendlyError, readableError } from './errors';

describe('friendlyError', () => {
  it('keeps the server message of an API error', () => {
    expect(friendlyError(new ApiError(400, '{"error":"name is required"}'))).toBe('name is required');
  });
  it('explains a gateway failure', () => {
    expect(friendlyError(new ApiError(503, 'upstream down'))).toMatch(/not answering/);
  });
  it('shows what kairon-ui said even on a 502', () => {
    expect(friendlyError(new ApiError(502, '{"error":"node relay: connection refused"}'))).toBe('node relay: connection refused');
  });
  it('explains an unreachable server', () => {
    expect(friendlyError(new TypeError('Failed to fetch'))).toMatch(/Cannot reach/);
    expect(friendlyError(new TypeError('Load failed'))).toMatch(/Cannot reach/);
  });
  it('falls back for an empty body, plain errors and strings', () => {
    expect(friendlyError(new ApiError(500, ''))).toBe('Request failed (HTTP 500).');
    expect(friendlyError(new Error('boom'))).toBe('boom');
    expect(friendlyError('oops')).toBe('oops');
    expect(friendlyError('')).toBe('Something went wrong.');
  });
});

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

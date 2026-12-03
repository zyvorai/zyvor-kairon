// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { confirmReady } from './confirm';
import { PAGE_SIZE, visibleRows } from './paging';
import { absoluteTime, relativeTime } from './time';
import { ApiError } from './errors';
import { loginFailure, markSessionExpired, peekSessionExpired, clearSessionExpired, sessionRejected } from './session';

describe('confirmReady', () => {
  it('needs no typing when no name is required', () => {
    expect(confirmReady('', undefined)).toBe(true);
  });
  it('requires an exact name, forgiving surrounding whitespace only', () => {
    expect(confirmReady('web-1', 'web-1')).toBe(true);
    expect(confirmReady('  web-1 ', 'web-1')).toBe(true);
    expect(confirmReady('Web-1', 'web-1')).toBe(false);
    expect(confirmReady('', 'web-1')).toBe(false);
  });
});

describe('visibleRows', () => {
  const rows = Array.from({ length: 120 }, (_, i) => i);
  it('caps a long list and reports what is hidden', () => {
    const v = visibleRows(rows, PAGE_SIZE);
    expect(v.rows).toHaveLength(PAGE_SIZE);
    expect(v.hidden).toBe(70);
  });
  it('shows everything once the cap covers the list', () => {
    expect(visibleRows(rows, 200)).toEqual({ rows, hidden: 0 });
  });
});

describe('relativeTime', () => {
  const now = Date.parse('2026-12-02T12:00:00Z');
  it('words past and future offsets', () => {
    expect(relativeTime('2026-12-02T11:59:50Z', now)).toBe('just now');
    expect(relativeTime('2026-12-02T11:55:00Z', now)).toBe('5m ago');
    expect(relativeTime('2026-12-02T09:00:00Z', now)).toBe('3h ago');
    expect(relativeTime('2026-11-27T12:00:00Z', now)).toBe('5d ago');
    expect(relativeTime('2026-12-02T14:00:00Z', now)).toBe('in 2h');
  });
  it('never prints Invalid Date for missing, bad or zero timestamps', () => {
    expect(relativeTime(undefined, now)).toBe('-');
    expect(relativeTime('garbage', now)).toBe('-');
    expect(relativeTime('0001-01-01T00:00:00Z', now)).toBe('-');
    expect(absoluteTime('0001-01-01T00:00:00Z')).toBe('');
  });
});

describe('session expiry notice', () => {
  beforeEach(() => {
    const m = new Map<string, string>();
    vi.stubGlobal('sessionStorage', {
      getItem: (k: string) => m.get(k) ?? null,
      setItem: (k: string, v: string) => void m.set(k, v),
      removeItem: (k: string) => void m.delete(k),
    });
  });
  afterEach(() => vi.unstubAllGlobals());
  it('is remembered until cleared', () => {
    expect(peekSessionExpired()).toBe(false);
    markSessionExpired();
    expect(peekSessionExpired()).toBe(true);
    clearSessionExpired();
    expect(peekSessionExpired()).toBe(false);
  });
});

describe('loginFailure', () => {
  it('blames the credentials only for 401/403', () => {
    expect(loginFailure(new ApiError(401, '{"error":"bad"}'))).toBe('Wrong username or password.');
    expect(loginFailure(new ApiError(403, 'no'))).toBe('Wrong username or password.');
  });
  it('does not blame the password for a rate limit or an outage', () => {
    expect(loginFailure(new ApiError(429, 'slow down'))).toMatch(/Too many/);
    expect(loginFailure(new ApiError(503, 'x'))).toMatch(/not answering/);
    expect(loginFailure(new TypeError('Failed to fetch'))).toMatch(/Cannot reach/);
  });
});

describe('sessionRejected', () => {
  it('keeps the session when only the current password was mistyped', () => {
    expect(sessionRejected('/api/v1/auth/password', '{"error":"current password is incorrect"}')).toBe(false);
  });
  it('ends it for every other 401, the password route included', () => {
    expect(sessionRejected('/api/v1/auth/password', '{"error":"invalid or missing bearer token"}')).toBe(true);
    expect(sessionRejected('/api/v1/machines', '{"error":"current password is incorrect"}')).toBe(true);
  });
});

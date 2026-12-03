// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { friendlyError, readableError, ApiError } from './errors';

// When a signed-in session is rejected (401) the app returns to the sign-in
// screen. This flag lets that screen say why, instead of looking like a crash.
const KEY = 'kairon-session-expired';

export function markSessionExpired(): void {
  try {
    sessionStorage.setItem(KEY, '1');
  } catch {
    // storage blocked: the sign-in screen just will not explain itself
  }
}

export function peekSessionExpired(): boolean {
  try {
    return sessionStorage.getItem(KEY) === '1';
  } catch {
    return false;
  }
}

export function clearSessionExpired(): void {
  try {
    sessionStorage.removeItem(KEY);
  } catch {
    // nothing to clear
  }
}

// sessionRejected says whether a 401 means the session is no longer accepted.
// Changing your own password answers 401 for a mistyped current password too,
// which must stay on the Account page rather than sign the operator out.
export function sessionRejected(path: string, body: string): boolean {
  return !(path === '/api/v1/auth/password' && readableError(body) === 'current password is incorrect');
}

// loginFailure is the sentence for a failed sign-in. Only a 401/403 means the
// credentials were wrong; a rate limit or an unreachable server must not tell
// the operator their password is bad.
export function loginFailure(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.status === 401 || e.status === 403) return 'Wrong username or password.';
    if (e.status === 429) return 'Too many sign-in attempts. Wait a minute and try again.';
  }
  return friendlyError(e);
}

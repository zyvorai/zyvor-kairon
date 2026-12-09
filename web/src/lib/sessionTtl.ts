// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Why a typed session TTL (in minutes) cannot be used, or '' when it can. An empty box means no expiry.
export function ttlError(raw: string): string {
  const t = raw.trim();
  if (t === '') return '';
  if (!/^\d+$/.test(t) || !Number.isSafeInteger(Number(t)) || Number(t) < 1) {
    return 'TTL must be a whole number of minutes, 1 or more. Leave it empty for no expiry.';
  }
  return '';
}

// spec.ttlSeconds for a valid TTL, or undefined for an empty box.
export function ttlSeconds(raw: string): number | undefined {
  return raw.trim() === '' ? undefined : Number(raw.trim()) * 60;
}

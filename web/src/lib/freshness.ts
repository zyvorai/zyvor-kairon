// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Missing data reads as unknown, and old data says how old it is.

/** Polled data older than this has missed several refreshes. */
export const STALE_AFTER_MS = 20_000;

export function durationText(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`;
  return `${Math.floor(s / 86400)}d ${Math.floor((s % 86400) / 3600)}h`;
}

/**
 * staleNote says what is wrong with a polled value, or '' when it is current.
 * at is when the last good answer arrived; undefined means there never was one.
 */
export function staleNote(at: number | undefined, error: string, now: number, staleAfter = STALE_AFTER_MS): string {
  if (at === undefined) return error ? `Unknown: ${error}` : '';
  if (!error && now - at <= staleAfter) return '';
  return `Showing data from ${durationText(now - at)} ago. ${error ? `Refresh failed: ${error}` : 'No newer answer yet.'}`;
}

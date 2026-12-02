// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// relativeTime renders an ISO timestamp as "3m ago" / "in 2h" for lists; the
// absolute time belongs in a tooltip (see components/Time.tsx). Anything that
// does not parse, or is the Go zero time, is "-" so no page shows "Invalid Date".
export function relativeTime(ts: string | undefined, now: number = Date.now()): string {
  const t = ts ? Date.parse(ts) : NaN;
  if (!Number.isFinite(t) || new Date(t).getUTCFullYear() < 1971) return '-';
  const diff = Math.round((t - now) / 1000);
  const abs = Math.abs(diff);
  let text: string;
  if (abs < 45) return 'just now';
  if (abs < 90 * 60) text = `${Math.max(1, Math.round(abs / 60))}m`;
  else if (abs < 36 * 3600) text = `${Math.round(abs / 3600)}h`;
  else if (abs < 45 * 86400) text = `${Math.round(abs / 86400)}d`;
  else text = `${Math.round(abs / (30 * 86400))}mo`;
  return diff < 0 ? `${text} ago` : `in ${text}`;
}

export function absoluteTime(ts: string | undefined): string {
  const t = ts ? Date.parse(ts) : NaN;
  if (!Number.isFinite(t) || new Date(t).getUTCFullYear() < 1971) return '';
  return new Date(t).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'medium' });
}

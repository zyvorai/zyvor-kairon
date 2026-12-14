// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// The VM's PSI (Pressure Stall Information) reading, as kairon-node returns it
// (internal/fluxvm/diagnostics.go, Pressure): CPU has only "some"; memory and
// IO have "some" and "full". Any entry may be absent.

export interface PressureRow {
  resource: string;
  kind: 'some' | 'full';
  avg10: number;
  avg60: number;
  avg300: number;
  /** Total stall time in microseconds since the VM started. */
  totalUs: number;
}

const KEYS: { key: string; resource: string; kind: 'some' | 'full' }[] = [
  { key: 'cpu_some', resource: 'CPU', kind: 'some' },
  { key: 'memory_some', resource: 'Memory', kind: 'some' },
  { key: 'memory_full', resource: 'Memory', kind: 'full' },
  { key: 'io_some', resource: 'Disk I/O', kind: 'some' },
  { key: 'io_full', resource: 'Disk I/O', kind: 'full' },
];

const num = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : 0);

// parsePressure returns the rows present in a pressure reply, or undefined
// when the value is not a PSI document (the raw view is shown instead).
export function parsePressure(value: unknown): PressureRow[] | undefined {
  if (!value || typeof value !== 'object') return undefined;
  const doc = value as Record<string, unknown>;
  const rows: PressureRow[] = [];
  for (const { key, resource, kind } of KEYS) {
    const r = doc[key];
    if (!r || typeof r !== 'object') continue;
    const rec = r as Record<string, unknown>;
    rows.push({ resource, kind, avg10: num(rec.avg10), avg60: num(rec.avg60), avg300: num(rec.avg300), totalUs: num(rec.total) });
  }
  return rows.length ? rows : undefined;
}

export function formatStall(us: number): string {
  if (us < 1000) return `${us} µs`;
  if (us < 1_000_000) return `${(us / 1000).toFixed(1)} ms`;
  if (us < 60_000_000) return `${(us / 1_000_000).toFixed(1)} s`;
  return `${(us / 60_000_000).toFixed(1)} min`;
}

const KIND = {
  some: 'some = share of time at least one task was stalled waiting',
  full: 'full = share of time every task was stalled waiting',
};
export const kindHint = (k: 'some' | 'full'): string => KIND[k];

// pressureSentence is the one-line summary: the worst 10-second reading.
export function pressureSentence(rows: PressureRow[]): string {
  const worst = rows.reduce((a, b) => (b.avg10 > a.avg10 ? b : a));
  if (worst.avg10 < 1) return 'No resource is under pressure: tasks in this VM are not waiting on CPU, memory or disk.';
  return `Highest pressure: ${worst.resource} (${worst.kind}) at ${worst.avg10.toFixed(1)}% over the last 10 seconds.`;
}

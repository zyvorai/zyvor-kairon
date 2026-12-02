// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

export const PAGE_SIZE = 50;

// visibleRows caps a long list so a table of thousands does not render them
// all at once; the table offers "Show more" to widen the cap.
export function visibleRows<T>(rows: T[], shown: number): { rows: T[]; hidden: number } {
  const n = Math.max(0, shown);
  return { rows: rows.length > n ? rows.slice(0, n) : rows, hidden: Math.max(0, rows.length - n) };
}

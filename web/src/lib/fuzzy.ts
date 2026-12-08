// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Tiny subsequence scorer for the command palette. Higher is better;
// null means "no match". Consecutive and word-start hits score more, and
// shorter candidates win ties.
export function fuzzyScore(query: string, text: string): number | null {
  const q = query.trim().toLowerCase();
  if (!q) return 0;
  const t = text.toLowerCase();
  let ti = 0;
  let score = 0;
  let run = 0;
  for (const ch of q) {
    const idx = t.indexOf(ch, ti);
    if (idx === -1) return null;
    const wordStart = idx === 0 || /[\s\-_/]/.test(t[idx - 1]);
    run = idx === ti ? run + 1 : 1;
    score += 1 + run * 2 + (wordStart ? 3 : 0);
    ti = idx + 1;
  }
  return score - t.length * 0.01;
}

// textOf is matched as a subsequence. alsoOf names secondary fields (a status,
// a group) that only match when they contain the query as typed: a subsequence
// over them would pick letters out of unrelated words.
export function fuzzyFilter<T>(items: T[], query: string, textOf: (i: T) => string, alsoOf: (i: T) => string[] = () => []): T[] {
  const q = query.trim().toLowerCase();
  if (!q) return items;
  return items
    .map((i) => ({ i, s: fuzzyScore(q, textOf(i)) ?? (alsoOf(i).some((f) => f.toLowerCase().includes(q)) ? 0 : null) }))
    .filter((x): x is { i: T; s: number } => x.s !== null)
    .sort((a, b) => b.s - a.s)
    .map((x) => x.i);
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

interface Named {
  metadata?: { name?: string };
}

// namesOf returns the distinct, sorted names of a list response, ignoring a
// missing list and items without a name. It feeds the <datalist> suggestions.
export function namesOf(items: Named[] | null | undefined): string[] {
  const out = new Set<string>();
  for (const it of items ?? []) {
    const n = it?.metadata?.name;
    if (n) out.add(n);
  }
  return [...out].sort((a, b) => a.localeCompare(b));
}

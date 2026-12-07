// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

export type Theme = 'dark' | 'light' | 'system';
const KEY = 'kairon_theme';

export function storedTheme(): Theme {
  try {
    const v = localStorage.getItem(KEY);
    if (v === 'dark' || v === 'light' || v === 'system') return v;
  } catch {
    /* private mode */
  }
  return 'dark';
}

// Cycle used by the nav toggle: dark, light, then follow the system.
export function nextTheme(t: Theme): Theme {
  return t === 'dark' ? 'light' : t === 'light' ? 'system' : 'dark';
}

export function resolveTheme(t: Theme, prefersDark: boolean): 'dark' | 'light' {
  return t === 'system' ? (prefersDark ? 'dark' : 'light') : t;
}

export function applyTheme(t: Theme) {
  const prefersDark = typeof window !== 'undefined' && window.matchMedia?.('(prefers-color-scheme: dark)').matches;
  const resolved = resolveTheme(t, !!prefersDark);
  document.documentElement.dataset.theme = resolved;
  document.querySelector('meta[name="theme-color"]')?.setAttribute('content', resolved === 'dark' ? '#000000' : '#f5f5f7');
  try {
    localStorage.setItem(KEY, t);
  } catch {
    /* ignore */
  }
}

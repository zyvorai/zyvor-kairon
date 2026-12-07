// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
// @ts-ignore: node builtin, no @types/node in this dependency-light project
import { readFileSync } from 'node:fs';
import { contrast, over, parseColor, readTokens, RGBA } from './contrast';

const tokensCss: string = readFileSync(new URL('../styles/tokens.css', import.meta.url), 'utf8');

const c = (v: string): RGBA => {
  const p = parseColor(v);
  if (!p) throw new Error('unparseable colour ' + v);
  return p;
};

describe('contrast helpers', () => {
  it('computes known ratios', () => {
    expect(contrast(c('#000'), c('#fff'))).toBeCloseTo(21, 0);
    expect(contrast(c('#777'), c('#fff'))).toBeCloseTo(4.48, 1);
    expect(parseColor('rgba(255, 255, 255, 0.5)')).toEqual([255, 255, 255, 0.5]);
    expect(parseColor('nonsense')).toBeNull();
  });
});

// WCAG AA: 4.5:1 for text. Pairs are [foreground token, background token].
const TEXT_PAIRS: [string, string][] = [
  ['--text', '--bg-page'],
  ['--text', '--bg-elevated'],
  ['--text-2', '--bg-page'],
  ['--text-2', '--bg-elevated'],
  ['--text-3', '--bg-page'],
  ['--text-3', '--bg-elevated'],
  ['--text-faint', '--bg-elevated'],
  ['--accent', '--bg-page'],
  ['--accent', '--bg-elevated'],
  ['--danger', '--bg-elevated'],
  ['--ok', '--bg-elevated'],
  ['--warn', '--bg-elevated'],
  ['--info', '--bg-elevated'],
  ['--idle', '--bg-elevated'],
  ['--tone-ink-sky', '--bg-page'],
  ['--tone-ink-violet', '--bg-page'],
  ['--tone-ink-emerald', '--bg-page'],
  ['--tone-ink-amber', '--bg-page'],
  ['--tone-ink-rose', '--bg-page'],
];
// Status badges sit on a translucent tint of their own colour.
const BADGES: [string, string][] = [
  ['--ok', '--ok-bg'],
  ['--warn', '--warn-bg'],
  ['--danger', '--danger-bg'],
  ['--info', '--info-bg'],
  ['--idle', '--idle-bg'],
];

for (const [name, selector] of [
  ['dark', ':root[data-theme="dark"]'],
  ['light', ':root[data-theme="light"]'],
] as const) {
  describe(`${name} theme meets WCAG AA`, () => {
    const t = readTokens(tokensCss, selector);
    const page = c(t['--bg-page']);
    const elevated = c(t['--bg-elevated']);
    it.each(TEXT_PAIRS)('%s on %s', (fg, bg) => {
      expect(t[fg], fg).toBeDefined();
      const bgc = bg === '--bg-page' ? page : elevated;
      expect(contrast(c(t[fg]), bgc)).toBeGreaterThanOrEqual(4.5);
    });
    it.each(BADGES)('badge %s on %s', (fg, bg) => {
      // The tint is translucent: flatten it onto the card first.
      const flat = over(c(t[bg]), elevated);
      expect(contrast(c(t[fg]), flat)).toBeGreaterThanOrEqual(4.5);
    });
  });
}

describe('primary button', () => {
  it('white on the blue fill is AA', () => {
    expect(contrast(c('#ffffff'), c('#0071e3'))).toBeGreaterThanOrEqual(4.5);
    expect(contrast(c('#ffffff'), c('#0066cc'))).toBeGreaterThanOrEqual(4.5);
  });
});

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { syncScrollFocus } from './scrollfocus';

function box(scrollWidth: number, clientWidth: number, attrs: Record<string, string> = {}, tagName = 'DIV') {
  return {
    tagName,
    scrollWidth,
    clientWidth,
    scrollHeight: 100,
    clientHeight: 100,
    attrs,
    getAttribute: (k: string) => attrs[k] ?? null,
    setAttribute: (k: string, v: string) => void (attrs[k] = v),
    removeAttribute: (k: string) => void delete attrs[k],
  };
}

describe('syncScrollFocus', () => {
  it('gives only overflowing boxes a tab stop', () => {
    const wide = box(900, 360);
    const fits = box(360, 360);
    syncScrollFocus([wide, fits]);
    expect(wide.attrs.tabindex).toBe('0');
    expect(fits.attrs.tabindex).toBeUndefined();
  });

  it('names a focusable wrapper but leaves a table its own role', () => {
    const wraps = [box(900, 360), box(900, 360)];
    const table = box(900, 360, {}, 'TABLE');
    syncScrollFocus([...wraps, table]);
    expect(wraps.map((w) => w.attrs['aria-label'])).toEqual(['Scrollable table 1', 'Scrollable table 2']);
    expect(wraps[0].attrs.role).toBe('region');
    expect(table.attrs).toEqual({ tabindex: '0' });
  });

  it('removes the tab stop once the box fits again, leaving other values alone', () => {
    const shrunk = box(360, 360, { tabindex: '0' });
    const own = box(360, 360, { tabindex: '-1' });
    syncScrollFocus([shrunk, own]);
    expect(shrunk.attrs.tabindex).toBeUndefined();
    expect(own.attrs.tabindex).toBe('-1');
  });
});

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { CLOSED, isOutsideMenu, menuReducer } from './menu';

describe('menuReducer', () => {
  it('hover then click keeps the menu open (the first-click bug)', () => {
    let s = menuReducer(CLOSED, { type: 'hover', group: 'Compute' });
    expect(s.open).toBe('Compute');
    s = menuReducer(s, { type: 'click', group: 'Compute' });
    expect(s).toEqual({ open: 'Compute', pinned: true });
  });
  it('a second click closes', () => {
    const s = menuReducer({ open: 'Compute', pinned: true }, { type: 'click', group: 'Compute' });
    expect(s).toEqual(CLOSED);
  });
  it('leaving closes an unpinned menu but not a pinned one', () => {
    expect(menuReducer({ open: 'Compute', pinned: false }, { type: 'leave' })).toEqual(CLOSED);
    expect(menuReducer({ open: 'Compute', pinned: true }, { type: 'leave' }).open).toBe('Compute');
  });
  it('hovering a sibling switches a pinned menu', () => {
    expect(menuReducer({ open: 'Compute', pinned: true }, { type: 'hover', group: 'Lifecycle' })).toEqual({ open: 'Lifecycle', pinned: true });
  });
  it('keyboard toggle opens then closes; escape closes', () => {
    let s = menuReducer(CLOSED, { type: 'key-toggle', group: 'Policy' });
    expect(s.open).toBe('Policy');
    s = menuReducer(s, { type: 'key-toggle', group: 'Policy' });
    expect(s).toEqual(CLOSED);
    expect(menuReducer({ open: 'x', pinned: true }, { type: 'close' })).toEqual(CLOSED);
  });
});

describe('isOutsideMenu', () => {
  const at = (inside: boolean) => ({ closest: () => (inside ? {} : null) });
  it('keeps the menu for its triggers and panel, closes for anything else', () => {
    expect(isOutsideMenu(at(true))).toBe(false);
    expect(isOutsideMenu(at(false))).toBe(true);
    expect(isOutsideMenu(null)).toBe(false);
  });
});

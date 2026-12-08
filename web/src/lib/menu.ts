// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// State machine for the top-nav dropdowns. Hover opens a menu for quick
// browsing; a click "pins" it open so the menu does not vanish when the
// pointer drifts away. The bug this replaces: hover opened the menu, then
// the same click toggled it shut again, so the first click on "Compute"
// appeared to do nothing.

export interface MenuState {
  open: string | null;
  pinned: boolean;
}

export type MenuEvent =
  | { type: 'hover'; group: string }
  | { type: 'leave' }
  | { type: 'click'; group: string }
  | { type: 'key-toggle'; group: string }
  | { type: 'close' };

export const CLOSED: MenuState = { open: null, pinned: false };

export function menuReducer(s: MenuState, e: MenuEvent): MenuState {
  switch (e.type) {
    case 'hover':
      // A pinned menu stays until dismissed; hovering a sibling switches it.
      return s.pinned && s.open === e.group ? s : { open: e.group, pinned: s.pinned && s.open !== null };
    case 'leave':
      return s.pinned ? s : CLOSED;
    case 'click':
      // First click always leaves the menu open (and pinned); a second click on the same trigger closes.
      return s.open === e.group && s.pinned ? CLOSED : { open: e.group, pinned: true };
    case 'key-toggle':
      return s.open === e.group ? CLOSED : { open: e.group, pinned: true };
    case 'close':
      return CLOSED;
  }
}

// isOutsideMenu says whether pressing or focusing target leaves the open menu:
// anything but a menu trigger or the menu panel does, including the rest of the
// nav bar (search, theme, namespace, account).
export function isOutsideMenu(target: { closest?: (selector: string) => unknown } | null): boolean {
  return !!target?.closest && !target.closest('.gn-links, .mega');
}

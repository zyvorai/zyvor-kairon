// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// A table that scrolls (sideways on a phone, or either way in a tall wrapper)
// has to be reachable by keyboard, or the hidden columns cannot be read without
// a pointer. Only boxes that really overflow get a tab stop.
export const SCROLL_BOXES = '.table-wrap, table.datatable';

type Box = Pick<HTMLElement, 'tagName' | 'scrollWidth' | 'clientWidth' | 'scrollHeight' | 'clientHeight' | 'getAttribute' | 'setAttribute' | 'removeAttribute'>;

export function syncScrollFocus(boxes: Iterable<Box>): void {
  let n = 0;
  for (const box of boxes) {
    // A wrapper needs a role and a name once it is focusable; a <table> keeps its own.
    const wrapper = box.tagName !== 'TABLE';
    const overflows = box.scrollWidth > box.clientWidth + 1 || box.scrollHeight > box.clientHeight + 1;
    if (overflows) {
      if (box.getAttribute('tabindex') === null) box.setAttribute('tabindex', '0');
      if (wrapper) {
        box.setAttribute('role', 'region');
        box.setAttribute('aria-label', `Scrollable table ${++n}`);
      }
    } else if (box.getAttribute('tabindex') === '0') {
      box.removeAttribute('tabindex');
      if (wrapper) {
        box.removeAttribute('role');
        box.removeAttribute('aria-label');
      }
    }
  }
}

// watchScrollFocus keeps the tab stops right as pages load, poll and resize.
export function watchScrollFocus(root: HTMLElement): () => void {
  let frame = 0;
  const schedule = () => {
    if (frame) return;
    frame = requestAnimationFrame(() => {
      frame = 0;
      syncScrollFocus(root.querySelectorAll<HTMLElement>(SCROLL_BOXES));
    });
  };
  const observer = new MutationObserver(schedule);
  observer.observe(root, { childList: true, subtree: true, characterData: true });
  window.addEventListener('resize', schedule);
  schedule();
  return () => {
    observer.disconnect();
    window.removeEventListener('resize', schedule);
    cancelAnimationFrame(frame);
  };
}

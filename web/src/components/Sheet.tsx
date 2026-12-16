// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { X } from 'lucide-react';
import { ReactNode, useEffect, useId, useRef } from 'react';

// useRestoreFocus returns focus to what had it before the dialog rendered. The
// opener is read while rendering: an autoFocus field takes focus at commit,
// before any effect runs, and would otherwise be taken for the opener.
export function useRestoreFocus() {
  const opener = useRef<Element | null>(typeof document === 'undefined' ? null : document.activeElement);
  useEffect(
    () => () => {
      const el = opener.current as HTMLElement | null;
      if (el?.isConnected && el !== document.body) el.focus?.();
    },
    [],
  );
}

// Focus-trapping modal sheet used for create flows.
export default function Sheet({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  const titleId = useId();
  // The latest onClose, so a parent re-render (a new inline callback) does not re-run the effect and steal focus back to the first field.
  useRestoreFocus();
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  useEffect(() => {
    const root = ref.current;
    const focusable = () =>
      Array.from(root?.querySelectorAll<HTMLElement>('button,[href],input,select,textarea,[tabindex]:not([tabindex="-1"])') ?? []).filter((e) => !e.hasAttribute('disabled'));
    (focusable()[1] ?? focusable()[0])?.focus();
    const onKey = (e: KeyboardEvent) => {
      // A confirmation can open over a form sheet: only the topmost one answers.
      const sheets = document.querySelectorAll('.sheet');
      if (sheets[sheets.length - 1] !== root) return;
      if (e.key === 'Escape') return (e.preventDefault(), closeRef.current());
      if (e.key !== 'Tab') return;
      const f = focusable();
      if (!f.length) return;
      const first = f[0];
      const last = f[f.length - 1];
      if (e.shiftKey && document.activeElement === first) (e.preventDefault(), last.focus());
      else if (!e.shiftKey && document.activeElement === last) (e.preventDefault(), first.focus());
    };
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('keydown', onKey);
    };
  }, []);
  return (
    <div className="scrim" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="sheet" role="dialog" aria-modal="true" aria-labelledby={titleId} ref={ref}>
        <div className="sheet-head">
          <h2 id={titleId}>{title}</h2>
          <button className="icon ghost" onClick={onClose} aria-label="Close">
            <X size={16} />
          </button>
        </div>
        <div className="sheet-body">{children}</div>
      </div>
    </div>
  );
}

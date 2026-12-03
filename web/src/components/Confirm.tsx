// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { createContext, ReactNode, useCallback, useContext, useEffect, useRef, useState } from 'react';
import { confirmReady } from '../lib/confirm';
import Sheet from './Sheet';

export interface ConfirmOptions {
  title: string;
  body: ReactNode;
  // Label of the action button, e.g. "Delete machine".
  confirmLabel?: string;
  // When set, the operator must type this exactly before the action enables:
  // used for irreversible deletes.
  typeName?: string;
  danger?: boolean;
}

type Ask = (o: ConfirmOptions) => Promise<boolean>;

// Outside a provider (tests, isolated renders) fall back to the browser prompt
// so a destructive action is never silently approved.
const Ctx = createContext<Ask>(async (o) => (typeof window !== 'undefined' && window.confirm ? window.confirm(`${o.title}`) : false));

export function useConfirm(): Ask {
  return useContext(Ctx);
}

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState<(ConfirmOptions & { id: number }) | null>(null);
  const resolver = useRef<((ok: boolean) => void) | null>(null);
  const ask = useCallback<Ask>((o) => {
    resolver.current?.(false);
    return new Promise<boolean>((resolve) => {
      resolver.current = resolve;
      setOpen({ ...o, id: Date.now() });
    });
  }, []);
  const settle = useCallback((ok: boolean) => {
    resolver.current?.(ok);
    resolver.current = null;
    setOpen(null);
  }, []);
  // Back, forward or a typed address leaves the page the question was about.
  useEffect(() => {
    const cancel = () => settle(false);
    window.addEventListener('hashchange', cancel);
    return () => window.removeEventListener('hashchange', cancel);
  }, [settle]);
  return (
    <Ctx.Provider value={ask}>
      {children}
      {open && <ConfirmDialog key={open.id} {...open} onSettle={settle} />}
    </Ctx.Provider>
  );
}

function ConfirmDialog({ title, body, confirmLabel, typeName, danger = true, onSettle }: ConfirmOptions & { onSettle: (ok: boolean) => void }) {
  const [typed, setTyped] = useState('');
  const ready = confirmReady(typed, typeName);
  return (
    <Sheet title={title} onClose={() => onSettle(false)}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (ready) onSettle(true);
        }}
      >
        <div className="msg" style={{ marginTop: 0 }}>{body}</div>
        {typeName && (
          <label style={{ display: 'grid', gap: 6, margin: '12px 0' }}>
            <span>
              Type <b>{typeName}</b> to confirm
            </span>
            <input value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} aria-label={`Type ${typeName} to confirm`} />
          </label>
        )}
        <div className="formactions">
          <button type="button" onClick={() => onSettle(false)}>
            Cancel
          </button>
          <button type="submit" className={danger ? 'danger' : 'primary'} disabled={!ready}>
            {confirmLabel ?? 'Confirm'}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

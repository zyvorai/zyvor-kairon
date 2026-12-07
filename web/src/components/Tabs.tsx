// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { ReactNode, useId } from 'react';

export interface TabDef {
  id: string;
  label: string;
  /** Optional small badge text (e.g. a count). */
  badge?: string;
  tone?: 'danger';
}

// WAI-ARIA tabs with roving tabindex: Left/Right/Home/End move between tabs.
export default function Tabs({ tabs, value, onChange, children, label }: { tabs: TabDef[]; value: string; onChange: (id: string) => void; children: ReactNode; label: string }) {
  const uid = useId();
  const idx = Math.max(0, tabs.findIndex((t) => t.id === value));
  function onKey(e: React.KeyboardEvent) {
    let next = idx;
    if (e.key === 'ArrowRight') next = (idx + 1) % tabs.length;
    else if (e.key === 'ArrowLeft') next = (idx - 1 + tabs.length) % tabs.length;
    else if (e.key === 'Home') next = 0;
    else if (e.key === 'End') next = tabs.length - 1;
    else return;
    e.preventDefault();
    onChange(tabs[next].id);
    document.getElementById(`${uid}-tab-${tabs[next].id}`)?.focus();
  }
  return (
    <div className="itabs">
      <div className="itablist" role="tablist" aria-label={label} onKeyDown={onKey}>
        {tabs.map((t) => (
          <button
            key={t.id}
            id={`${uid}-tab-${t.id}`}
            role="tab"
            type="button"
            aria-selected={t.id === value}
            aria-controls={`${uid}-panel`}
            tabIndex={t.id === value ? 0 : -1}
            className={'tab' + (t.id === value ? ' on' : '') + (t.tone ? ` ${t.tone}` : '')}
            onClick={() => onChange(t.id)}
          >
            {t.label}
            {t.badge && <span className="tabbadge">{t.badge}</span>}
          </button>
        ))}
      </div>
      <div className="tabpanel" role="tabpanel" id={`${uid}-panel`} aria-labelledby={`${uid}-tab-${value}`} tabIndex={0}>
        {children}
      </div>
    </div>
  );
}

// A titled group inside a tab, with optional helper text.
export function Section({ title, help, children }: { title: string; help?: ReactNode; children: ReactNode }) {
  return (
    <section className="sect">
      <h4>{title}</h4>
      {help && <p className="help">{help}</p>}
      {children}
    </section>
  );
}

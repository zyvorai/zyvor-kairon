// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { KeyboardEvent, useEffect, useId, useRef, useState } from 'react';
import { Choice, matchChoices } from '../lib/pick';

const STATE_WORD = { ok: 'Ready', wait: 'Will wait', no: 'Not eligible' } as const;

// Picker is a searchable list of the objects a form can act on, saying why the
// others cannot be used. It stays a text field: while the list is unknown
// (choices null) a name can still be typed.
export default function Picker({
  label,
  noun,
  value,
  onChange,
  choices,
  placeholder,
  required,
  quiet,
}: {
  label: string;
  noun: string;
  value: string;
  onChange: (v: string) => void;
  choices: Choice[] | null;
  placeholder?: string;
  required?: boolean;
  // The form already says why the chosen entry is refused.
  quiet?: boolean;
}) {
  const id = useId();
  const input = useRef<HTMLInputElement>(null);
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(-1);
  const shown = matchChoices(choices ?? [], value);
  const chosen = choices?.find((c) => c.name === value);
  const expanded = open && !!choices;
  const note = !choices || !value || expanded ? '' : chosen ? (chosen.state === 'ok' || quiet ? '' : chosen.detail) : `No ${noun} named ${value} in this namespace.`;

  // A refused choice must not be submitted.
  useEffect(() => {
    input.current?.setCustomValidity(!quiet && chosen?.state === 'no' ? chosen.detail : '');
  }, [chosen?.state, chosen?.detail, quiet]);
  useEffect(() => {
    if (expanded && active >= 0) document.getElementById(`${id}-${active}`)?.scrollIntoView({ block: 'nearest' });
  }, [active, expanded, id]);

  const pick = (c: Choice) => {
    if (c.state === 'no') return;
    onChange(c.name);
    setOpen(false);
  };
  const show = () => {
    setOpen(true);
    setActive(-1);
  };
  function onKeyDown(e: KeyboardEvent) {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      if (!expanded) return show();
      const step = e.key === 'ArrowDown' ? 1 : -1;
      setActive((a) => (shown.length ? (a < 0 && step < 0 ? shown.length - 1 : (a + step + shown.length) % shown.length) : -1));
    } else if (e.key === 'Enter' && expanded && shown[active]) {
      e.preventDefault();
      pick(shown[active]);
    } else if (e.key === 'Escape' && expanded) {
      // Only the list closes, not a sheet around it.
      e.preventDefault();
      e.stopPropagation();
      setOpen(false);
    }
  }

  return (
    <div className="picker">
      <label htmlFor={id}>{label}</label>
      <input
        id={id}
        ref={input}
        role="combobox"
        aria-expanded={expanded}
        aria-controls={`${id}-list`}
        aria-autocomplete="list"
        aria-activedescendant={expanded && shown[active] ? `${id}-${active}` : undefined}
        aria-describedby={note ? `${id}-note` : undefined}
        autoComplete="off"
        spellCheck={false}
        required={required}
        value={value}
        placeholder={placeholder}
        onChange={(e) => (onChange(e.target.value), show())}
        onClick={show}
        onBlur={() => setOpen(false)}
        onKeyDown={onKeyDown}
      />
      {/* mousedown is cancelled so that the input keeps focus while an option is clicked. */}
      <ul id={`${id}-list`} role="listbox" aria-label={label} className="picker-list" hidden={!expanded} onMouseDown={(e) => e.preventDefault()}>
        {shown.map((c, i) => (
          <li
            key={c.name}
            id={`${id}-${i}`}
            role="option"
            aria-selected={c.name === value}
            aria-disabled={c.state === 'no' || undefined}
            className={`picker-option ${c.state}${i === active ? ' active' : ''}`}
            onClick={() => pick(c)}
          >
            <span className="picker-name">{c.name}</span>
            <span className="picker-state">{STATE_WORD[c.state]}</span>
            <span className="picker-detail">{c.detail}</span>
          </li>
        ))}
        {shown.length === 0 && (
          <li role="presentation" className="picker-none">
            {choices?.length ? `No ${noun} matches "${value}".` : `There is no ${noun} in this namespace.`}
          </li>
        )}
      </ul>
      {note && (
        <span id={`${id}-note`} className={`picker-note ${chosen?.state ?? 'wait'}`} role="status">
          {note}
        </span>
      )}
    </div>
  );
}

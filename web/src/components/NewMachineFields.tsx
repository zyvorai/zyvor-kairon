// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api, apiErrorText } from '../api';
import { ApiError } from '../lib/errors';
import type { NodeCapacity } from '../lib/capacity';
import { CUSTOM_SIZE, cpuError, dedupeSentences, fitSummary, memoryError, SIZES, sizeErrors, sizeOf } from '../lib/newMachine';

// SizeFields offers common sizes or exact quantities, and says whether any node
// has room. A warning never blocks: capacity can change before scheduling.
export function SizeFields({ cpu, memory, onChange }: { cpu: string; memory: string; onChange: (next: { cpu: string; memory: string }) => void }) {
  // Asked for even while the quantities match a preset.
  const [custom, setCustom] = useState(false);
  const selected = custom ? CUSTOM_SIZE : sizeOf(cpu, memory);
  const [fit, setFit] = useState<{ fits: boolean; text: string } | null>(null);

  // Both quantities are checked here, so both problems show at once and the server is asked only about a size it can read.
  const errors = sizeErrors(cpu, memory);
  const bad = errors.length > 0;
  useEffect(() => {
    let live = true;
    setFit(null);
    if (bad) return;
    const timer = setTimeout(() => {
      api<NodeCapacity[]>(`/api/v1/nodes/capacity?cpu=${encodeURIComponent(cpu)}&memory=${encodeURIComponent(memory)}`)
        .then((r) => live && setFit(fitSummary(r ?? [])))
        // 400 is a quantity the server cannot read; anything else leaves capacity unknown.
        .catch((e) => live && e instanceof ApiError && e.status === 400 && setFit({ fits: false, text: dedupeSentences(apiErrorText(e)) }));
    }, 300);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [cpu, memory, bad]);

  return (
    <fieldset className="full sizes">
      <legend>Size</legend>
      <div className="sizeoptions">
        {[...SIZES, { id: CUSTOM_SIZE, label: 'Custom', cpu: '', memory: '' }].map((s) => (
          <label key={s.id} className="sizeoption">
            <input
              type="radio"
              name="machine-size"
              checked={selected === s.id}
              onChange={() => {
                setCustom(s.id === CUSTOM_SIZE);
                if (s.id !== CUSTOM_SIZE) onChange({ cpu: s.cpu, memory: s.memory });
              }}
            />
            <span>{s.label}</span>
            <small>{s.cpu ? `${s.cpu} CPU · ${s.memory}` : 'any CPU and memory'}</small>
          </label>
        ))}
      </div>
      {selected === CUSTOM_SIZE && (
        <div className="formgrid">
          <label>
            CPU
            <input value={cpu} onChange={(e) => (setCustom(true), onChange({ cpu: e.target.value, memory }))} placeholder="2 or 500m" aria-invalid={!!cpuError(cpu)} aria-describedby={cpuError(cpu) ? 'size-err' : undefined} />
          </label>
          <label>
            Memory
            <input value={memory} onChange={(e) => (setCustom(true), onChange({ cpu, memory: e.target.value }))} placeholder="2Gi" aria-invalid={!!memoryError(memory)} aria-describedby={memoryError(memory) ? 'size-err' : undefined} />
          </label>
        </div>
      )}
      {selected === CUSTOM_SIZE && bad && (
        <ul id="size-err" role="alert" className="msg error sizeerrors">
          {errors.map((e) => (
            <li key={e}>{e}</li>
          ))}
        </ul>
      )}
      <p className={`help${fit && !fit.fits ? ' sizewarn' : ''}`} role="status">
        {fit?.text}
      </p>
    </fieldset>
  );
}

// NoLoginAck is asked for while the form carries no way in: it sets no password.
export function NoLoginAck({ checked, onChange }: { checked: boolean; onChange: (v: boolean) => void }) {
  return (
    <div className="full nologin" role="group" aria-label="No way to log in">
      <p id="nologin-why">
        Without an SSH key you may not be able to log in: this form sets no password, so only an account already built into the image would work.
      </p>
      <label>
        <input type="checkbox" required checked={checked} onChange={(e) => onChange(e.target.checked)} aria-describedby="nologin-why" />
        <span>Create it without an SSH key anyway</span>
      </label>
    </div>
  );
}

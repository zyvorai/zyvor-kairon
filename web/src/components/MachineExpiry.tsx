// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useState } from 'react';
import { apiJSON, isViewer } from '../api';
import { friendlyError } from '../lib/errors';
import { EXPIRY_LOSES, LIFETIME_CHOICES, expiresAt, expiryAftermath, expiryText } from '../lib/expiry';
import { absoluteTime } from '../lib/time';
import type { Machine } from '../types';
import { useToast } from './Toast';

// Shown for a Machine with a lifetime: time left, extend, keep forever.
export default function MachineExpiry({ machine, namespace, onChanged }: { machine: Machine; namespace: string; onChanged: () => unknown }) {
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const text = expiryText(machine);
  if (!text) return null;
  const at = expiresAt(machine);
  const note = expiryAftermath(machine);
  const name = machine.metadata.name;

  async function change(body: { extendSeconds: number } | { keepForever: true }, done: string) {
    setBusy(true);
    setError('');
    try {
      await apiJSON(`/api/v1/machines/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/lifetime`, 'POST', body);
      toast(done);
      await onChanged();
    } catch (e) {
      setError(friendlyError(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="problem sev-warn" role="group" aria-label="Expiry">
      <h4>{text.charAt(0).toUpperCase() + text.slice(1)}</h4>
      {at !== undefined && <p className="help">{absoluteTime(new Date(at).toISOString())}. {EXPIRY_LOSES}</p>}
      {note && <p>{note}</p>}
      {!isViewer() && !machine.metadata.deletionTimestamp && (
        <div className="rowactions left">
          {at !== undefined && LIFETIME_CHOICES.map((c) => (
            <button key={c.seconds} className="sm" disabled={busy} onClick={() => change({ extendSeconds: c.seconds }, `Extended ${name} by ${c.label}`)}>
              Extend {c.label}
            </button>
          ))}
          <button className="sm ghost" disabled={busy} onClick={() => change({ keepForever: true }, `${name} no longer expires`)}>Keep forever</button>
        </div>
      )}
      {error && <p role="alert" className="msg error">{error}</p>}
    </div>
  );
}

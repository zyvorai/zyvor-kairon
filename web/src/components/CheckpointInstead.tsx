// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useState } from 'react';
import { apiErrorText, apiJSON, isAdmin, isViewer } from '../api';
import { RESTORING_NOTE, checkpointBlock, restoreInProgress } from '../lib/checkpoint';
import { machineHash } from '../lib/machineRoute';
import { controlSocketMissing } from '../lib/problems';
import type { Machine } from '../types';
import { useToast } from './Toast';

// checkpointUnavailable says why a VM-state checkpoint of m cannot be saved
// now, or ''. The server enforces the same gates.
export function checkpointUnavailable(m: Machine, o: { consoleEnabled: boolean; admin: boolean; viewer: boolean }): string {
  if (o.viewer) return 'Your account is read-only.';
  const block = checkpointBlock({ consoleEnabled: o.consoleEnabled, admin: o.admin, hasRuntime: !!m.status?.runtimeID && !!m.spec.nodeName });
  if (block) return block;
  if (restoreInProgress(m)) return RESTORING_NOTE;
  if (m.status?.phase !== 'Running' && m.status?.phase !== 'Paused') return 'Saving a checkpoint needs a Running or Paused Machine.';
  if (controlSocketMissing(m)) return 'This VM must be power-cycled before a checkpoint can be saved.';
  return '';
}

// CheckpointInstead saves a VM-state checkpoint where a disk snapshot is not
// possible, saying what it is not.
export default function CheckpointInstead({ machine, consoleEnabled }: { machine: Machine; consoleEnabled: boolean }) {
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [saved, setSaved] = useState('');
  const ns = machine.metadata.namespace || 'default';
  const name = machine.metadata.name;
  const why = checkpointUnavailable(machine, { consoleEnabled, admin: isAdmin(), viewer: isViewer() });
  if (why) return <p className="help">A VM-state checkpoint is not available either. {why}</p>;

  async function save() {
    const tag = `checkpoint-${new Date().toISOString().replace(/[:.]/g, '-')}`;
    setBusy(true);
    setError('');
    try {
      await apiJSON(`/api/v1/machines/${encodeURIComponent(ns)}/${encodeURIComponent(name)}/vm-snapshot`, 'POST', { tag });
      setSaved(tag);
      toast(`Checkpoint ${tag} saved`);
    } catch (e) {
      setError(apiErrorText(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="checkpointinstead">
      <button type="button" disabled={busy} onClick={save}>
        {busy ? 'Saving checkpoint…' : `Save a VM-state checkpoint of ${name} instead`}
      </button>
      <p className="help">It keeps memory and device state on the node to roll this Machine back to. It is not a disk snapshot or a backup, and the VM may pause while it is saved.</p>
      {saved && (
        <p className="help" role="status">
          Saved as {saved}. <a href={machineHash(`${ns}/${name}`, 'backup')}>See checkpoints</a>
        </p>
      )}
      {error && <p role="alert" className="msg error">{error}</p>}
    </div>
  );
}

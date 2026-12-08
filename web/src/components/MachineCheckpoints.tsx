// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api, apiJSON, isAdmin } from '../api';
import { friendlyError } from '../lib/errors';
import { Checkpoint, RESTORING_NOTE, checkpointBlock, validCheckpointTag } from '../lib/checkpoint';
import { formatBytes } from '../lib/phase';
import { useConfirm } from './Confirm';
import { Field } from './JsonTerminal';
import { Section } from './Tabs';
import { useToast } from './Toast';
import Time from './Time';

// VM-state checkpoints of one Machine (RAM, CPU and device state held by the
// hypervisor), through the dashboard's vm-snapshot(s) relay routes.
export default function MachineCheckpoints({ namespace, name, phase, consoleEnabled, hasRuntime, control = '', restoring: held = false }: { namespace: string; name: string; phase: string; consoleEnabled: boolean; hasRuntime: boolean; control?: string; restoring?: boolean }) {
  const base = `/api/v1/machines/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`;
  const block = checkpointBlock({ consoleEnabled, admin: isAdmin(), hasRuntime });
  const ask = useConfirm();
  const toast = useToast();
  const [items, setItems] = useState<Checkpoint[] | null>(null);
  const [tag, setTag] = useState('');
  const [busy, setBusy] = useState(false);
  // Set by the click, before the Machine itself says so.
  const [sent, setSent] = useState(false);
  const restoring = held || sent;
  const [err, setErr] = useState('');
  const [listErr, setListErr] = useState('');

  const refresh = () =>
    api<{ snapshots: Checkpoint[] }>(`${base}/vm-snapshots`)
      .then((r) => (setItems(r.snapshots ?? []), setListErr('')))
      .catch((e) => setListErr(friendlyError(e)));

  useEffect(() => {
    setItems(null);
    if (!block) refresh();
  }, [base, block]);
  // A restore started elsewhere has ended.
  useEffect(() => {
    if (!block && !held) refresh();
  }, [held]);

  async function act(done: string, fn: () => Promise<unknown>) {
    setBusy(true);
    setErr('');
    try {
      await fn();
      toast(done);
      await refresh();
    } catch (e) {
      setErr(friendlyError(e));
    } finally {
      setBusy(false);
    }
  }

  const canSave = phase === 'Running' || phase === 'Paused';
  const create = () => act(`Checkpoint ${tag} saved`, () => apiJSON(`${base}/vm-snapshot`, 'POST', { tag }).then(() => setTag('')));
  async function restore(t: string) {
    if (!(await ask({ title: `Restore checkpoint "${t}"?`, body: 'This stops and restarts the VM in place; changes since the checkpoint are lost.', confirmLabel: 'Restore' }))) return;
    setSent(true);
    await act(`Restored ${name} to ${t}`, () => apiJSON(`${base}/vm-restore-snapshot`, 'POST', { tag: t }));
    setSent(false);
  }
  async function remove(t: string) {
    if (!(await ask({ title: `Delete checkpoint "${t}"?`, body: 'The saved VM state is removed. It cannot be undone.', confirmLabel: 'Delete checkpoint' }))) return;
    await act(`Checkpoint ${t} deleted`, () => api(`${base}/vm-snapshots/${encodeURIComponent(t)}`, { method: 'DELETE' }));
  }

  return (
    <Section title="VM-state checkpoints" help="Save the running VM's memory and device state under a tag, and roll the same Machine back to it later. Needs no PersistentVolumeClaim; it is not an off-node backup.">
      {block ? (
        <p className="help">{block}</p>
      ) : (
        <>
          {restoring && <p className="help" role="status">{RESTORING_NOTE}</p>}
          {!restoring && <div className="opform">
            <Field label="Checkpoint tag">
              <input value={tag} onChange={(e) => setTag(e.target.value)} placeholder="before-upgrade" aria-invalid={!!tag && !validCheckpointTag(tag)} />
            </Field>
            <button disabled={busy || !!control || !canSave || !validCheckpointTag(tag)} onClick={create}>Save checkpoint</button>
          </div>}
          {!!tag && !validCheckpointTag(tag) && <p className="msg error">Use up to 128 letters, digits, '.', '_' or '-', not starting with '.'.</p>}
          {!restoring && control && <p className="help">{control}</p>}
          {!restoring && !canSave && <p className="help">Saving needs a Running or Paused Machine.</p>}
          {err && <p className="msg error" role="alert">{err}</p>}
          {listErr && <p className="msg error" role="alert">{listErr}</p>}
          {items === null && !listErr && <p className="help">Loading…</p>}
          {items?.length === 0 && <p className="help">No checkpoints yet.</p>}
          {!!items?.length && (
            <ul className="oplist">
              {items.map((c) => (
                <li key={c.tag}>
                  <code>{c.tag}</code>
                  {c.created_at && <Time ts={c.created_at} />}
                  <span className="usageHint">{formatBytes(c.size_bytes)}</span>
                  {!restoring && <button className="sm" disabled={busy || !!control} onClick={() => restore(c.tag)}>Restore</button>}
                  {!restoring && <button className="sm danger" disabled={busy || !!control} onClick={() => remove(c.tag)}>Delete</button>}
                </li>
              ))}
            </ul>
          )}
        </>
      )}
    </Section>
  );
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import ActionError from '../components/ActionError';
import { api, apiJSON } from '../api';
import { friendlyError } from '../lib/errors';
import NameSuggestions, { MACHINE_LIST } from '../components/NameSuggestions';
import { Machine, MachineSnapshot } from '../types';
import { useConfirm } from '../components/Confirm';
import { useToast } from '../components/Toast';
import { isDeleting, snapshotBlock } from '../lib/machineState';
import { unplacedReason } from '../lib/placement';
import { machineHash } from '../lib/machineRoute';
import { badgeClass } from '../lib/phase';
import { allNamespaces, currentNamespace } from '../lib/namespace';
import { useLoadError } from '../lib/loadErrors';
import { deleteSnapshotBody, snapshotNote } from '../lib/snapshotNote';

export default function Snapshots({ prefillMachine, onRestore }: { prefillMachine: string; onRestore: (snapshot: string) => void }) {
  const [items, setItems] = useState<MachineSnapshot[]>([]);
  const [machine, setMachine] = useState(prefillMachine);
  const [volumeClass, setVolumeClass] = useState('');
  const [msg, setMsg] = useState('');
  // Row actions report beside the table, not up at the create form.
  const [rowError, setRowError] = useState('');
  const [loaded, setLoaded] = useState(false);
  const load = useLoadError();
  const [busy, setBusy] = useState(false);
  const showNs = allNamespaces();
  const here = currentNamespace();
  const ask = useConfirm();
  const toast = useToast();
  const [machines, setMachines] = useState<Machine[]>([]);
  const target = machines.find((m) => m.metadata.name === machine && (m.metadata.namespace || here) === here);
  const blocked = target ? snapshotBlock(target) : '';

  useEffect(() => setMachine(prefillMachine), [prefillMachine]);

  const refresh = () => {
    // Only used to explain a refusal early; the server checks it again.
    api<Machine[]>('/api/v1/machines').then((r) => setMachines(r ?? [])).catch(() => undefined);
    return api<MachineSnapshot[]>('/api/v1/snapshots').then((r) => (setItems(r ?? []), setLoaded(true), load.ok())).catch((e) => (load.fail(e), setLoaded(true)));
  };

  useEffect(() => {
    refresh();
    const t = setInterval(refresh, 5000);
    return () => clearInterval(t);
  }, []);

  async function create(e: React.FormEvent) {
    e.preventDefault();
    if (!machine || blocked) return;
    setBusy(true);
    setMsg('');
    try {
      await apiJSON('/api/v1/snapshots', 'POST', { machine, class: volumeClass });
      setMachine('');
      setVolumeClass('');
      await refresh();
    } catch (err) {
      setMsg(friendlyError(err));
    } finally {
      setBusy(false);
    }
  }

  async function remove(s: MachineSnapshot) {
    const name = s.metadata.name;
    if (!(await ask({ title: `Delete snapshot "${name}"?`, body: deleteSnapshotBody(s), confirmLabel: 'Delete snapshot' }))) return;
    setRowError('');
    try {
      await api(`/api/v1/snapshots/${encodeURIComponent(s.metadata.namespace || here)}/${encodeURIComponent(name)}`, { method: 'DELETE' });
      toast(`Deleting snapshot ${name}…`);
      await refresh();
    } catch (err) {
      setRowError(friendlyError(err));
    }
  }

  return (
    <div className="grid">
      <NameSuggestions machines />
      <div className="card span4">
        <span className="eyebrow">CREATE SNAPSHOT</span>
        <h3>Snapshot a machine</h3>
        <form onSubmit={create}>
          <div className="formgrid">
            <label>
              Machine
              <input required list={MACHINE_LIST} aria-autocomplete="list" value={machine} onChange={(e) => setMachine(e.target.value)} />
            </label>
            <label>
              VolumeSnapshotClass
              <input value={volumeClass} onChange={(e) => setVolumeClass(e.target.value)} placeholder="cluster default if empty" />
            </label>
          </div>
          {blocked && (
            <p className="msg error" role="alert">
              {blocked}
              {target && !unplacedReason(target) && <> Use a VM-state checkpoint instead, under <a href={machineHash(`${here}/${machine}`, 'backup')}>the Machine</a>, Backups tab.</>}
            </p>
          )}
          <div className="formactions">
            <button className="primary" type="submit" disabled={busy || !!blocked}>
              {busy ? 'Creating...' : 'Create snapshot'}
            </button>
            {load.error && <span role="alert" className="msg error">{load.error}</span>}
            {msg && <span role="alert" className="msg error">{msg}</span>}
          </div>
        </form>
      </div>

      <div className="card span4">
        <span className="eyebrow">SNAPSHOTS</span>
        <ActionError error={rowError} />
        <table className="datatable">
          <thead>
            <tr>
              {showNs && <th>Namespace</th>}
              <th>Name</th>
              <th>Machine</th>
              <th>Phase</th>
              <th>Ready</th>
              <th><span className="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            {items.map((s) => {
              const note = snapshotNote(s);
              return (
              <tr key={`${s.metadata.namespace || ''}/${s.metadata.name}`}>
                {showNs && <td>{s.metadata.namespace}</td>}
                <td>{s.metadata.name}</td>
                <td>{s.spec.machineName}</td>
                <td>
                  <span className={badgeClass(isDeleting(s) ? 'Deleting' : s.status?.phase || 'Pending')}>{isDeleting(s) ? 'Deleting' : s.status?.phase || 'Pending'}</span>
                  {note && (
                    <div className="snapshot-note">
                      <div>{note.message}</div>
                      {note.hint && <div>{note.hint}</div>}
                    </div>
                  )}
                </td>
                <td>{s.status?.readyToUse ? <span className="badge badge-ok">Yes</span> : <span className="badge badge-idle">No</span>}</td>
                <td>
                  <span className="rowactions">
                    {s.status?.readyToUse && !isDeleting(s) && (!s.metadata.namespace || s.metadata.namespace === here) && <button onClick={() => onRestore(s.metadata.name)}>Restore</button>}
                    <button className="danger" disabled={isDeleting(s)} onClick={() => remove(s)}>Delete</button>
                  </span>
                </td>
              </tr>
              );
            })}
            {items.length === 0 && (
              <tr>
                <td colSpan={showNs ? 6 : 5} className="msg">
                  {!loaded ? 'Loading…' : load.error ? 'Could not load this list.' : 'No snapshots yet.'}
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
}

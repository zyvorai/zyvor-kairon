// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import ActionError from '../components/ActionError';
import CommandHint from '../components/CommandHint';
import WhyStuck from '../components/WhyStuck';
import { cliFor } from '../lib/commands';
import { api, apiJSON, getConfig, isViewer } from '../api';
import CheckpointInstead from '../components/CheckpointInstead';
import SetupSteps from '../components/SetupSteps';
import EmptyHint from '../components/EmptyHint';
import { CSI_SNAPSHOT_SETUP } from '../lib/setup';
import { friendlyError } from '../lib/errors';
import { Machine, MachineSnapshot } from '../types';
import { useConfirm } from '../components/Confirm';
import BlastRadius from '../components/BlastRadius';
import { snapshotBlastURL } from '../lib/blastRadius';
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
  const local = machines.filter((m) => (m.metadata.namespace || here) === here && !isDeleting(m));
  const noneEligible = local.length > 0 && local.every((m) => !!snapshotBlock(m));
  const [consoleEnabled, setConsoleEnabled] = useState(false);
  useEffect(() => {
    getConfig().then((c) => setConsoleEnabled(c.consoleEnabled)).catch(() => undefined);
  }, []);
  const machineOf = (s: MachineSnapshot) => machines.find((m) => m.metadata.name === s.spec.machineName && (m.metadata.namespace || here) === (s.metadata.namespace || here));

  // Retry asks for a new snapshot; the failed record stays until deleted.
  async function retry(s: MachineSnapshot) {
    setRowError('');
    if ((s.metadata.namespace || here) !== here) {
      setRowError(`Switch to namespace ${s.metadata.namespace} to retry this snapshot.`);
      return;
    }
    try {
      await apiJSON('/api/v1/snapshots', 'POST', { machine: s.spec.machineName, class: s.spec.volumeSnapshotClassName ?? '', requireQuiesce: s.spec.requireQuiesce });
      toast(`New snapshot of ${s.spec.machineName} requested`);
      await refresh();
    } catch (err) {
      setRowError(friendlyError(err));
    }
  }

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
    if (!(await ask({ title: `Delete snapshot "${name}"?`, body: (
      <>
        <p>{deleteSnapshotBody(s)}</p>
        <BlastRadius url={snapshotBlastURL(s.metadata.namespace || here, name)} />
      </>
    ), confirmLabel: 'Delete snapshot' }))) return;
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
      {!isViewer() && (
        <div className="card span4">
          <span className="eyebrow">CREATE SNAPSHOT</span>
          <h3>Snapshot a machine</h3>
          <form onSubmit={create}>
            <div className="formgrid">
              <label>
                Machine
                <select required value={machine} onChange={(e) => setMachine(e.target.value)}>
                  <option value="">{local.length ? 'Choose a machine' : `No machines in ${here}`}</option>
                  {machine && !target && <option value={machine}>{machine}</option>}
                  {local.map((m) => (
                    <option key={m.metadata.name} value={m.metadata.name}>
                      {m.metadata.name}
                      {snapshotBlock(m) ? ' (cannot be disk-snapshotted)' : ''}
                    </option>
                  ))}
                </select>
              </label>
              <label>
                VolumeSnapshotClass
                <input value={volumeClass} onChange={(e) => setVolumeClass(e.target.value)} placeholder="cluster default if empty" />
              </label>
            </div>
            {blocked && (
              <p className="msg error" role="alert">
                {blocked}
              </p>
            )}
            {noneEligible && !target && <p className="help" role="status">No Machine in {here} can be disk-snapshotted: none is placed on a node with PersistentVolumeClaim volumes. Choose one to save a VM-state checkpoint instead.</p>}
            {target && blocked && !unplacedReason(target) && <CheckpointInstead key={machine} machine={target} consoleEnabled={consoleEnabled} />}
            {(noneEligible || blocked) && <SetupSteps setup={CSI_SNAPSHOT_SETUP} />}
            <div className="formactions">
              <button className="primary" type="submit" disabled={busy || !machine || !!blocked || isViewer()}>
                {busy ? 'Creating...' : 'Create snapshot'}
              </button>
              {load.error && <span role="alert" className="msg error">{load.error}</span>}
              {msg && <span role="alert" className="msg error">{msg}</span>}
            </div>
            <CommandHint label="create this snapshot" cli={cliFor({ method: 'POST', path: '/api/v1/snapshots', ns: here, body: { machine, class: volumeClass } })} />
          </form>
        </div>
      )}

      <div className="card span4">
        <span className="eyebrow">SNAPSHOTS</span>
        <ActionError error={rowError} />
        {items.length === 0 ? (
          <div className="table-empty">
            {!loaded ? <span role="status">Loading…</span> : load.error ? 'Could not load this list.' : <EmptyHint what="snapshots" namespaced={!showNs} hint="Choose a machine in the form above." />}
          </div>
        ) : (
          <table className="datatable">
            <thead>
              <tr>
                {showNs && <th>Namespace</th>}
                <th>Name</th>
                <th>Machine</th>
                <th>Phase</th>
                <th>Ready</th>
                <th title="quiesced: the guest agent confirmed a filesystem freeze. crash-consistent: no freeze, like the disk after a power cut.">Consistency</th>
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
                    {(s.status?.phase === 'Failed' || isDeleting(s)) && (
                      <WhyStuck kind="snapshot" namespace={s.metadata.namespace || here} name={s.metadata.name} version={`${s.status?.phase} ${s.status?.message}`} />
                    )}
                    {s.status?.phase === 'Failed' && !isDeleting(s) && (() => {
                      const m = machineOf(s);
                      if (!m) return <p className="help">Machine {s.spec.machineName} is not in this view; this record can only be deleted.</p>;
                      return snapshotBlock(m) ? <CheckpointInstead machine={m} consoleEnabled={consoleEnabled} /> : null;
                    })()}
                  </td>
                  <td>{s.status?.readyToUse ? <span className="badge badge-ok">Yes</span> : <span className="badge badge-idle">No</span>}</td>
                  <td>{s.status?.consistency || <span title="Not recorded">-</span>}</td>
                  <td>
                    <span className="rowactions">
                      {s.status?.readyToUse && !isViewer() && !isDeleting(s) && (!s.metadata.namespace || s.metadata.namespace === here) && <button onClick={() => onRestore(s.metadata.name)}>Restore</button>}
                      {s.status?.phase === 'Failed' && !isDeleting(s) && !isViewer() && machineOf(s) && !snapshotBlock(machineOf(s)!) && <button onClick={() => retry(s)}>Retry</button>}
                      {!isViewer() && <button className="danger" disabled={isDeleting(s)} onClick={() => remove(s)}>Delete</button>}
                    </span>
                    <CommandHint label={`delete snapshot ${s.metadata.name}`} cli={cliFor({ method: 'DELETE', path: `/api/v1/snapshots/${encodeURIComponent(s.metadata.namespace || here)}/${encodeURIComponent(s.metadata.name)}` })} />
                  </td>
                </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
    </div>
  );
}

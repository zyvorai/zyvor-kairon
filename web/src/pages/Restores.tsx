// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useConfirm } from '../components/Confirm';
import ActionError from '../components/ActionError';
import { useEffect, useState } from 'react';
import { api, apiJSON, isViewer } from '../api';
import { friendlyError } from '../lib/errors';
import { MachineSnapshot, MachineSnapshotRestore } from '../types';
import Picker from '../components/Picker';
import { snapshotChoice } from '../lib/pick';
import { isDeleting } from '../lib/machineState';
import { useToast } from '../components/Toast';
import ResourceTable from '../components/ResourceTable';
import { badgeClass } from '../lib/phase';
import { currentNamespace } from '../lib/namespace';
import EmptyHint from '../components/EmptyHint';
import { useLoadError } from '../lib/loadErrors';

// Restores is the dashboard counterpart of Snapshots.tsx: create form plus
// a live table, following that page's shape (not ResourceTable's read-only
// five) since this one also creates. Unlike Snapshots, this page can also
// delete -- internal/kube.Client has always had DeleteMachineSnapshotRestore
// (kaironctl delete restore already used it), so there's no new mutation
// being introduced here, just the dashboard catching up. See
// internal/uiapi/restores.go for the backend side of both.
export default function Restores({ prefillSnapshot }: { prefillSnapshot: string }) {
  const ask = useConfirm();
  const toast = useToast();
  // null until the first answer, so the picker does not claim there are none.
  const [snapshots, setSnapshots] = useState<MachineSnapshot[] | null>(null);
  const phaseOf = (r: MachineSnapshotRestore) => (isDeleting(r) ? 'Deleting' : r.status?.phase || 'Pending');
  const [items, setItems] = useState<MachineSnapshotRestore[]>([]);
  const [snapshotName, setSnapshotName] = useState(prefillSnapshot);
  const [volumeName, setVolumeName] = useState('');
  const [targetClaimName, setTargetClaimName] = useState('');
  const [storageClassName, setStorageClassName] = useState('');
  const [storageSize, setStorageSize] = useState('');
  const [machineName, setMachineName] = useState('');
  const [startMachine, setStartMachine] = useState(false);
  const [msg, setMsg] = useState('');
  // Row actions report beside the table, not up at the create form.
  const [rowError, setRowError] = useState('');
  const [loaded, setLoaded] = useState(false);
  const load = useLoadError();
  const [busy, setBusy] = useState(false);

  useEffect(() => setSnapshotName(prefillSnapshot), [prefillSnapshot]);

  const refresh = () => {
    // Explicit namespace: the restore is created there even in the all-namespaces view.
    api<MachineSnapshot[]>(`/api/v1/snapshots?namespace=${encodeURIComponent(currentNamespace())}`).then((r) => setSnapshots(r ?? [])).catch(() => undefined);
    return api<MachineSnapshotRestore[]>('/api/v1/restores').then((r) => (setItems(r ?? []), setLoaded(true), load.ok())).catch((e) => (load.fail(e), setLoaded(true)));
  };

  useEffect(() => {
    refresh();
    const t = setInterval(refresh, 5000);
    return () => clearInterval(t);
  }, []);

  async function create(e: React.FormEvent) {
    e.preventDefault();
    if (!snapshotName || !targetClaimName) return;
    setBusy(true);
    setMsg('');
    try {
      await apiJSON('/api/v1/restores', 'POST', {
        snapshotName,
        volumeName,
        targetClaimName,
        storageClassName,
        storageSize,
        machine: machineName ? { name: machineName, powerState: startMachine ? 'Running' : 'Stopped' } : undefined,
      });
      setSnapshotName('');
      setVolumeName('');
      setTargetClaimName('');
      setStorageClassName('');
      setStorageSize('');
      setMachineName('');
      setStartMachine(false);
      await refresh();
    } catch (err) {
      setMsg(friendlyError(err));
    } finally {
      setBusy(false);
    }
  }

  // Fill the form from a failed restore, so the cause can be corrected before
  // trying again: the same target claim may already exist.
  const tryAgain = (r: MachineSnapshotRestore) => {
    setSnapshotName(r.spec.snapshotName);
    setVolumeName(r.spec.volumeName ?? '');
    setTargetClaimName(r.spec.targetClaimName);
    setStorageClassName(r.spec.storageClassName ?? '');
    setStorageSize(r.spec.storageSize ?? '');
    setMachineName(r.spec.machine?.name ?? '');
    setStartMachine(r.spec.machine?.powerState === 'Running');
    setMsg('Form filled from the failed restore. Correct what its message names, then press Create restore.');
    window.scrollTo({ top: 0 });
  };

  const remove = async (name: string) => {
    if (!(await ask({ title: `Delete restore "${name}"?`, body: 'The PersistentVolumeClaim it already restored is left in place, not deleted.', confirmLabel: 'Delete restore' }))) return;
    setRowError('');
    try {
      await api(`/api/v1/restores/${currentNamespace()}/${encodeURIComponent(name)}`, { method: 'DELETE' });
      toast(`Deleting restore ${name}…`);
      refresh();
    } catch (e) {
      setRowError(friendlyError(e));
    }
  };

  return (
    <div className="grid">
      {!isViewer() && (
        <div className="card span4">
          <span className="eyebrow">CREATE RESTORE</span>
          <h3>Restore a snapshot into a new volume</h3>
          <form onSubmit={create}>
            <div className="formgrid">
              <Picker label="Snapshot" noun="snapshot" required value={snapshotName} onChange={setSnapshotName} choices={snapshots && snapshots.map(snapshotChoice)} placeholder="Search snapshots" />
              <label>
                Volume name
                <input value={volumeName} onChange={(e) => setVolumeName(e.target.value)} placeholder="required only if the snapshot covers more than one" />
              </label>
              <label>
                Target claim name
                <input required value={targetClaimName} onChange={(e) => setTargetClaimName(e.target.value)} />
              </label>
              <label>
                Storage class
                <input value={storageClassName} onChange={(e) => setStorageClassName(e.target.value)} placeholder="cluster default if empty" />
              </label>
              <label>
                Storage size
                <input value={storageSize} onChange={(e) => setStorageSize(e.target.value)} placeholder="snapshot's own restoreSize if empty" />
              </label>
              <label>
                New machine name
                <input value={machineName} onChange={(e) => setMachineName(e.target.value)} placeholder="optional: also create a Machine booting from the claim" />
              </label>
              <label>
                <input type="checkbox" checked={startMachine} disabled={!machineName} onChange={(e) => setStartMachine(e.target.checked)} /> Start the
                machine
              </label>
            </div>
            <div className="formactions">
              <button className="primary" type="submit" disabled={busy}>
                {busy ? 'Creating...' : 'Create restore'}
              </button>
              {load.error && <span role="alert" className="msg error">{load.error}</span>}
              {msg && <span role="alert" className="msg error">{msg}</span>}
            </div>
          </form>
        </div>
      )}

      <div className="card span4">
        <span className="eyebrow">RESTORES</span>
        <ActionError error={rowError} />
        <ResourceTable
          loading={!loaded}
          failed={!!load.error}
          items={items}
          keyFn={(r) => r.metadata.name}
          emptyText={<EmptyHint what="restores" hint={isViewer() ? undefined : 'Restore a snapshot from the Snapshots page, or use the form above.'} />}
          columns={[
            { header: 'Name', render: (r) => r.metadata.name },
            { header: 'Snapshot', render: (r) => r.spec.snapshotName },
            { header: 'Target claim', render: (r) => r.spec.targetClaimName },
            {
              header: 'Phase',
              render: (r) => <span className={badgeClass(phaseOf(r))}>{phaseOf(r)}</span>,
            },
            { header: 'Restored claim', render: (r) => r.status?.restoredClaimName || '-' },
            { header: 'Machine', render: (r) => r.status?.restoredMachineName || r.spec.machine?.name || '-' },
            { header: 'Message', render: (r) => r.status?.message || '-' },
            {
              header: '',
              render: (r) => (
                <span className="rowactions">
                  {r.status?.phase === 'Failed' && !isViewer() && <button onClick={() => tryAgain(r)}>Try again…</button>}
                  {!isViewer() && <button className="danger" disabled={isDeleting(r)} onClick={() => remove(r.metadata.name)}>
                    Delete
                  </button>}
                </span>
              ),
            },
          ]}
        />
      </div>
    </div>
  );
}

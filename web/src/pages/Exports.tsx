// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useConfirm } from '../components/Confirm';
import BlastRadius from '../components/BlastRadius';
import { machineBlastURL } from '../lib/blastRadius';
import ActionError from '../components/ActionError';
import Time from '../components/Time';
import { useEffect, useState } from 'react';
import { api, apiJSON, isViewer } from '../api';
import { useToast } from '../components/Toast';
import { friendlyError } from '../lib/errors';
import { Machine, MachineExport } from '../types';
import Picker from '../components/Picker';
import { exportChoice } from '../lib/pick';
import { isDeleting } from '../lib/machineState';
import ResourceTable from '../components/ResourceTable';
import { badgeClass } from '../lib/phase';
import { currentNamespace } from '../lib/namespace';
import EmptyHint from '../components/EmptyHint';
import { useLoadError } from '../lib/loadErrors';

function formatBytes(n?: number): string {
  if (!n) return '-';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}

export default function Exports() {
  const ask = useConfirm();
  const [items, setItems] = useState<MachineExport[]>([]);
  const [machineName, setMachineName] = useState('');
  const [format, setFormat] = useState('');
  const [ttl, setTtl] = useState('');
  const [msg, setMsg] = useState('');
  // Row actions report beside the table, not up at the create form.
  const [rowError, setRowError] = useState('');
  const [loaded, setLoaded] = useState(false);
  const load = useLoadError();
  const [busy, setBusy] = useState(false);

  const toast = useToast();
  // null until the first answer, so the picker does not claim there are none.
  const [known, setMachines] = useState<Machine[] | null>(null);
  const machines = known ?? [];
  const choices = known && known.filter((m) => (m.metadata.namespace || currentNamespace()) === currentNamespace()).map(exportChoice);
  const phaseOf = (e: MachineExport) => (isDeleting(e) ? 'Deleting' : e.status?.phase || 'Pending');
  const running = (name: string) => machines.some((m) => m.metadata.name === name && (m.metadata.namespace || currentNamespace()) === currentNamespace() && (m.status?.phase === 'Running' || m.status?.phase === 'Paused'));
  const waiting = (e: MachineExport) => !!e.status?.message?.includes('to be Stopped or Halted') && running(e.spec.machineName);

  const again = async (e: MachineExport) => {
    setRowError('');
    try {
      await apiJSON('/api/v1/exports', 'POST', { machineName: e.spec.machineName, format: e.spec.format ?? '', ttl: e.spec.ttl ?? '' });
      toast(`New export of ${e.spec.machineName} requested`);
      refresh();
    } catch (err) {
      setRowError(friendlyError(err));
    }
  };

  const halt = async (name: string) => {
    if (!(await ask({ title: `Halt machine "${name}"?`, body: (
      <>
        <p>The guest is powered off without a clean shutdown and stays off until you press Resume. The waiting export then starts.</p>
        <BlastRadius url={machineBlastURL(currentNamespace(), name, 'halt')} />
      </>
    ), confirmLabel: 'Halt' }))) return;
    setRowError('');
    try {
      await api(`/api/v1/machines/${currentNamespace()}/${encodeURIComponent(name)}/halt`, { method: 'POST' });
      toast(`Halting ${name}`);
      refresh();
    } catch (err) {
      setRowError(friendlyError(err));
    }
  };

  const refresh = () =>
    (api<Machine[]>('/api/v1/machines').then((r) => setMachines(r ?? [])).catch(() => undefined),
    api<MachineExport[]>('/api/v1/exports').then((r) => (setItems(r ?? []), setLoaded(true), load.ok())).catch((e) => (load.fail(e), setLoaded(true))));

  useEffect(() => {
    refresh();
    const t = setInterval(refresh, 5000);
    return () => clearInterval(t);
  }, []);

  async function create(e: React.FormEvent) {
    e.preventDefault();
    if (!machineName) return;
    setBusy(true);
    setMsg('');
    try {
      await apiJSON('/api/v1/exports', 'POST', { machineName, format, ttl });
      setMachineName('');
      setFormat('');
      setTtl('');
      await refresh();
    } catch (err) {
      setMsg(friendlyError(err));
    } finally {
      setBusy(false);
    }
  }

  const download = async (name: string) => {
    setRowError('');
    try {
      const r = await apiJSON<{ url: string }>(`/api/v1/exports/${currentNamespace()}/${encodeURIComponent(name)}/link`, 'POST', {});
      window.location.assign(r.url);
    } catch (e) {
      setRowError(friendlyError(e));
    }
  };

  const remove = async (name: string) => {
    if (!(await ask({ title: `Delete export "${name}"?`, body: 'The node stops serving the disk; any download in progress fails.', confirmLabel: 'Delete export' }))) return;
    setRowError('');
    try {
      await api(`/api/v1/exports/${currentNamespace()}/${encodeURIComponent(name)}`, { method: 'DELETE' });
      toast(`Deleting export ${name}…`);
      refresh();
    } catch (e) {
      setRowError(friendlyError(e));
    }
  };

  return (
    <div className="grid">
      {!isViewer() && (
        <div className="card span4">
          <span className="eyebrow">CREATE EXPORT</span>
          <h3>Download a machine's boot disk</h3>
          <p className="muted">An export starts once the machine is Halted, or Stopped with a PersistentVolume boot disk.</p>
          <form onSubmit={create}>
            <div className="formgrid">
              <Picker label="Machine" noun="machine" required value={machineName} onChange={setMachineName} choices={choices} placeholder="Search machines" />
              <label>
                Format
                <select value={format} onChange={(e) => setFormat(e.target.value)}>
                  <option value="">disk's own format</option>
                  <option value="qcow2">qcow2</option>
                  <option value="raw">raw</option>
                </select>
              </label>
              <label>
                TTL
                <input value={ttl} onChange={(e) => setTtl(e.target.value)} placeholder="2h if empty, at most 168h" />
              </label>
            </div>
            <div className="formactions">
              <button className="primary" type="submit" disabled={busy}>
                {busy ? 'Creating...' : 'Create export'}
              </button>
              {load.error && <span role="alert" className="msg error">{load.error}</span>}
              {msg && <span role="alert" className="msg error">{msg}</span>}
            </div>
          </form>
        </div>
      )}

      <div className="card span4">
        <span className="eyebrow">EXPORTS</span>
        <ActionError error={rowError} />
        <ResourceTable
          loading={!loaded}
          failed={!!load.error}
          items={items}
          keyFn={(e) => e.metadata.name}
          emptyText={<EmptyHint what="exports" hint={isViewer() ? undefined : 'Choose a machine in the form above. The finished export appears here with a Download button.'} />}
          columns={[
            { header: 'Name', render: (e) => e.metadata.name },
            { header: 'Machine', render: (e) => e.spec.machineName },
            { header: 'Format', render: (e) => e.status?.format || e.spec.format || '-' },
            {
              header: 'Phase',
              render: (e) => (
                <>
                  <span className={badgeClass(phaseOf(e))}>{phaseOf(e)}</span>
                  {(phaseOf(e) === 'Pending' || phaseOf(e) === 'Preparing') && e.metadata.creationTimestamp && (
                    <div className="snapshot-note">
                      requested <Time ts={e.metadata.creationTimestamp} />, updates by itself
                    </div>
                  )}
                </>
              ),
            },
            { header: 'Size', render: (e) => formatBytes(e.status?.sizeBytes) },
            { header: 'Expires', render: (e) => <Time ts={e.status?.expiresAt} /> },
            { header: 'Message', render: (e) => e.status?.message || '-' },
            {
              header: '',
              render: (e) => (
                <span className="rowactions">
                  {!isViewer() && <button disabled={e.status?.phase !== 'Ready'} onClick={() => download(e.metadata.name)}>
                    Download
                  </button>}
                  {(e.status?.phase === 'Failed' || e.status?.phase === 'Expired') && !isViewer() && <button onClick={() => again(e)}>Export again</button>}
                  {waiting(e) && !isViewer() && <button onClick={() => halt(e.spec.machineName)}>Halt {e.spec.machineName}</button>}
                  {!isViewer() && <button className="danger" disabled={isDeleting(e)} onClick={() => remove(e.metadata.name)}>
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

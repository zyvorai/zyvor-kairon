// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useConfirm } from '../components/Confirm';
import ActionError from '../components/ActionError';
import Time from '../components/Time';
import { useEffect, useState } from 'react';
import { api, apiJSON, isViewer } from '../api';
import { useToast } from '../components/Toast';
import { friendlyError } from '../lib/errors';
import { Machine, MachineExport } from '../types';
import NameSuggestions, { MACHINE_LIST } from '../components/NameSuggestions';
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
  const [machines, setMachines] = useState<Machine[]>([]);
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
    if (!(await ask({ title: `Halt machine "${name}"?`, body: 'The guest is powered off without a clean shutdown and stays off until you press Resume. The waiting export then starts.', confirmLabel: 'Halt' }))) return;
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
      refresh();
    } catch (e) {
      setRowError(friendlyError(e));
    }
  };

  return (
    <div className="grid">
      <NameSuggestions machines />
      <div className="card span4">
        <span className="eyebrow">CREATE EXPORT</span>
        <h3>Download a machine's boot disk</h3>
        <p className="muted">The machine must be Stopped or Halted. A Stopped machine needs a PersistentVolume boot disk.</p>
        <form onSubmit={create}>
          <div className="formgrid">
            <label>
              Machine
              <input required list={MACHINE_LIST} aria-autocomplete="list" value={machineName} onChange={(e) => setMachineName(e.target.value)} placeholder="a Stopped or Halted machine" />
            </label>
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

      <div className="card span4">
        <span className="eyebrow">EXPORTS</span>
        <ActionError error={rowError} />
        <ResourceTable
          loading={!loaded}
          failed={!!load.error}
          items={items}
          keyFn={(e) => e.metadata.name}
          emptyText={<EmptyHint what="exports" hint="Create one above." />}
          columns={[
            { header: 'Name', render: (e) => e.metadata.name },
            { header: 'Machine', render: (e) => e.spec.machineName },
            { header: 'Format', render: (e) => e.status?.format || e.spec.format || '-' },
            {
              header: 'Phase',
              render: (e) => <span className={badgeClass(e.status?.phase || '')}>{e.status?.phase || 'Pending'}</span>,
            },
            { header: 'Size', render: (e) => formatBytes(e.status?.sizeBytes) },
            { header: 'Expires', render: (e) => <Time ts={e.status?.expiresAt} /> },
            { header: 'Message', render: (e) => e.status?.message || '-' },
            {
              header: '',
              render: (e) => (
                <span className="rowactions">
                  <button disabled={e.status?.phase !== 'Ready'} onClick={() => download(e.metadata.name)}>
                    Download
                  </button>
                  {(e.status?.phase === 'Failed' || e.status?.phase === 'Expired') && !isViewer() && <button onClick={() => again(e)}>Export again</button>}
                  {waiting(e) && !isViewer() && <button onClick={() => halt(e.spec.machineName)}>Halt {e.spec.machineName}</button>}
                  <button className="danger" disabled={isViewer()} onClick={() => remove(e.metadata.name)}>
                    Delete
                  </button>
                </span>
              ),
            },
          ]}
        />
      </div>
    </div>
  );
}

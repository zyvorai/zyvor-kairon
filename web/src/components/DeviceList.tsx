// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useState } from 'react';
import { apiErrorText, apiJSON, isViewer } from '../api';
import { DeviceRow, DeviceState } from '../lib/hotplug';
import { useConfirm } from './Confirm';
import { useToast } from './Toast';

const BADGE: Record<DeviceState, string> = {
  attached: 'badge-ok',
  attaching: 'badge-progress',
  detaching: 'badge-progress',
  failed: 'badge-error',
  'detach failed': 'badge-error',
  'not running': 'badge-idle',
};

const KINDS = {
  disks: { noun: 'disk', verb: 'Detach', action: 'detach', warning: 'The guest loses the device, so unmount it there first. The PersistentVolumeClaim and its data are kept.' },
  nics: { noun: 'interface', verb: 'Remove', action: 'remove', warning: 'Connections using this interface drop.' },
};

// The disks or NICs asked for on a Machine, each with its state.
export default function DeviceList({ kind, namespace, name, rows, onChanged, control = '' }: { kind: 'disks' | 'nics'; namespace: string; name: string; rows: DeviceRow[]; onChanged?: () => void; control?: string }) {
  const ask = useConfirm();
  const toast = useToast();
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const { noun, verb, action, warning } = KINDS[kind];

  async function detach(device: string) {
    if (!(await ask({ title: `${verb} ${noun} "${device}"?`, body: warning, confirmLabel: verb }))) return;
    setBusy(device);
    setErr('');
    try {
      await apiJSON(`/api/v1/machines/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/${kind}`, 'POST', { action, name: device });
      toast(`${verb} requested for ${noun} ${device}`);
      onChanged?.();
    } catch (e) {
      setErr(apiErrorText(e));
    } finally {
      setBusy('');
    }
  }

  if (rows.length === 0) return null;
  return (
    <>
      <ul className="devlist" aria-label={kind === 'disks' ? 'Hot-attached disks' : 'Hot-added interfaces'}>
        {rows.map((r) => (
          <li key={r.name}>
            <div>
              <b>{r.name}</b> <span className={`badge ${BADGE[r.state]}`}>{r.state}</span>
              {r.detail && <p className="help">{r.detail}</p>}
              {r.reason && <p className={r.state.includes('failed') ? 'msg error' : 'help'}>{r.reason}</p>}
              {r.state.includes('failed') && <p className="help">kairon-node keeps retrying.</p>}
            </div>
            {r.requested && !isViewer() && (
              <button className="sm" disabled={!!busy || !!control} title={control || undefined} aria-label={`${verb} ${noun} ${r.name}`} onClick={() => detach(r.name)}>
                {verb}
              </button>
            )}
          </li>
        ))}
      </ul>
      {err && <p className="msg error" role="alert">{err}</p>}
    </>
  );
}

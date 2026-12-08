// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api, apiErrorText, apiJSON, isAdmin } from '../api';
import { freezeState } from '../lib/guestFreeze';
import { qgaBlock } from '../lib/guestAgent';
import type { Machine } from '../types';
import ActionError from './ActionError';
import { Section } from './Tabs';

// Freeze and thaw the guest's filesystems through the guest agent. Freeze is
// offered only once the agent has answered.
export default function GuestFreeze({ machine, onChanged }: { machine: Machine; onChanged?: () => void }) {
  const admin = isAdmin();
  const base = `/api/v1/machines/${encodeURIComponent(machine.metadata.namespace || 'default')}/${encodeURIComponent(machine.metadata.name)}`;
  const block = qgaBlock(machine);
  // undefined: not asked yet; '' : the agent answered.
  const [agent, setAgent] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  const probe = () => {
    setAgent(undefined);
    api(`${base}/qga/fsfreeze-status`)
      .then(() => setAgent(''))
      .catch((e) => setAgent(apiErrorText(e)));
  };
  useEffect(() => {
    if (admin && !block) probe();
  }, [base, block, admin]);

  if (!admin) return <p className="help">Freezing guest filesystems needs an administrator account.</p>;

  const { state, note } = freezeState(machine, Date.now());
  const unavailable = block || (agent ? `The guest agent is not answering: ${agent}` : '');

  async function send(route: 'fsfreeze' | 'fsthaw') {
    setBusy(true);
    setError('');
    try {
      await apiJSON(`${base}/${route}`, 'POST', {});
      onChanged?.();
    } catch (e) {
      setError(apiErrorText(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Section title="Freeze the guest filesystem" help="Asks the guest agent to flush and stop writes to the guest's filesystems while you copy its disks with a tool outside Kairon. The VM keeps running. The node thaws it by itself after 5 minutes. Backups and snapshots do their own freeze.">
      <div className="rowactions opgrid">
        <button disabled={busy || !!unavailable || agent !== '' || state !== 'thawed'} onClick={() => send('fsfreeze')}>Freeze</button>
        <button disabled={busy || state === 'thawed' || state === 'snapshot'} onClick={() => send('fsthaw')}>Thaw</button>
        {!block && <button disabled={busy} onClick={probe}>Check guest agent</button>}
      </div>
      {note && <p className="help" role="status">{note}</p>}
      {unavailable && <p className="help">Freeze is unavailable. {unavailable}</p>}
      {!unavailable && agent === undefined && <p className="help">Checking the guest agent…</p>}
      <ActionError error={error} />
    </Section>
  );
}

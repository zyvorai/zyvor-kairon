// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useState } from 'react';
import { api, apiErrorText, isAdmin, isViewer } from '../api';
import { canPowerCycle } from '../lib/problems';
import { markRestartSent, restartNote, restartState } from '../lib/restartPending';
import type { Machine } from '../types';
import ActionError from './ActionError';
import BlastRadius from './BlastRadius';
import { useConfirm } from './Confirm';
import { machineBlastURL } from '../lib/blastRadius';
import { fixConfirm } from './MachineProblems';
import { useToast } from './Toast';

// softRebootBlock mirrors the gates of internal/uiapi/exec.go.
export function softRebootBlock(m: Machine, o: { consoleEnabled: boolean; admin: boolean }): string {
  if (!o.consoleEnabled) return 'Soft reboot needs the console relay.';
  if (!o.admin) return 'Soft reboot needs an administrator account.';
  if (m.status?.phase !== 'Running') return 'Soft reboot needs a Running Machine.';
  if (!m.spec.guestAgent?.enabled) return 'Soft reboot needs spec.guestAgent.enabled and qemu-guest-agent in the guest.';
  return '';
}

// PowerCycle is the dashboard form of kaironctl restart and soft-reboot.
export default function PowerCycle({ machine, consoleEnabled, onChanged }: { machine: Machine; consoleEnabled: boolean; onChanged: () => void }) {
  const ask = useConfirm();
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  if (isViewer()) return null;
  const name = machine.metadata.name;
  const soft = softRebootBlock(machine, { consoleEnabled, admin: isAdmin() });
  const restart = restartState(machine);
  const pending = restart === 'pending';

  async function run(route: 'restart' | 'soft-reboot') {
    const question =
      route === 'restart'
        ? fixConfirm('power-cycle', name)!
        : { title: `Reboot "${name}" from inside the guest?`, body: 'The guest operating system is asked to reboot. It is unavailable while it does.', confirmLabel: 'Reboot' };
    const ns = machine.metadata.namespace || 'default';
    const body = route === 'restart' ? (
      <>
        <p>{question.body}</p>
        <BlastRadius url={machineBlastURL(ns, name, 'restart')} />
      </>
    ) : question.body;
    if (!(await ask({ ...question, body }))) return;
    setBusy(true);
    setError('');
    try {
      await api(`/api/v1/machines/${encodeURIComponent(machine.metadata.namespace || 'default')}/${encodeURIComponent(name)}/${route}`, { method: 'POST' });
      if (route === 'restart') markRestartSent(machine);
      toast(`Reboot of ${name} requested`);
      onChanged();
    } catch (e) {
      setError(apiErrorText(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <div className="rowactions left">
        <button disabled={busy || pending || !canPowerCycle(machine)} onClick={() => run('restart')}>{pending ? 'Power-cycle requested…' : 'Power-cycle'}</button>
        <button disabled={busy || pending || !!soft} onClick={() => run('soft-reboot')}>Soft reboot</button>
      </div>
      {restart && <p className="help" role="status">{restartNote(restart)}</p>}
      <p className="help">
        Power-cycle cuts power and starts again{canPowerCycle(machine) ? '' : ' (needs a Running Machine)'}. Soft reboot asks the guest to reboot cleanly. {soft}
      </p>
      <ActionError error={error} />
    </>
  );
}

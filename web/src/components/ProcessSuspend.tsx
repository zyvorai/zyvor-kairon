// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// The host-level suspend of a VM's whole process (cgroup freezer), a last
// resort for a hung VM. The Machine keeps reporting its old phase while it is
// suspended, so the node is asked directly. This is not a filesystem freeze.

import { useEffect, useState } from 'react';
import { api, apiErrorText, isAdmin } from '../api';
import type { Machine } from '../types';
import ActionError from './ActionError';
import { useConfirm } from './Confirm';
import { Section } from './Tabs';

const CHANGED = 'kairon:process-suspend';
const POLL_MS = 10_000;

const baseOf = (m: Machine) => `/api/v1/machines/${encodeURIComponent(m.metadata.namespace || 'default')}/${encodeURIComponent(m.metadata.name)}`;

const hasProcess = (m: Machine) => !!m.status?.runtimeID && !['Stopped', 'Halted', 'Hibernated'].includes(m.status?.phase ?? '');

export const suspendQuestion = (name: string) => ({
  title: `Suspend the whole VM process of "${name}"?`,
  body: 'The VM stops responding completely: no network, console, guest agent or hypervisor control, although Kairon may still show it as Running. Nothing resumes it by itself; you must press Thaw. It does not make a backup or snapshot consistent.',
  confirmLabel: 'Suspend VM process',
  danger: true,
});

function useThaw(m: Machine) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  async function send(route: 'freeze' | 'thaw') {
    setBusy(true);
    setError('');
    try {
      await api(`${baseOf(m)}/${route}`, { method: 'POST' });
    } catch (e) {
      setError(apiErrorText(e));
    } finally {
      setBusy(false);
      window.dispatchEvent(new Event(CHANGED));
    }
  }
  return { busy, error, send };
}

export function SuspendedNotice({ busy, error, onThaw }: { busy: boolean; error: string; onThaw: () => void }) {
  return (
    <section className="problem sev-error" aria-label="The VM process is suspended" role="alert">
      <h4>The VM process is suspended</h4>
      <p>The whole VM is frozen at the host and does not respond to anything, whatever phase is shown. It stays that way until it is thawed.</p>
      <div className="rowactions left">
        {isAdmin() ? <button className="primary" disabled={busy} onClick={onThaw}>Thaw</button> : <p className="help">Ask an administrator to thaw it.</p>}
      </div>
      <ActionError error={error} />
    </section>
  );
}

/** Shown on a Machine whose VM process is suspended, with a one-click Thaw. */
export function SuspendedBanner({ machine, consoleEnabled }: { machine: Machine; consoleEnabled: boolean }) {
  const [frozen, setFrozen] = useState(false);
  const { busy, error, send } = useThaw(machine);
  const base = baseOf(machine);
  const ask = consoleEnabled && hasProcess(machine);

  useEffect(() => {
    setFrozen(false);
    if (!ask) return;
    let current = true;
    // A failed read keeps the last answer: no news is not "thawed".
    const read = () =>
      api<{ frozen?: boolean }>(`${base}/frozen`)
        .then((r) => current && setFrozen(!!r?.frozen))
        .catch(() => {});
    read();
    const timer = setInterval(read, POLL_MS);
    window.addEventListener(CHANGED, read);
    return () => {
      current = false;
      clearInterval(timer);
      window.removeEventListener(CHANGED, read);
    };
  }, [base, ask]);

  return frozen ? <SuspendedNotice busy={busy} error={error} onThaw={() => send('thaw')} /> : null;
}

/** The Danger zone control. */
export function SuspendProcess({ machine, consoleEnabled }: { machine: Machine; consoleEnabled: boolean }) {
  const confirm = useConfirm();
  const { busy, error, send } = useThaw(machine);
  if (!isAdmin() || !consoleEnabled) return null;
  const usable = hasProcess(machine);
  return (
    <Section title="Suspend the whole VM process" help="Last resort for diagnosing a hung or runaway VM: the host stops scheduling the VM process. The VM stops responding until you thaw it. This is not a filesystem freeze and is not needed for backups.">
      <div className="rowactions left">
        <button className="danger" disabled={busy || !usable} onClick={async () => (await confirm(suspendQuestion(machine.metadata.name))) && send('freeze')}>
          Suspend VM process
        </button>
        <button disabled={busy || !usable} onClick={() => send('thaw')}>Thaw</button>
      </div>
      {!usable && <p className="help">There is no VM process to suspend.</p>}
      <ActionError error={error} />
    </Section>
  );
}

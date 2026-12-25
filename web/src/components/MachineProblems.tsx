// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useState } from 'react';
import { api, apiErrorText, isViewer } from '../api';
import { machineHash } from '../lib/machineRoute';
import { FixId, machineProblems, Problem } from '../lib/problems';
import { isDeleting } from '../lib/machineState';
import { markRestartSent, restartState } from '../lib/restartPending';
import type { Machine } from '../types';
import ActionError from './ActionError';
import { useConfirm } from './Confirm';
import BlastRadius from './BlastRadius';
import { machineBlastURL } from '../lib/blastRadius';
import SetupSteps from './SetupSteps';
import Time from './Time';
import { useToast } from './Toast';

interface Diagnosis {
  summary: string;
  causes?: { rank: number; title: string; evidence?: string; propose?: string[] }[];
}

const LABEL: Record<FixId, string> = {
  'power-cycle': 'Power-cycle now',
  halt: 'Halt now',
  resume: 'Resume',
  'discard-hibernation': 'Discard saved memory and boot from disk',
  'rearm-health': 'Allow automatic restarts again',
  'cancel-hibernate': 'Cancel hibernation',
  'cancel-power-cycle': 'Cancel hibernation and power-cycle',
  recreate: 'Delete and recreate…',
  delete: 'Delete…',
};

// Routes a fix posts, in order.
const ROUTE: Record<FixId, string[]> = {
  'power-cycle': ['restart'],
  halt: ['halt'],
  resume: ['start'],
  'discard-hibernation': ['discard-hibernation'],
  'rearm-health': ['rearm-health-restarts'],
  'cancel-hibernate': ['start'],
  // A restart is only accepted for a Machine that is meant to run.
  'cancel-power-cycle': ['start', 'restart'],
  // Handled by the page: onRecreate and onDelete.
  recreate: [],
  delete: [],
};

const DONE: Record<FixId, string> = {
  'power-cycle': 'Power-cycle requested',
  halt: 'Halt requested',
  resume: 'Resume requested',
  'discard-hibernation': 'Saved memory will be discarded and the Machine booted',
  'rearm-health': 'Automatic restarts allowed again',
  'cancel-hibernate': 'Hibernation cancelled',
  'cancel-power-cycle': 'Hibernation cancelled, power-cycle requested',
  recreate: '',
  delete: '',
};

// fixConfirm is the question asked before a fix that interrupts or loses
// something; null when the fix does neither.
export function fixConfirm(fix: FixId, name: string) {
  switch (fix) {
    case 'cancel-power-cycle':
    case 'power-cycle':
      return {
        title: `Power-cycle "${name}"?`,
        body: 'The VM is powered off without a clean shutdown and started again. It is unavailable while it reboots, and anything only in memory or not yet written to disk is lost. The disks are kept. If a migration is running, this waits for it to end.',
        confirmLabel: 'Power-cycle',
        danger: true,
      };
    case 'halt':
      return {
        title: `Halt "${name}"?`,
        body: 'The VM is powered off without a clean shutdown; anything only in memory is lost. It stays off until you press Resume.',
        confirmLabel: 'Halt',
        danger: true,
      };
    case 'discard-hibernation':
      return {
        title: `Discard the saved memory of "${name}"?`,
        body: 'The hibernated memory is deleted for good and the Machine boots from its disks, as after a power cut. Unsaved work in the guest is lost.',
        confirmLabel: 'Discard and boot',
        typeName: name,
        danger: true,
      };
    default:
      return null;
  }
}

// DeletingNotice replaces the problems of a Machine being deleted.
function DeletingNotice({ machine }: { machine: Machine }) {
  const message = machine.status?.message;
  return (
    <div className="problems">
      <section className="problem sev-info" aria-label="Deleting" role="status">
        <h4>Deleting…</h4>
        <p>
          Delete requested <Time ts={machine.metadata.deletionTimestamp} />. Kairon is removing the VM; this can take a few minutes. Other actions are disabled, and there is nothing else to press.
        </p>
        {message && (
          <>
            <p>Last message from the node (it may be from before the delete):</p>
            <p className="problemdetail">{message}</p>
          </>
        )}
      </section>
    </div>
  );
}

// MachineProblems explains what is wrong with a Machine and offers the fixes.
// Nothing here runs on its own.
export default function MachineProblems({ machine, onChanged, onRecreate, onDelete }: { machine: Machine; onChanged: () => void; onRecreate?: () => void; onDelete?: () => void }) {
  const ask = useConfirm();
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [diagnosis, setDiagnosis] = useState<Diagnosis | null>(null);
  const problems = machineProblems(machine);
  if (isDeleting(machine)) return <DeletingNotice machine={machine} />;
  if (!problems.length) return null;
  const ns = machine.metadata.namespace || 'default';
  const name = machine.metadata.name;
  const base = `/api/v1/machines/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`;
  const viewer = isViewer();

  async function run(fix: FixId) {
    if (fix === 'recreate') return onRecreate?.();
    if (fix === 'delete') return onDelete?.();
    const question = fixConfirm(fix, name);
    const action = fix === 'halt' ? 'halt' : fix === 'power-cycle' || fix === 'cancel-power-cycle' ? 'restart' : null;
    const body = question && action ? (
      <>
        <p>{question.body}</p>
        <BlastRadius url={machineBlastURL(ns, name, action)} />
      </>
    ) : question?.body;
    if (question && !(await ask({ ...question, body }))) return;
    setBusy(true);
    setError('');
    try {
      for (const route of ROUTE[fix]) {
        await api(`${base}/${route}`, { method: 'POST' });
        if (route === 'restart') markRestartSent(machine);
      }
      toast(`${DONE[fix]}: ${name}`);
      onChanged();
    } catch (e) {
      setError(apiErrorText(e));
    } finally {
      setBusy(false);
    }
  }

  async function diagnose() {
    setError('');
    try {
      setDiagnosis(await api<Diagnosis>(`/api/v1/agent/diagnose/${encodeURIComponent(ns)}/machine/${encodeURIComponent(name)}`));
    } catch (e) {
      setError(apiErrorText(e));
    }
  }

  const card = (p: Problem) => (
    <section key={p.key} className={`problem sev-${p.severity}`} aria-label={p.title}>
      <h4>{p.title}</h4>
      <p>{p.plain}</p>
      {p.detail && <p className="problemdetail">{p.detail}</p>}
      {viewer && p.fixes.length > 0 && <p className="help">Your account is read-only; ask an operator to fix this.</p>}
      <div className="rowactions left">
        {!viewer && p.fixes.map((f) => (
          <button key={f} className={f === 'resume' || f === 'rearm-health' || f === 'cancel-hibernate' || f === 'recreate' ? 'primary' : 'danger'} disabled={busy || (f === 'power-cycle' && restartState(machine) === 'pending')} onClick={() => run(f)}>
            {f === 'power-cycle' && restartState(machine) === 'pending' ? 'Power-cycle requested…' : LABEL[f]}
          </button>
        ))}
        {p.diagnose && <button onClick={diagnose}>Diagnose</button>}
        {p.tabs?.map((t) => (
          <a key={t.tab} href={machineHash(`${ns}/${name}`, t.tab)}>Open {t.label}</a>
        ))}
        {p.links?.map((l) => (
          <a key={l.href} href={l.href}>Open {l.label}</a>
        ))}
      </div>
      {p.setup && <SetupSteps setup={p.setup} />}
    </section>
  );

  return (
    <div className="problems">
      {problems.map(card)}
      <ActionError error={error} />
      {diagnosis && (
        <div className="problem sev-info" role="status">
          <h4>Diagnosis</h4>
          <p>{diagnosis.summary}</p>
          <ol>
            {(diagnosis.causes ?? []).map((c) => (
              <li key={c.rank}>
                <b>{c.title}</b> {c.evidence}
                {c.propose?.map((x) => <div key={x} className="help">{x}</div>)}
              </li>
            ))}
          </ol>
        </div>
      )}
    </div>
  );
}

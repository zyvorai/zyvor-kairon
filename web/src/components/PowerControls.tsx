// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { isViewer } from '../api';
import type { Machine } from '../types';
import { isDeleting, machinePhase, rowPowerAction } from '../lib/machineState';
import { isBusy, pendingLabel, PendingPower } from '../lib/powerPending';
import { controlBlock, hibernationBlock } from '../lib/problems';
import type { PowerAction } from '../lib/undo';

interface Props {
  m: Machine;
  pending?: PendingPower;
  onPower: (action: PowerAction) => void;
}

const LABEL = { start: 'Start', stop: 'Stop', resume: 'Resume' } as const;

/** The one power button of a table row. */
export function RowPower({ m, pending, onPower }: Props) {
  if (isViewer()) return null;
  if (isDeleting(m)) return <button className="sm" disabled>Deleting…</button>;
  if (pending && isBusy(pending)) return <button className="sm" disabled>{pendingLabel(pending)}</button>;
  const action = rowPowerAction(m);
  const block = action === 'resume' ? controlBlock(m) : '';
  return action && <button className="sm" disabled={!!block} title={block || undefined} onClick={() => onPower(action)}>{LABEL[action]}</button>;
}

/** Start, Pause and Resume in the inspector header. */
export function HeaderPower({ m, pending, onPower }: Props) {
  if (isViewer()) return null;
  if (pending && isBusy(pending)) return <button disabled>{pendingLabel(pending)}</button>;
  const phase = machinePhase(m);
  if (phase === 'Running' || phase === 'Paused') {
    const block = controlBlock(m);
    const action = phase === 'Running' ? 'pause' : 'resume';
    return (
      <>
        <button disabled={!!block} title={block || undefined} onClick={() => onPower(action)}>{action === 'pause' ? 'Pause' : 'Resume'}</button>
        {block && <span className="help actionnote">{action === 'pause' ? 'Pause' : 'Resume'}: {block}</span>}
      </>
    );
  }
  if (phase === 'Halted' || phase === 'Hibernated') return <button onClick={() => onPower('start')}>Resume</button>;
  if ((phase === 'Stopped' || phase === 'Pending') && rowPowerAction(m) === 'start') return <button onClick={() => onPower('start')}>Start</button>;
  return null;
}

/** Halt and Hibernate in the inspector's danger zone. */
export function DangerPower({ m, pending, onPower }: Props) {
  if (isViewer()) return null;
  const busy = isBusy(pending);
  if (m.status?.phase !== 'Running' && !busy) return <span className="help">Halt and hibernate apply to a Running Machine.</span>;
  const block = hibernationBlock(m);
  return (
    <>
      <button disabled={busy} onClick={() => onPower('halt')}>Halt</button>
      <button disabled={busy || !!block} title={block || undefined} onClick={() => onPower('hibernate')}>Hibernate</button>
      {block && !busy && <span className="help">Hibernate is unavailable. {block}</span>}
      {pending && busy && <span className="help" role="status">{pendingLabel(pending)} power actions are disabled until it finishes.</span>}
    </>
  );
}

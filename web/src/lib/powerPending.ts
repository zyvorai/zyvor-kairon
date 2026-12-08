// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// A power action only writes spec.powerState; the node reports the new phase
// much later. Until it does, the dashboard shows the action as in progress and
// offers no second power action for that Machine.

import type { Machine } from '../types';
import { isDeleting, machinePhase } from './machineState';
import { hibernateFailed } from './problems';
import type { PowerAction } from './undo';

export const POWER_TIMEOUT_MS = 120_000;
export const FAST_POLL_MS = 1500;

export interface PendingPower {
  action: PowerAction;
  /** Phase when the action was asked for. */
  from: string;
  since: number;
  /** Number of the last list request made before the API accepted the action;
   * undefined while the POST is in flight. Older lists prove nothing. */
  after?: number;
  /** Set once POWER_TIMEOUT_MS passed: buttons come back. */
  slow?: boolean;
  /** Reverse action to offer when this one completes. */
  undo?: PowerAction;
  /** Part of a bulk action: no per-Machine toast on completion. */
  quiet?: boolean;
}

export type Pendings = Record<string, PendingPower>;

const TARGET: Record<PowerAction, { phase: string; desired: string; verb: string; done: string }> = {
  start: { phase: 'Running', desired: 'Running', verb: 'Starting', done: 'Started' },
  stop: { phase: 'Stopped', desired: 'Stopped', verb: 'Stopping', done: 'Stopped' },
  pause: { phase: 'Paused', desired: 'Paused', verb: 'Pausing', done: 'Paused' },
  resume: { phase: 'Running', desired: 'Running', verb: 'Resuming', done: 'Resumed' },
  halt: { phase: 'Halted', desired: 'Halted', verb: 'Halting', done: 'Halted' },
  hibernate: { phase: 'Hibernated', desired: 'Hibernated', verb: 'Hibernating', done: 'Hibernated' },
};

const FAILURES = ['Failed', 'Error', 'Blocked'];

export const doneVerb = (action: PowerAction) => TARGET[action].done;

// The header offers "Resume" for a Halted or Hibernated Machine, which is a
// start underneath.
export function pendingLabel(p: PendingPower): string {
  const resuming = p.action === 'start' && (p.from === 'Halted' || p.from === 'Hibernated');
  return `${resuming ? 'Resuming' : TARGET[p.action].verb}…`;
}

export const isBusy = (p?: PendingPower): boolean => !!p && !p.slow;

// shownPhase is machinePhase with an in-progress action on top; Deleting wins.
export function shownPhase(m: Machine, p?: PendingPower): string {
  if (isDeleting(m)) return 'Deleting…';
  if (p && isBusy(p)) return pendingLabel(p);
  return machinePhase(m);
}

export function slowNote(p?: PendingPower): string {
  if (!p?.slow) return '';
  return `${pendingLabel(p).replace('…', '')} is taking longer than expected. Check the timeline; you can try again.`;
}

export interface Settled {
  next: Pendings;
  done: { ref: string; pending: PendingPower }[];
}

// settle drops the pending actions that a list numbered `request` shows as
// finished or overtaken: the target phase reached, a new failure phase, the
// Machine gone or being deleted, or someone else asking for another state.
export function settle(pending: Pendings, machines: Map<string, Machine>, request: number): Settled {
  const next: Pendings = {};
  const done: Settled['done'] = [];
  for (const [ref, p] of Object.entries(pending)) {
    if (p.after === undefined || request <= p.after) {
      next[ref] = p;
      continue;
    }
    const m = machines.get(ref);
    if (!m || isDeleting(m)) continue;
    const t = TARGET[p.action];
    if (m.spec.powerState && m.spec.powerState !== t.desired) continue;
    // A failed hibernate is over: the buttons must come back.
    if (p.action === 'hibernate' && hibernateFailed(m)) continue;
    const phase = m.status?.phase ?? '';
    if (phase === t.phase) done.push({ ref, pending: p });
    else if (!(FAILURES.includes(phase) && phase !== p.from)) next[ref] = p;
  }
  return { next, done };
}

// expire marks actions older than the timeout as slow. It returns the same
// object when nothing changed.
export function expire(pending: Pendings, now: number): Pendings {
  let out = pending;
  for (const [ref, p] of Object.entries(pending)) {
    // An unanswered POST keeps its buttons off: it may still be applied.
    if (!p.slow && p.after !== undefined && now - p.since >= POWER_TIMEOUT_MS) out = { ...out, [ref]: { ...p, slow: true } };
  }
  return out;
}

// latestOnly orders overlapping list requests, so a slow earlier response
// cannot overwrite a newer one.
export function latestOnly() {
  let issued = 0;
  let applied = 0;
  return {
    next: () => ++issued,
    issued: () => issued,
    accept(n: number): boolean {
      if (n < applied) return false;
      applied = n;
      return true;
    },
  };
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// A power-cycle only writes the restart-requested annotation. kairon-node
// copies it to status.lastRestartRequest once it has started the VM again, so
// the two differing is a power-cycle still to happen.

import type { Machine } from '../types';

export const RESTART_REQUESTED = 'kairon.zyvor.dev/restart-requested';
export const RESTART_SLOW_MS = 300_000;
// How long a just-accepted request counts before a list shows the annotation.
const UNSEEN_MS = 30_000;

const sent = new Map<string, { before?: string; at: number }>();
const key = (m: Machine) => `${m.metadata.namespace || 'default'}/${m.metadata.name}`;

export function markRestartSent(m: Machine, now = Date.now()): void {
  sent.set(key(m), { before: m.metadata.annotations?.[RESTART_REQUESTED], at: now });
}

export type RestartState = '' | 'pending' | 'slow';

export function restartState(m: Machine, now = Date.now()): RestartState {
  const asked = m.metadata.annotations?.[RESTART_REQUESTED];
  const local = sent.get(key(m));
  if (local && local.before === asked && now - local.at < UNSEEN_MS) return 'pending';
  if (local) sent.delete(key(m));
  // The node holds a request while the Machine is not meant to run.
  if (!asked || asked === m.status?.lastRestartRequest || (m.spec.powerState || 'Running') !== 'Running') return '';
  return now - Date.parse(asked) > RESTART_SLOW_MS ? 'slow' : 'pending';
}

export function restartNote(state: RestartState): string {
  if (state === 'pending') return 'Power-cycle requested… the node has not restarted the VM yet. This can take a minute, longer during a migration.';
  if (state === 'slow') return 'A power-cycle was requested over 5 minutes ago and the node has not carried it out. Check the node and the timeline; you can ask again.';
  return '';
}

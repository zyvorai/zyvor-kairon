// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// What the create forms offer to pick, and why an entry is not usable. This only
// explains early what the controllers would do; the server still decides.

import type { KaironNode, Machine, MachineSnapshot } from '../types';
import { isDeleting, machinePhase } from './machineState';
import { keptDiskBlock } from './dataLoss';
import { liveBlock, migrateBlock } from './migrate';

// ok: works now. wait: accepted, but nothing happens until something changes.
// no: cannot succeed.
export type ChoiceState = 'ok' | 'wait' | 'no';
export interface Choice {
  name: string;
  state: ChoiceState;
  detail: string;
}

const choice = (name: string, state: ChoiceState, detail: string): Choice => ({ name, state, detail });

// exportChoice mirrors internal/agent/export.go: the node holding the Machine
// exports it once it is Halted, or Stopped with its boot disk on a volume.
export function exportChoice(m: Machine): Choice {
  const name = m.metadata.name;
  if (isDeleting(m)) return choice(name, 'no', 'Being deleted.');
  if (!m.spec.nodeName) return choice(name, 'no', 'Not placed on a node, so there is no disk to export.');
  const phase = machinePhase(m);
  if (phase === 'Halted') return choice(name, 'ok', 'Halted');
  if (phase === 'Stopped') {
    return m.spec.volumes?.length
      ? choice(name, 'ok', 'Stopped, boot disk on a PersistentVolume')
      : choice(name, 'no', 'Stopped without a PersistentVolume boot disk, so no disk is left. Start it, then Halt it.');
  }
  return choice(name, 'wait', `${phase}: the export waits until you halt it.`);
}

export function migrateChoice(m: Machine, nodes: KaironNode[], strategy: string): Choice {
  const name = m.metadata.name;
  if (isDeleting(m)) return choice(name, 'no', 'Being deleted.');
  const block = migrateBlock(m, nodes) || liveBlock(strategy, m) || keptDiskBlock(strategy, m);
  return block ? choice(name, 'no', block) : choice(name, 'ok', `${machinePhase(m)} on ${m.spec.nodeName}`);
}

// A restore of a snapshot that is not ready yet stays Pending until it is.
export function snapshotChoice(s: MachineSnapshot): Choice {
  const name = s.metadata.name;
  const of = `of ${s.spec.machineName}`;
  if (isDeleting(s)) return choice(name, 'no', `Snapshot ${of}: being deleted.`);
  if (s.status?.phase === 'Failed') return choice(name, 'no', `Snapshot ${of}: it failed, so there is nothing to restore.`);
  if (s.status?.phase === 'Succeeded' && s.status.readyToUse) return choice(name, 'ok', `Snapshot ${of}, ready`);
  return choice(name, 'wait', `Snapshot ${of}: not ready yet, the restore waits for it.`);
}

const RANK: Record<ChoiceState, number> = { ok: 0, wait: 1, no: 2 };

// matchChoices filters by name and puts usable entries first. A query that is
// exactly one of the names is a made choice, so the whole list is offered again.
export function matchChoices(choices: Choice[], query: string): Choice[] {
  const q = query.trim().toLowerCase();
  const made = choices.some((c) => c.name.toLowerCase() === q);
  return choices
    .filter((c) => made || c.name.toLowerCase().includes(q))
    .sort((a, b) => RANK[a.state] - RANK[b.state] || a.name.localeCompare(b.name));
}

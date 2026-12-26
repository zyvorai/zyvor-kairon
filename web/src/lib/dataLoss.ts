// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { Machine } from '../types';
import type { Backup } from './backup';
import { losesDisk } from './undo';

// What is lost, said before an action that destroys data.

/** Strategies that stop the Machine; "auto" currently always resolves to cold. */
export const stopsMachine = (strategy: string): boolean => strategy === 'cold' || strategy === 'auto';

export function coldMigrationBody(name: string, m: Machine | undefined): string {
  const base = `A cold migration stops ${name}, moves it and starts it again.`;
  if (!m) return `${base} If it has no volume, what the guest wrote to disk is lost.`;
  if (hasKeptDisk(m)) return keptDiskRefusal(name);
  if (!losesDisk(m)) return base;
  return `${base} ${name} has no volume, so what the guest wrote to disk is lost: it starts again from its image.`;
}

const keptDiskRefusal = (name: string) => `${name} keeps its disk on its node, so a cold migration is refused. Give it a volume, or set spec.image.onStop: Discard to move it with a new disk.`;

/** Mirrors HasKeptDisk in internal/model/rootdisk.go: only a Machine that has run has a disk to leave behind. */
function hasKeptDisk(m: Machine): boolean {
  if (!keepsLocalDisk(m)) return false;
  if (m.status?.rootDisk) return true;
  return ['Running', 'Paused', 'Halted', 'Stopped'].includes(m.status?.phase ?? '') && !!m.status?.runtimeID;
}

/** Why the controller would leave a cold or auto migration of m Blocked, or ''. */
export const keptDiskBlock = (strategy: string, m: Machine): string =>
  stopsMachine(strategy) && hasKeptDisk(m) ? keptDiskRefusal(m.metadata.name) : '';

/** An image-booted disk that Stop keeps: it exists only on the Machine's node. */
const keepsLocalDisk = (m: Machine) => !m.spec.volumes?.length && !losesDisk(m);

/** machines is what this view shows; evacuation covers every namespace. */
export function evacuationBody(node: string, machines: Machine[]): string {
  const lossy = machines.filter((m) => m.spec.nodeName === node && losesDisk(m)).map((m) => m.metadata.name);
  const shown = lossy.length ? ` Among those in this view: ${lossy.join(', ')}.` : '';
  return `This creates one cold migration for every Machine on ${node}, in every namespace: each is stopped, moved and started again. A Machine that is already migrating, or that a disruption budget protects, is held back. A Machine without a volume stays on the node if it keeps its disk (the default), and loses what the guest wrote if spec.image.onStop is Discard.${shown}`;
}

export function deleteMachineBody(m: Machine | undefined): string {
  if (m?.spec.volumes?.some((v) => v.atlas && !v.atlas.retain)) return 'This deletes the VM runtime, and every Atlas volume that does not set atlas.retain, with its data. It cannot be undone.';
  if (m?.spec.volumes?.length) return 'This deletes the VM runtime. Disks on PersistentVolumeClaims are kept. It cannot be undone.';
  return 'This deletes the VM runtime and its disk. It cannot be undone.';
}

export function deleteBackupBody(b: Backup): string {
  const parts: string[] = [];
  if (b.spec.target?.s3) {
    parts.push(
      `Its objects in s3://${b.spec.target.s3.bucket} are deleted; under Object Lock that waits for the retention date. Later incrementals in the same chain may need it and then cannot be restored.`,
    );
  } else if (b.status?.disk) {
    parts.push(`The copy on node ${b.status.nodeName || '(unknown)'} is deleted.`);
  }
  if (b.spec.atlas || b.status?.volumes?.length) parts.push('Atlas backups of its volumes are not deleted by Kairon.');
  parts.push('It cannot be undone.');
  return parts.join(' ');
}

/** Replica counts typed by hand: an empty box is not zero. */
export const parseReplicas = (raw: string): number | undefined => (/^\d+$/.test(raw.trim()) ? Number(raw) : undefined);

export function scaleDownBody(from: number, to: number): string {
  const n = from - to;
  return `${n === 1 ? '1 Machine is' : `${n} Machines are`} deleted. A Machine without a volume loses its disk. It cannot be undone.`;
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { Machine } from '../types';

// What the dashboard says about MachineBackups: where one is stored, how
// consistent it is, what restoring it destroys and what a restore waits for.

export interface BackupMeta {
  name: string;
  namespace?: string;
  creationTimestamp?: string;
  deletionTimestamp?: string;
}
interface DiskHalf {
  phase?: string;
  message?: string;
  quiesced?: boolean;
}
export interface Backup {
  metadata: BackupMeta;
  spec: { machineName: string; quiesce?: string; mode?: string; atlas?: unknown; target?: { s3?: { bucket: string } }; parent?: string; policyName?: string };
  status?: {
    phase?: string;
    message?: string;
    nodeName?: string;
    completionTime?: string;
    pointInTime?: string;
    disk?: DiskHalf;
    volumes?: unknown[];
    kind?: string;
    changedBytes?: number;
  };
}
export interface BackupRestore {
  metadata: BackupMeta;
  spec: { backupName: string; machineName?: string };
  status?: { phase?: string; message?: string; machineName?: string; completionTime?: string; disk?: DiskHalf };
}

// FluxVM's default; its state_dir is configurable on the node.
const BACKUP_DIR = '/var/lib/fluxvm/backups';

const isS3 = (b: Backup) => !!b.spec.target?.s3;
const hasAtlas = (b: Backup) => !!b.spec.atlas || !!b.status?.volumes?.length;

/** Whether the backup's disk half stays on the node that wrote it (no spec.target, see controller startMachineBackup). */
// A Failed backup made no usable copy, so Restore is not offered for it at all
// (Retry and Delete remain). Other unfinished phases show Restore disabled.
export const restoreOffered = (b: Backup): boolean => b.status?.phase !== 'Failed';

export const onNodeOnly = (b: Backup): boolean => !isS3(b) && !!b.status?.disk;

export function backupKind(b: Backup): string {
  if (isS3(b)) return b.status?.kind || b.spec.mode || 'full';
  if (b.status?.disk) return 'local';
  return hasAtlas(b) ? 'atlas' : '-';
}

export function storedIn(b: Backup): string {
  if (isS3(b)) return `s3://${b.spec.target!.s3!.bucket}`;
  const parts: string[] = [];
  if (b.status?.disk) parts.push(`node ${b.status.nodeName || '(unknown)'} only`);
  if (hasAtlas(b)) parts.push('Atlas S3');
  return parts.join(' + ') || '-';
}

/** The consistency the backup actually got; the requested mode until it has one. */
export function consistency(b: Backup): string {
  const requested = `requested: ${b.spec.quiesce || 'auto'}`;
  if (b.status?.phase === 'Failed') return '-';
  if (b.status?.phase !== 'Succeeded') return requested;
  // status.disk.quiesced is omitted when false.
  if (b.status.disk?.quiesced) return 'filesystems frozen';
  // A synthetic full merges earlier points; it froze nothing itself.
  if (b.status.kind === 'synthetic-full') return '-';
  if (b.status.disk || b.status.volumes?.length) return 'crash-consistent';
  return '-';
}

export const NODE_LOCAL_WARNING =
  'A backup marked "only" is on the same node as the Machine: it does not survive losing that node or its disk. For off-node copies use a backup policy with an S3 target.';

/** Why the dashboard's "Back up now" (no target, no Atlas) cannot work for this Machine, or ''. */
export function backupNowBlock(m: Machine): string {
  if (m.spec.volumes?.length)
    return `${m.metadata.name} boots from volumes, so this on-node disk backup has nothing to copy. Use a snapshot, or kaironctl backup create --atlas for Atlas volumes.`;
  return m.spec.nodeName ? '' : `${m.metadata.name} is not placed on a node yet.`;
}

const nodeLabel = (node?: string) => (node ? `node ${node}` : "the Machine's node");

export const backupNowHelp = (node?: string): string =>
  `Copy this Machine's disks into FluxVM's backups directory (by default ${BACKUP_DIR}) on ${nodeLabel(node)}. It is not copied off the node: losing the node or its disk loses the backup too. For off-node copies use a backup policy with an S3 target.`;

export const backupStartedNote = (node?: string): string =>
  `Backup requested. It is stored on ${nodeLabel(node)} only and does not survive losing that node. Follow it under Backups.`;

// QEMU is the default backend; its checkpoints are internal qcow2 snapshots.
const qemuCheckpoints = (m?: Machine) => ['', 'auto', 'qemu'].includes(m?.spec.runtime?.backend ?? '');

export interface RestoreWarning {
  /** The restore replaces disks of the existing Machine. */
  overwrites: boolean;
  lines: string[];
}

/** The confirmation for restoring b. checkpoints is undefined when they could not be listed. */
export function restoreWarning(b: Backup, m: Machine | undefined, checkpoints: string[] | undefined, when: string): RestoreWarning {
  const name = b.spec.machineName;
  const overwrites = isS3(b) || !!b.status?.disk;
  const lines: string[] = [];
  if (b.status?.volumes?.length) lines.push('Atlas volumes are restored into new volumes; the existing ones are not changed.');
  if (!overwrites) return { overwrites, lines };
  lines.unshift(
    `The disks of Machine ${name} held in this backup are overwritten with their contents ${when ? `as of ${when}` : 'at the time of the backup'}. Everything written to them since is lost and this cannot be undone.`,
  );
  lines.push(
    qemuCheckpoints(m)
      ? 'VM-state checkpoints of this Machine are deleted too: they are stored inside the root disk, which is replaced.'
      : 'VM-state checkpoints of this Machine may no longer be usable: they belong to the disk that is replaced.',
  );
  if (checkpoints?.length) lines.push(`Checkpoints on it now: ${checkpoints.join(', ')}.`);
  else if (checkpoints) lines.push('It has no checkpoints right now.');
  if (m?.status?.phase === 'Stopped' || m?.spec.powerState === 'Stopped') {
    lines.push(`${name} is Stopped, so it has no VM to restore into and the restore will fail. Start it first, then Halt it.`);
  } else if (m?.status?.phase === 'Halted') {
    lines.push(`${name} is Halted, so the copy starts right away. Resume it afterwards.`);
  } else {
    lines.push(
      `Nothing is written until ${name} is Halted; then the copy starts without asking again. Halt it from this page (not Stop, which discards the VM and its disk), and Resume it afterwards.`,
    );
  }
  return { overwrites, lines };
}

export const restoreTarget = (r: BackupRestore): string => r.status?.machineName || r.spec.machineName || '';

const finished = (r: BackupRestore) => r.status?.phase === 'Succeeded' || r.status?.phase === 'Failed';

/** Whether the restore's disk half has not started, so it may be waiting on the Machine. */
export const awaitsDisks = (r: BackupRestore): boolean => !finished(r) && r.status?.disk?.phase === 'Pending';

/** Whether to offer Halt for the Machine a pending restore writes into. */
export function offerHalt(r: BackupRestore, m: Machine | undefined): boolean {
  if (!awaitsDisks(r) || !m || m.spec.powerState === 'Halted') return false;
  return m.status?.phase === 'Running' || m.status?.phase === 'Paused';
}

/** The restore's message column: while unfinished, what it is waiting for. */
export function restoreNote(r: BackupRestore, m: Machine | undefined): string {
  if (offerHalt(r, m)) return `Waiting for ${restoreTarget(r)} to be Halted. It is ${m!.status!.phase}.`;
  const disk = r.status?.disk;
  // status.message only says "waiting for disks"; the node's half says why.
  if (!finished(r) && disk?.message) return disk.message;
  return r.status?.message || '';
}

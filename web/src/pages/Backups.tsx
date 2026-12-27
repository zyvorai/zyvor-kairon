// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import Time from '../components/Time';
import ActionError from '../components/ActionError';
import { useEffect, useState } from 'react';
import { api, apiErrorText, apiJSON, isViewer } from '../api';
import { backupRetry, BackupRetry } from '../lib/retry';
import { currentNamespace } from '../lib/namespace';
import { useToast } from '../components/Toast';
import { badgeClass } from '../lib/phase';
import ResourceTable from '../components/ResourceTable';
import EmptyHint from '../components/EmptyHint';
import { useLoadError } from '../lib/loadErrors';
import { useConfirm } from '../components/Confirm';
import BlastRadius from '../components/BlastRadius';
import { machineBlastURL } from '../lib/blastRadius';
import type { Machine } from '../types';
import { Checkpoint } from '../lib/checkpoint';
import { absoluteTime } from '../lib/time';
import { deleteBackupBody } from '../lib/dataLoss';
import { awaitsDisks, Backup, restoreOffered, BackupRestore, backupKind, consistency, NODE_LOCAL_WARNING, offerHalt, onNodeOnly, restoreNote, restoreTarget, restoreWarning, storedIn } from '../lib/backup';

const machinePath = (ns: string, name: string) => `/api/v1/machines/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`;

interface ChainPoint {
  name: string;
  kind: string;
  phase?: string;
  sequence: number;
  depth: number;
  pointInTime?: string;
  storedBytes: number;
  changedBytes: number;
  retentionUntil?: string;
  deleting?: boolean;
}
interface Chain {
  id: string;
  storedBytes: number;
  points: ChainPoint[];
}
const when = (t?: string) => <Time ts={t} />;
const mib = (n?: number) => (n === undefined ? '-' : `${(n / 1048576).toFixed(1)} MiB`);
const shownPhase = (b: Backup) => (b.metadata.deletionTimestamp ? 'Deleting' : b.status?.phase || 'Pending');
const MARK: Record<string, string> = { full: '●', incremental: '└', 'synthetic-full': '≡' };

// Backups lists MachineBackups and MachineBackupRestores, on-node and S3, and
// restores or deletes a backup. A restore writes into the backed-up Machine,
// which must be halted; its disk half waits until it is, so Halt is offered here.
export default function Backups() {
  const toast = useToast();
  const ask = useConfirm();
  // The Machines that unfinished restores write into, by namespace/name.
  const [targets, setTargets] = useState<Record<string, Machine>>({});
  const [backups, setBackups] = useState<Backup[]>([]);
  const [restores, setRestores] = useState<BackupRestore[]>([]);
  const [msg, setMsg] = useState('');
  const poll = useLoadError();
  const [chainMachine, setChainMachine] = useState('');
  const [chains, setChains] = useState<Chain[]>([]);
  const load = () => {
    api<Backup[]>('/api/v1/machinebackups').then((r) => (setBackups(r ?? []), poll.ok('backups'))).catch((e) => poll.fail(e, 'backups'));
    api<BackupRestore[]>('/api/v1/machinebackuprestores')
      .then((r) => (setRestores(r ?? []), poll.ok('restores'), loadTargets(r ?? [])))
      .catch((e) => poll.fail(e, 'restores'));
  };
  const targetKey = (r: BackupRestore) => `${r.metadata.namespace || currentNamespace()}/${restoreTarget(r)}`;
  const loadTargets = async (list: BackupRestore[]) => {
    const found: Record<string, Machine> = {};
    await Promise.all(
      list.filter(awaitsDisks).map(async (r) => {
        const m = await api<Machine>(machinePath(r.metadata.namespace || currentNamespace(), restoreTarget(r))).catch(() => undefined);
        if (m) found[targetKey(r)] = m;
      }),
    );
    setTargets(found);
  };

  useEffect(() => {
    load();
    const t = setInterval(load, 5000);
    return () => clearInterval(t);
  }, []);

  useEffect(() => {
    poll.ok('chains');
    if (!chainMachine) {
      setChains([]);
      return;
    }
    const get = () =>
      api<Chain[]>(`/api/v1/machines/${encodeURIComponent(currentNamespace())}/${encodeURIComponent(chainMachine)}/backup-chains`)
        .then((r) => (setChains(r ?? []), poll.ok('chains')))
        .catch((e) => poll.fail(e, 'chains'));
    get();
    const t = setInterval(get, 5000);
    return () => clearInterval(t);
  }, [chainMachine]);

  const nsOf = (b: Backup) => b.metadata.namespace || currentNamespace();
  const s3Machines = [...new Set(backups.filter((b) => b.spec.target?.s3).map((b) => b.spec.machineName))].sort();
  async function restore(ns: string, name: string, b: Backup | undefined) {
    setMsg('');
    if (!b) {
      setMsg(`Backup ${name} is not in the list yet. Try again in a moment.`);
      return;
    }
    const machine = b.spec.machineName;
    const [m, checkpoints] = await Promise.all([
      api<Machine>(machinePath(ns, machine)).catch(() => undefined),
      // Needs the console relay and an administrator; the warning stands without it.
      api<{ snapshots: Checkpoint[] }>(`${machinePath(ns, machine)}/vm-snapshots`)
        .then((r) => (r.snapshots ?? []).map((c) => c.tag))
        .catch(() => undefined),
    ]);
    const taken = b.status?.pointInTime || b.status?.completionTime;
    const { overwrites, lines } = restoreWarning(b, m, checkpoints, taken ? absoluteTime(taken) : '');
    const ok = await ask({
      title: `Restore "${name}" ${overwrites ? `over ${machine}` : 'into new volumes'}?`,
      body: lines.map((l) => <p key={l}>{l}</p>),
      confirmLabel: overwrites ? 'Overwrite disks' : 'Restore',
      danger: overwrites,
    });
    if (!ok) return;
    try {
      await apiJSON(`/api/v1/machinebackups/${encodeURIComponent(ns)}/${encodeURIComponent(name)}/restore`, 'POST', {});
      toast(overwrites ? `Restore of ${name} requested. The disks are written once ${machine} is Halted.` : `Restore of ${name} requested.`);
      load();
    } catch (e) {
      setMsg(apiErrorText(e));
    }
  }
  async function halt(r: BackupRestore) {
    const name = restoreTarget(r);
    const ns = r.metadata.namespace || currentNamespace();
    const ok = await ask({
      title: `Halt machine "${name}"?`,
      body: (
        <>
          <p>{`The guest is powered off without a clean shutdown. Restore ${r.metadata.name} then overwrites its disks right away.`}</p>
          <BlastRadius url={machineBlastURL(ns, name, 'halt')} />
        </>
      ),
      confirmLabel: 'Halt and restore',
    });
    if (!ok) return;
    setMsg('');
    try {
      await api(`${machinePath(ns, name)}/halt`, { method: 'POST' });
      toast(`Halting ${name}. Resume it after the restore succeeds.`);
      load();
    } catch (e) {
      setMsg(apiErrorText(e));
    }
  }
  async function retry(b: Backup, body: BackupRetry) {
    if (body.quiesce === 'auto' && b.spec.quiesce === 'required') {
      const ok = await ask({
        title: `Back up ${b.spec.machineName} without requiring a freeze?`,
        body: 'Filesystems are frozen only if the guest agent answers. Otherwise the copy is crash-consistent, like the disk after a power cut.',
        confirmLabel: 'Back up',
        danger: false,
      });
      if (!ok) return;
    }
    setMsg('');
    try {
      await apiJSON(`${machinePath(nsOf(b), b.spec.machineName)}/backups`, 'POST', body);
      toast(`New backup of ${b.spec.machineName} requested`);
      load();
    } catch (e) {
      setMsg(apiErrorText(e));
    }
  }
  async function removeRestore(r: BackupRestore) {
    const name = r.metadata.name;
    if (!(await ask({ title: `Delete restore record "${name}"?`, body: 'Only the record is removed. Whatever the restore wrote to disks or volumes stays.', confirmLabel: 'Delete record' }))) return;
    setMsg('');
    try {
      await api(`/api/v1/machinebackuprestores/${encodeURIComponent(r.metadata.namespace || currentNamespace())}/${encodeURIComponent(name)}`, { method: 'DELETE' });
      toast(`Restore record ${name} deleted`);
      load();
    } catch (e) {
      setMsg(apiErrorText(e));
    }
  }
  const backupOf = (r: BackupRestore) => backups.find((b) => b.metadata.name === r.spec.backupName && nsOf(b) === (r.metadata.namespace || currentNamespace()));
  // The restore route writes into the backed-up Machine with the same
  // confirmation as the first attempt, so only such a restore is offered again.
  const restoreAgain = (r: BackupRestore) => {
    const b = backupOf(r);
    return !!b && b.status?.phase === 'Succeeded' && (!r.spec.machineName || r.spec.machineName === b.spec.machineName);
  };
  const haltButton = (r: BackupRestore) =>
    !isViewer() && offerHalt(r, targets[targetKey(r)]) && (
      <button className="sm" onClick={() => halt(r)}>
        Halt {restoreTarget(r)}
      </button>
    );
  async function remove(b: Backup) {
    const name = b.metadata.name;
    if (!(await ask({ title: `Delete backup "${name}"?`, body: deleteBackupBody(b), confirmLabel: 'Delete backup', typeName: name }))) return;
    setMsg('');
    try {
      await api(`/api/v1/machinebackups/${encodeURIComponent(nsOf(b))}/${encodeURIComponent(b.metadata.name)}`, { method: 'DELETE' });
      // A finalizer holds it until the stored copy is gone.
      toast(`Deletion of backup ${name} requested`);
      load();
    } catch (e) {
      setMsg(apiErrorText(e));
    }
  }

  return (
    <div className="grid">
      <div className="card span4">
        <span className="eyebrow">MACHINE BACKUPS</span>
        {poll.error && <p role="alert" className="msg error">{poll.error}</p>}
        <ActionError error={msg} />
        {restores
          .filter((r) => offerHalt(r, targets[targetKey(r)]))
          .map((r) => (
            <p key={r.metadata.name} className="msg" role="status">
              Restore {r.metadata.name}: {restoreNote(r, targets[targetKey(r)])} {haltButton(r)}
            </p>
          ))}
        {backups.some(onNodeOnly) && <p className="help">{NODE_LOCAL_WARNING}</p>}
        <ResourceTable
          items={backups}
          keyFn={(b) => b.metadata.name}
          failed={poll.failed('backups')}
          emptyText={<EmptyHint what="MachineBackups" hint="Open a machine on the Machines page and press Back up now, or run this with its name:" command={`kaironctl backup create MACHINE --namespace ${currentNamespace()}`} />}
          columns={[
            { header: 'Name', render: (b) => b.metadata.name },
            { header: 'Machine', render: (b) => b.spec.machineName },
            { header: 'Phase', render: (b) => <span className={badgeClass(shownPhase(b))}>{shownPhase(b)}</span> },
            { header: 'Kind', render: (b) => backupKind(b) },
            { header: 'Stored in', render: (b) => storedIn(b) },
            { header: 'Changed', render: (b) => (b.spec.target?.s3 && b.status?.phase === 'Succeeded' ? mib(b.status.changedBytes) : '-') },
            { header: 'Consistency', render: (b) => consistency(b) },
            { header: 'Node', render: (b) => b.status?.nodeName || '-' },
            { header: 'Completed', render: (b) => when(b.status?.completionTime) },
            {
              header: 'Message',
              render: (b) => (
                <>
                  {(b.metadata.deletionTimestamp && b.status?.disk?.message) || b.status?.message || ''}
                  {b.status?.phase === 'Failed' && (
                    <div className="snapshot-note">
                      {backupRetry(b)
                        ? 'No usable copy was made. Fix what the message names, then retry; the failed record can be deleted.'
                        : 'No usable copy was made. This backup names its own S3 target or Atlas volumes, which the dashboard cannot repeat: create it again with kaironctl backup or YAML.'}
                    </div>
                  )}
                </>
              ),
            },
            {
              header: '',
              render: (b) => (
                <span className="rowactions">
                  {!isViewer() && restoreOffered(b) && (
                    <button disabled={shownPhase(b) !== 'Succeeded'} title={shownPhase(b) === 'Succeeded' ? 'Restore into the backed-up Machine (it must be halted)' : `Restore is available once the backup has Succeeded (now ${shownPhase(b)})`} onClick={() => restore(nsOf(b), b.metadata.name, b)}>Restore</button>
                  )}
                  {b.status?.phase === 'Failed' && !b.metadata.deletionTimestamp && !isViewer() && backupRetry(b) && (
                    <>
                      <button onClick={() => retry(b, backupRetry(b)!)}>Retry</button>
                      {b.spec.quiesce === 'required' && <button onClick={() => retry(b, { ...backupRetry(b)!, quiesce: 'auto' })}>Retry without requiring freeze</button>}
                    </>
                  )}
                  {!isViewer() && <button className="danger" disabled={!!b.metadata.deletionTimestamp} onClick={() => remove(b)}>Delete</button>}
                </span>
              ),
            },
          ]}
        />
      </div>
      <div className="card span4">
        <span className="eyebrow">S3 BACKUP CHAINS</span>
        <p>
          <select value={chainMachine} onChange={(e) => setChainMachine(e.target.value)} aria-label="Machine">
            <option value="">Choose a machine</option>
            {s3Machines.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
        </p>
        {chains.map((c) => (
          <div key={c.id}>
            <h4>
              Chain {c.id} · {c.points.length} backups · {mib(c.storedBytes)} stored
            </h4>
            <ResourceTable
              items={c.points}
              keyFn={(p) => p.name}
              emptyText=""
              columns={[
                { header: 'Point', render: (p) => <span style={{ paddingLeft: `${p.depth}em` }}>{`${MARK[p.kind] ?? '·'} ${p.name}`}</span> },
                { header: '#', render: (p) => p.sequence },
                { header: 'Kind', render: (p) => p.kind },
                { header: 'Phase', render: (p) => <span className={badgeClass(p.phase || 'Pending')}>{p.phase || 'Pending'}</span> },
                { header: 'Point in time', render: (p) => when(p.pointInTime) },
                { header: 'Stored', render: (p) => mib(p.storedBytes) },
                { header: 'Changed', render: (p) => mib(p.changedBytes) },
                { header: 'Locked until', render: (p) => (p.retentionUntil ? when(p.retentionUntil) : '-') },
                {
                  header: '',
                  render: (p) => !isViewer() && (
                    <button disabled={p.phase !== 'Succeeded' || p.deleting} title="Restore this point (the Machine must be halted)" onClick={() => restore(currentNamespace(), p.name, backups.find((b) => b.metadata.name === p.name && nsOf(b) === currentNamespace()))}>
                      Restore
                    </button>
                  ),
                },
              ]}
            />
          </div>
        ))}
      </div>
      <div className="card span4">
        <span className="eyebrow">BACKUP RESTORES</span>
        <ResourceTable
          items={restores}
          keyFn={(r) => r.metadata.name}
          failed={poll.failed('restores')}
          emptyText={<EmptyHint what="backup restores" hint="Press Restore on a succeeded backup." />}
          columns={[
            { header: 'Name', render: (r) => r.metadata.name },
            { header: 'Backup', render: (r) => r.spec.backupName },
            { header: 'Machine', render: (r) => r.status?.machineName || r.spec.machineName || '-' },
            { header: 'Phase', render: (r) => <span className={badgeClass(r.status?.phase || 'Pending')}>{r.status?.phase || 'Pending'}</span> },
            { header: 'Completed', render: (r) => when(r.status?.completionTime) },
            { header: 'Message', render: (r) => restoreNote(r, targets[targetKey(r)]) },
            {
              header: '',
              render: (r) => (
                <span className="rowactions">
                  {haltButton(r)}
                  {r.status?.phase === 'Failed' && !isViewer() && restoreAgain(r) && (
                    <button onClick={() => restore(r.metadata.namespace || currentNamespace(), r.spec.backupName, backupOf(r))}>Restore again</button>
                  )}
                  {(r.status?.phase === 'Failed' || r.status?.phase === 'Succeeded') && !isViewer() && (
                    <button className="danger" onClick={() => removeRestore(r)}>Delete record</button>
                  )}
                </span>
              ),
            },
          ]}
        />
      </div>
    </div>
  );
}

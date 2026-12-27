// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useState } from 'react';
import { apiJSON, isViewer } from '../api';
import { batchError } from '../lib/partial';
import { forkCountValid } from '../lib/fork';
import { useToast } from './Toast';
import { Field } from './JsonTerminal';
import { Section } from './Tabs';
import { backupNowHelp, backupStartedNote } from '../lib/backup';

// Fork, backup, disk and NIC hotplug from the machine inspector. Each button maps
// onto POST /api/v1/machines/{ns}/{name}/{fork,disks,nics}; the server
// validates with the same model functions kaironctl uses and refuses
// anything the Machine's phase or network mode cannot take.
export default function MachineActions({
  namespace,
  name,
  running,
  forkBlocked = '',
  onChanged,
  part,
  node,
  backupBlock = '',
  control = '',
}: {
  namespace: string;
  name: string;
  running: boolean;
  /** For part 'fork': why the server would refuse it. */
  forkBlocked?: string;
  onChanged?: () => void;
  /** Which block to render: each lives in a different inspector tab. */
  part: 'fork' | 'backup' | 'disks' | 'nics';
  /** For part 'backup': where the backup lands, and why it cannot be taken. */
  node?: string;
  backupBlock?: string;
  /** Why hot-plug cannot work, if it cannot (lib/problems controlBlock). */
  control?: string;
}) {
  const base = `/api/v1/machines/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`;
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const [note, setNote] = useState('');
  const [forkCount, setForkCount] = useState('1');
  const [disk, setDisk] = useState({ name: '', claim: '' });
  const [nic, setNic] = useState({ name: '', bridge: '' });
  const [quiesce, setQuiesce] = useState('auto');

  // requested, when given, stays on screen: the 204 means the change was
  // recorded, not that the node has done it.
  async function act(label: string, fn: () => Promise<unknown>, requested = '') {
    setBusy(true);
    setErr('');
    setNote('');
    try {
      await fn();
      toast(label);
      setNote(requested);
      onChanged?.();
    } catch (e) {
      setErr(batchError(e));
    } finally {
      setBusy(false);
    }
  }

  if (isViewer()) return null;

  const error = err && <p className="msg error" role="alert">{err}</p>;
  const status = note && <p className="help" role="status">{note}</p>;
  const pendingNote = (what: string) =>
    `${what} requested, not attached yet. ${running ? 'Its state is listed above; the node can take a minute.' : 'It is attached once the Machine is Running.'}`;

  async function attachDisk() {
    const { name: d, claim } = disk;
    await act(`Disk ${d} requested`, async () => {
      await apiJSON(`${base}/disks`, 'POST', { action: 'attach', name: d, claim });
      setDisk({ name: '', claim: '' });
    }, pendingNote(`Disk ${d}`));
  }

  async function addNic() {
    const { name: n, bridge } = nic;
    await act(`Interface ${n} requested`, async () => {
      await apiJSON(`${base}/nics`, 'POST', { action: 'add', name: n, bridge });
      setNic({ name: '', bridge: '' });
    }, pendingNote(`Interface ${n}`));
  }

  if (part === 'fork')
    return (
      <Section title="Fork" help="Clone this running Machine, memory and disk state included, into new Machines. Handy for scaling out a warmed-up guest.">
        <div className="opform">
          <Field label="Number of copies">
            <input type="number" min={1} max={32} className="priorityInput" value={forkCount} onChange={(e) => setForkCount(e.target.value)} />
          </Field>
          <button
            disabled={busy || !!forkBlocked || !forkCountValid(forkCount)}
            title={forkBlocked || (forkCountValid(forkCount) ? undefined : 'Enter 1 to 32 copies.')}
            onClick={() => act(`Fork of ${name} requested`, () => apiJSON(`${base}/fork`, 'POST', { count: Number(forkCount) }))}
          >
            Fork
          </button>
        </div>
        {forkBlocked && <p className="help">{forkBlocked}</p>}
        {error}
      </Section>
    );

  if (part === 'backup')
    return (
      <Section title="Back up now" help={`${backupNowHelp(node)} Freezing the guest filesystem first gives a consistent image.`}>
        <div className="opform">
          <Field label="Filesystem freeze">
            <select value={quiesce} onChange={(e) => setQuiesce(e.target.value)}>
              <option value="auto">Freeze if possible</option>
              <option value="required">Freeze required (fail otherwise)</option>
              <option value="never">No freeze (crash-consistent)</option>
            </select>
          </Field>
          <button disabled={busy || !!backupBlock} onClick={() => act(`Backup of ${name} requested`, () => apiJSON(`${base}/backups`, 'POST', { quiesce }), backupStartedNote(node))}>Back up now</button>
        </div>
        {backupBlock && <p className="help">{backupBlock}</p>}
        {status}
        {error}
      </Section>
    );

  if (part === 'disks')
    return (
      <Section title="Hot-attach a disk" help="Ask for a PersistentVolumeClaim to be attached while the Machine runs. Requested disks are listed above with their state.">
        <div className="opform">
          <Field label="Disk name (inside this Machine)">
            <input placeholder="data1" value={disk.name} onChange={(e) => setDisk({ ...disk, name: e.target.value })} />
          </Field>
          <Field label="PersistentVolumeClaim (same namespace)">
            <input placeholder="my-claim" value={disk.claim} onChange={(e) => setDisk({ ...disk, claim: e.target.value })} />
          </Field>
        </div>
        <div className="rowactions left">
          <button disabled={busy || !!control || !disk.name || !disk.claim} onClick={attachDisk}>Attach</button>
        </div>
        {control && <p className="help">{control}</p>}
        {status}
        {error}
      </Section>
    );

  return (
    <Section title="Hot-add a network interface" help="Add a second NIC on a host bridge without a reboot. Not available for user-mode NAT Machines.">
      <div className="opform">
        <Field label="Interface name">
          <input placeholder="eth1" value={nic.name} onChange={(e) => setNic({ ...nic, name: e.target.value })} />
        </Field>
        <Field label="Host bridge on the node">
          <input placeholder="br0" value={nic.bridge} onChange={(e) => setNic({ ...nic, bridge: e.target.value })} />
        </Field>
      </div>
      <div className="rowactions left">
        <button disabled={busy || !!control || !nic.name || !nic.bridge} onClick={addNic}>Add</button>
      </div>
      {control && <p className="help">{control}</p>}
      {status}
      {error}
    </Section>
  );
}

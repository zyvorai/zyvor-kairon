// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useState } from 'react';
import { apiErrorText, apiJSON, isViewer } from '../api';
import { forwardRows, forwardsBlock, PortForwardEntry, portForwardQuestion } from '../lib/forwards';
import { egressSummary, isUserMode } from '../lib/network';
import { cliFor } from '../lib/commands';
import { controlBlock } from '../lib/problems';
import type { Machine } from '../types';
import ActionError from './ActionError';
import CommandHint from './CommandHint';
import { useConfirm } from './Confirm';
import { Field } from './JsonTerminal';
import { Section } from './Tabs';
import { useToast } from './Toast';

// The node port forwards of a user-mode Machine: list, add, remove.
export default function PortForwards({ machine, onChanged }: { machine: Machine; onChanged: () => void }) {
  const ask = useConfirm();
  const toast = useToast();
  const [form, setForm] = useState({ hostPort: '', guestPort: '', protocol: 'tcp' });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const rows = forwardRows(machine);
  if (!isUserMode(machine) && !rows.length) return null;
  const viewer = isViewer();
  const control = controlBlock(machine);
  const block = control || forwardsBlock(machine);
  const hostPort = Number(form.hostPort);
  const guestPort = Number(form.guestPort);
  const valid = [hostPort, guestPort].every((n) => Number.isInteger(n) && n >= 1 && n <= 65535);
  const egress = machine.spec.network?.egress;

  async function send(action: 'add' | 'remove', f: PortForwardEntry) {
    if (!(await ask(portForwardQuestion(action, machine.metadata.name, f)))) return;
    setBusy(true);
    setError('');
    try {
      await apiJSON(`/api/v1/machines/${encodeURIComponent(machine.metadata.namespace || 'default')}/${encodeURIComponent(machine.metadata.name)}/forwards`, 'POST', { action, ...f });
      toast(`Port forward ${action === 'add' ? '' : 'removal '}requested`);
      if (action === 'add') setForm({ hostPort: '', guestPort: '', protocol: 'tcp' });
      onChanged();
    } catch (e) {
      setError(apiErrorText(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Section title="Port forwards" help="A forward opens a port on the node, on all of the node's network interfaces, and sends it to a port in the guest. A running QEMU VM takes a change without a restart; if it stays pending, this node cannot change it on an existing VM and it applies only when the Machine is recreated.">
      {rows.length === 0 && <p className="help">No port forwards.</p>}
      {rows.length > 0 && (
        <ul className="oplist" aria-label="Port forwards">
          {rows.map((r) => (
            <li key={`${r.hostPort}/${r.protocol}/${r.guestPort}`}>
              <code>node :{r.hostPort} → guest {r.guestPort}/{r.protocol}</code>
              <span className="usageHint">{r.state}</span>
              {!viewer && r.requested && (
                <button className="sm" disabled={busy || !!control} onClick={() => send('remove', r)}>Remove</button>
              )}
            </li>
          ))}
        </ul>
      )}
      {!viewer && isUserMode(machine) && (
        <>
          <div className="opform">
            <Field label="Node port">
              <input type="number" min={1} max={65535} value={form.hostPort} placeholder="2222" disabled={!!block} onChange={(e) => setForm({ ...form, hostPort: e.target.value })} />
            </Field>
            <Field label="Guest port">
              <input type="number" min={1} max={65535} value={form.guestPort} placeholder="22" disabled={!!block} onChange={(e) => setForm({ ...form, guestPort: e.target.value })} />
            </Field>
            <Field label="Protocol">
              <select value={form.protocol} disabled={!!block} onChange={(e) => setForm({ ...form, protocol: e.target.value })}>
                <option>tcp</option>
                <option>udp</option>
              </select>
            </Field>
            <button disabled={busy || !!block || !valid} onClick={() => send('add', { hostPort, guestPort, protocol: form.protocol })}>Add forward</button>
          </div>
          <p className="help">Node ports 1-1023 need an administrator.</p>
          <CommandHint
            label="add this forward"
            cli={cliFor({ method: 'POST', path: `/api/v1/machines/${encodeURIComponent(machine.metadata.namespace || 'default')}/${encodeURIComponent(machine.metadata.name)}/forwards`, machine, body: { action: 'add', hostPort, guestPort, protocol: form.protocol } })}
          />
        </>
      )}
      {block && <p className="help">{block}</p>}
      {isUserMode(machine) && (!egress || egressSummary(machine).startsWith('loopback')) && (
        <p className="help">The guest's replies pass its egress policy (now: {egressSummary(machine)}). With a loopback-only policy a forwarded port answers only the node itself.</p>
      )}
      <ActionError error={error} />
    </Section>
  );
}

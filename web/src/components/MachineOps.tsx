// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useState } from 'react';
import { api, apiErrorText, apiJSON, downloadFile, isAdmin } from '../api';
import JsonTerminal, { Field } from './JsonTerminal';
import { Section } from './Tabs';
import { portError, ruleNameError } from '../lib/guestAgent';

interface DiagBundle {
  token: string;
  state: string;
  error?: string;
  size_bytes?: number;
}

interface Capture {
  token: string;
  seconds?: number;
  filter?: string;
  state?: string;
}

// Diagnostics and consistency operations from the machine inspector. Every
// button maps onto an existing /api/v1/machines/{ns}/{name}/... route; the
// server enforces the real gates (admin, namespace, guest agent, phase).
export default function MachineOps({
  namespace,
  name,
  part,
  qga = '',
  agentExec = '',
}: {
  namespace: string;
  name: string;
  part: 'health' | 'consistency' | 'agent' | 'network';
  /** Why qemu-guest-agent controls cannot work on this Machine, if they cannot. */
  qga?: string;
  /** The same for the run-a-command control. */
  agentExec?: string;
}) {
  const base = `/api/v1/machines/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`;
  const admin = isAdmin();
  const [out, setOut] = useState<{ title: string; value?: unknown; error?: string }>();
  const [busy, setBusy] = useState('');
  const [fw, setFw] = useState({ name: '', port: '', protocol: 'tcp' });
  const [cmd, setCmd] = useState('');
  const [cap, setCap] = useState({ seconds: '30', filter: '' });
  const [captures, setCaptures] = useState<Capture[]>([]);
  const [diag, setDiag] = useState({ pcapSeconds: '0', redact: true });
  const [bundle, setBundle] = useState<DiagBundle>();

  async function run(title: string, fn: () => Promise<unknown>) {
    setBusy(title);
    try {
      setOut({ title, value: await fn() });
    } catch (e) {
      setOut({ title, error: apiErrorText(e) });
    } finally {
      setBusy('');
    }
  }
  const get = (title: string, path: string) => run(title, () => api(`${base}/${path}`));
  const post = (title: string, path: string, body: unknown = {}) => run(title, () => apiJSON(`${base}/${path}`, 'POST', body));

  async function listCaptures() {
    await run('capture sessions', async () => {
      const list = await api<Capture[] | { items?: Capture[] }>(`${base}/network-capture`);
      const items = Array.isArray(list) ? list : list.items ?? [];
      setCaptures(items);
      return list;
    });
  }

  async function collectBundle() {
    await run('incident bundle', async () => {
      let job = await apiJSON<DiagBundle>(`${base}/diagnostics`, 'POST', {
        redact: diag.redact,
        pcap_seconds: Number(diag.pcapSeconds) || undefined,
      });
      setBundle(job);
      for (let i = 0; job.state === 'running' && i < 300; i++) {
        await new Promise((r) => setTimeout(r, 2000));
        job = await api<DiagBundle>(`${base}/diagnostics/${encodeURIComponent(job.token)}`);
        setBundle(job);
      }
      return job;
    });
  }

  const nameErr = ruleNameError(fw.name);
  const portErr = portError(fw.port);

  const show = (p: typeof part) => part === p;
  return (
    <>
      {show('health') && (
        <Section title="Health" help="Live readings from the node: memory/CPU pressure, which host CPUs the VM is pinned to, and whether its filesystem is frozen.">
          <div className="rowactions opgrid">
            <button disabled={!!busy} onClick={() => get('pressure (PSI)', 'pressure')}>Pressure</button>
            <button disabled={!!busy} onClick={() => get('cpuset', 'cpuset')}>CPU set</button>
            <button disabled={!!busy} onClick={() => get('frozen state', 'frozen')}>Frozen?</button>
          </div>
        </Section>
      )}

      {show('consistency') && !admin && <p className="help">Freeze and thaw need an administrator account.</p>}
      {show('consistency') && admin && (
        <>
          <Section title="Freeze the guest filesystem" help="Pause guest writes so a backup or snapshot is consistent. Thaw when done; backups do this for you.">
            <div className="rowactions opgrid">
              <button disabled={!!busy} onClick={() => post('freeze', 'freeze')}>Freeze</button>
              <button disabled={!!busy} onClick={() => post('thaw', 'thaw')}>Thaw</button>
              <button disabled={!!busy || !!qga} onClick={() => get('guest fsfreeze', 'qga/fsfreeze-status')}>Freeze status</button>
            </div>
            {qga && <p className="help">Freeze status is unavailable. {qga}</p>}
          </Section>
        </>
      )}

      {show('agent') && admin && (
        <>
          <Section title="Run a command" help="Runs once inside the guest through the guest agent. No SSH or network path needed.">
            <div className="opform">
              <Field label="Command">
                <input value={cmd} disabled={!!agentExec} onChange={(e) => setCmd(e.target.value)} placeholder="uname -a" />
              </Field>
              <button disabled={!!busy || !cmd || !!agentExec} onClick={() => post('agent-exec', 'agent-exec', { command: cmd, timeoutSeconds: 30 })}>
                Run
              </button>
            </div>
            {agentExec && <p className="help">Unavailable. {agentExec}</p>}
          </Section>
          <Section title="Incident bundle" help="Collect logs, config and (optionally) a short packet capture into one archive for support.">
            <div className="opform">
              <Field label="Packet capture seconds (0 = none)">
                <input type="number" value={diag.pcapSeconds} onChange={(e) => setDiag({ ...diag, pcapSeconds: e.target.value })} />
              </Field>
              <label className="check">
                <input type="checkbox" checked={diag.redact} onChange={(e) => setDiag({ ...diag, redact: e.target.checked })} /> Redact secrets
              </label>
              <button disabled={!!busy} onClick={collectBundle}>Collect</button>
              {bundle?.state === 'done' && (
                <button
                  className="sm"
                  onClick={() =>
                    downloadFile(`${base}/diagnostics/${encodeURIComponent(bundle.token)}/bundle`, `${name}-incident.tar.gz`).catch((e) =>
                      setOut({ title: 'download', error: apiErrorText(e) }),
                    )
                  }
                >
                  Download .tar.gz
                </button>
              )}
            </div>
          </Section>
        </>
      )}

      {show('network') && admin && (
        <Section title="Guest firewall" help="Open or close a port on a Windows guest's own firewall (PowerShell, run through the guest agent). This is separate from node port forwards and network policies.">
          {qga && <p className="help">Unavailable. {qga}</p>}
          <fieldset className="plainfieldset" disabled={!!qga}>
            <div className="opform">
              <Field label="Rule name">
                <input value={fw.name} onChange={(e) => setFw({ ...fw, name: e.target.value })} placeholder="web" aria-invalid={!!nameErr} />
              </Field>
              <Field label="Port">
                <input type="number" min={1} max={65535} value={fw.port} onChange={(e) => setFw({ ...fw, port: e.target.value })} placeholder="443" aria-invalid={!!portErr} />
              </Field>
              <Field label="Protocol">
                <select value={fw.protocol} onChange={(e) => setFw({ ...fw, protocol: e.target.value })}>
                  <option>tcp</option>
                  <option>udp</option>
                </select>
              </Field>
            </div>
            {nameErr && <p className="msg error" role="alert">{nameErr}</p>}
            {portErr && <p className="msg error" role="alert">{portErr}</p>}
            <div className="rowactions left">
              <button disabled={!!busy || !fw.name || !fw.port || !!nameErr || !!portErr} onClick={() => post('firewall open', 'qga/firewall/open', { name: fw.name, port: Number(fw.port), protocol: fw.protocol })}>
                Open
              </button>
              <button disabled={!!busy || !fw.name || !!nameErr} onClick={() => post('firewall close', 'qga/firewall/close', { name: fw.name })}>
                Close
              </button>
            </div>
          </fieldset>
        </Section>
      )}

      {show('network') && (
        <Section title="Packet capture" help="Record traffic on the VM's interface for a few seconds, then download the .pcap for Wireshark. Sessions expire after 15 minutes.">
          <div className="opform">
            <Field label="Seconds">
              <input type="number" value={cap.seconds} onChange={(e) => setCap({ ...cap, seconds: e.target.value })} />
            </Field>
            <Field label="Filter (BPF, optional)">
              <input value={cap.filter} onChange={(e) => setCap({ ...cap, filter: e.target.value })} placeholder="tcp port 443" />
            </Field>
          </div>
          <div className="rowactions left">
            <button
              disabled={!!busy}
              onClick={() =>
                post('capture started', 'network-capture', {
                  token: crypto.randomUUID(),
                  namespace,
                  machine: name,
                  seconds: Number(cap.seconds) || 30,
                  filter: cap.filter || undefined,
                  expiresAt: new Date(Date.now() + 15 * 60_000).toISOString(),
                })
              }
            >
              Start capture
            </button>
            <button disabled={!!busy} onClick={listCaptures}>List captures</button>
          </div>
          {captures.length > 0 && (
            <ul className="oplist">
              {captures.map((c) => (
                <li key={c.token}>
                  <code>{c.token.slice(0, 8)}</code> {c.state ?? ''}
                  <button
                    className="sm"
                    onClick={() => downloadFile(`${base}/network-capture/${encodeURIComponent(c.token)}`, `${c.token}.pcap`).catch((e) => setOut({ title: 'download', error: apiErrorText(e) }))}
                  >
                    Download .pcap
                  </button>
                </li>
              ))}
            </ul>
          )}
        </Section>
      )}
      {busy && <p className="usageHint">Running {busy}…</p>}
      <JsonTerminal title={out?.title ?? ''} value={out?.value} error={out?.error} />
    </>
  );
}

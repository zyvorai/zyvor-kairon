// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState, type ReactNode } from 'react';
import { X } from 'lucide-react';
import { api } from '../api';
import { friendlyError } from '../lib/errors';
import { DropRow, FlowRow, parseDrops, parseFlows, parseStats, processBadge, StatsSummary } from '../lib/network';

type Tab = 'status' | 'flows' | 'drops' | 'attributed' | 'effective';

function pretty(data: unknown): string {
  try {
    return JSON.stringify(data, null, 2);
  } catch {
    return String(data);
  }
}

function Table<T extends object>({ columns, rows }: { columns: { key: keyof T & string; label: string }[]; rows: T[] }) {
  return (
    <div className="table-wrap" style={{ flex: 1, overflow: 'auto', padding: 16 }}>
      <table className="datatable">
        <thead>
          <tr>
            {columns.map((c) => (
              <th key={c.key}>{c.label}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row, i) => (
            <tr key={i}>
              {columns.map((c) => (
                <td key={c.key}>{String(row[c.key] ?? '-')}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function flowColumns(rows: FlowRow[]): { key: keyof FlowRow & string; label: string }[] {
  const cols: { key: keyof FlowRow & string; label: string }[] = [
    { key: 'proto', label: 'Proto' },
    { key: 'src', label: 'Src' },
    { key: 'dst', label: 'Dst' },
    { key: 'packets', label: 'Packets' },
    { key: 'bytes', label: 'Bytes' },
  ];
  if (rows.some((r) => r.rtt !== '-')) cols.push({ key: 'rtt', label: 'RTT' });
  if (rows.some((r) => r.process !== '-')) cols.push({ key: 'process', label: 'Process' });
  if (rows.some((r) => r.hostProcess !== '-')) cols.push({ key: 'hostProcess', label: 'Host' });
  if (rows.some((r) => r.reason !== '-')) cols.push({ key: 'reason', label: 'Reason' });
  return cols;
}

function dropColumns(rows: DropRow[]): { key: keyof DropRow & string; label: string }[] {
  const cols: { key: keyof DropRow & string; label: string }[] = [
    { key: 'reason', label: 'Reason' },
    { key: 'policy', label: 'Policy' },
    { key: 'src', label: 'Src' },
    { key: 'dst', label: 'Dst' },
    { key: 'packets', label: 'Packets' },
  ];
  if (rows.some((r) => r.process !== '-')) cols.push({ key: 'process', label: 'Process' });
  if (rows.some((r) => r.rtt !== '-')) cols.push({ key: 'rtt', label: 'RTT' });
  return cols;
}

function StatsCard({ s }: { s: StatsSummary }) {
  const counters: [string, number][] = s.verdicts
    ? [
        ['allowed packets', s.verdicts.allowedPackets],
        ['allowed bytes', s.verdicts.allowedBytes],
        ['dropped packets', s.dropped],
        ['dropped bytes', s.verdicts.droppedBytes],
      ]
    : [
        ['rx packets', s.rxPackets],
        ['tx packets', s.txPackets],
        ['rx bytes', s.rxBytes],
        ['tx bytes', s.txBytes],
        ['dropped', s.dropped],
      ];
  return (
    <div className="healthgrid" style={{ padding: 16 }}>
      {counters.map(([label, value]) => (
        <div className="healthcard" key={label}>
          <strong>{value}</strong>
          <span className="healthcount">{label}</span>
        </div>
      ))}
      {s.flows ? (
        <div className="healthcard">
          <strong>{s.flows}</strong>
          <span className="healthcount">flows</span>
        </div>
      ) : null}
      {s.rtt !== '-' ? (
        <div className="healthcard">
          <strong>{s.rtt}</strong>
          <span className="healthcount">{s.minRtt !== '-' ? `rtt (min ${s.minRtt})` : 'rtt'}</span>
        </div>
      ) : null}
    </div>
  );
}

// NetworkPanel surfaces FluxVM eBPF dataplane observability for one
// Machine -- the dashboard counterpart to `kaironctl network
// flows|drop-reasons|stats|effective`. Same uiapi relay as diagnostics
// (console token required). Process and RTT columns appear when FluxVM
// or PacketWolf supplies them on the payload.
export default function NetworkPanel({
  namespace,
  name,
  onClose,
}: {
  namespace: string;
  name: string;
  onClose: () => void;
}) {
  const [tab, setTab] = useState<Tab>('status');
  const [data, setData] = useState<unknown>(null);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      setBusy(true);
      setErr('');
      setData(null);
      const base = `/api/v1/machines/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`;
      try {
        let path = `${base}/network-stats`;
        if (tab === 'flows') path = `${base}/network-flows?limit=25`;
        else if (tab === 'drops') path = `${base}/network-drop-reasons?limit=25`;
        else if (tab === 'attributed') path = `${base}/network-drops?limit=25`;
        else if (tab === 'effective') path = `${base}/network-effective`;
        const body = await api<unknown>(path);
        if (!cancelled) setData(body);
      } catch (e) {
        if (!cancelled) setErr(friendlyError(e));
      } finally {
        if (!cancelled) setBusy(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [namespace, name, tab]);

  let table: ReactNode = null;
  let badge: ReturnType<typeof processBadge>;
  if (!busy && !err && data != null) {
    if (tab === 'status') {
      const stats = parseStats(data);
      if (stats) table = <StatsCard s={stats} />;
    } else if (tab === 'flows') {
      const rows = parseFlows(data);
      badge = rows ? processBadge(rows) : undefined;
      if (rows && rows.length === 0) table = <p style={{ padding: 16 }}>No flows.</p>;
      else if (rows) table = <Table columns={flowColumns(rows)} rows={rows} />;
    } else if (tab === 'attributed') {
      const rows = parseDrops(data);
      badge = rows ? processBadge(rows) : undefined;
      if (rows && rows.length === 0) table = <p style={{ padding: 16 }}>No drops.</p>;
      else if (rows) table = <Table columns={dropColumns(rows)} rows={rows} />;
    }
  }

  return (
    <div className="consoleOverlay">
      <div className="consoleBar">
        <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8 }}>
          Network &middot; <strong>{name}</strong>
          {badge ? (
            <span
              className={badge.kind === 'mixed' ? 'badge badge-progress' : 'badge badge-ok'}
              title="Process attribution from FluxVM or PacketWolf (guest vs host)"
            >
              {badge.label}
            </span>
          ) : null}
        </span>
        <div className="rowactions" style={{ marginLeft: 'auto' }}>
          {(
            [
              ['status', 'Stats'],
              ['flows', 'Flows'],
              ['drops', 'Drops'],
              ['attributed', 'Attributed'],
              ['effective', 'Effective'],
            ] as const
          ).map(([id, label]) => (
            <button key={id} className={tab === id ? 'primary' : undefined} onClick={() => setTab(id)} disabled={busy}>
              {label}
            </button>
          ))}
        </div>
        <button className="linklike" onClick={onClose} aria-label="Close network panel">
          <X size={20} />
        </button>
      </div>
      {err ? (
        <pre className="execStream" style={{ flex: 1, margin: 0, color: 'var(--danger, #c44)' }}>
          {err}
        </pre>
      ) : busy ? (
        <pre className="execStream" style={{ flex: 1, margin: 0, borderRadius: 0, maxHeight: 'none', overflow: 'auto' }}>
          Loading…
        </pre>
      ) : (
        <>
          {table}
          <pre className="execStream" style={{ flex: table ? '0 0 auto' : 1, margin: 0, borderRadius: 0, maxHeight: table ? 240 : 'none', overflow: 'auto' }}>
            {pretty(data) || '(empty)'}
          </pre>
        </>
      )}
    </div>
  );
}

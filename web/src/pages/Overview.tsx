// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api, downloadFile, apiErrorText } from '../api';
import { friendlyError } from '../lib/errors';
import { NodeUsage, Overview as OverviewData } from '../types';
import { formatBytes } from '../lib/phase';
import { staleNote } from '../lib/freshness';
import { Kpi, KpiStrip, Reveal, useSeries } from '../components/ui';
import { usageLabel, vmCPUTotal } from '../lib/usage';
import { currentNamespace } from '../lib/namespace';
import InsightsStrip from '../components/InsightsStrip';
import EmptyHint from '../components/EmptyHint';
import { HOST_MEMORY_NOTE } from '../lib/hostMemory';

function phaseTone(phase: string): string {
  if (phase === 'Running' || phase === 'Succeeded') return 'ok';
  if (phase === 'Failed' || phase === 'Error' || phase === 'NeedsRecovery' || phase === 'Blocked') return 'bad';
  if (phase === 'Paused' || phase === 'Pending' || phase === 'Unknown') return 'warn';
  return '';
}

export default function Overview() {
  const [data, setData] = useState<OverviewData | null>(null);
  const [dataAt, setDataAt] = useState<number>();
  const [msg, setMsg] = useState('');
  // null until the first answer: unknown, not "no usage".
  const [usage, setUsage] = useState<NodeUsage[] | null>(null);
  const [usageAt, setUsageAt] = useState<number>();
  const [usageError, setUsageError] = useState('');
  const [now, setNow] = useState(Date.now());

  useEffect(() => {
    let cancelled = false;
    const refresh = () => {
      setNow(Date.now());
      api<OverviewData>('/api/v1/overview')
        .then((d) => {
          if (cancelled) return;
          setData(d);
          setDataAt(Date.now());
          setNow(Date.now());
          setMsg('');
        })
        .catch((e) => !cancelled && setMsg(friendlyError(e)));
      api<NodeUsage[]>('/api/v1/nodes/usage')
        .then((u) => {
          if (cancelled) return;
          setUsage(u ?? []);
          setUsageAt(Date.now());
          setUsageError('');
        })
        .catch((e) => !cancelled && setUsageError(friendlyError(e)));
    };
    refresh();
    const t = setInterval(refresh, 5000);
    return () => {
      cancelled = true;
      clearInterval(t);
    };
  }, []);

  const running = data?.machines.byPhase['Running'] ?? 0;
  const cpuTotal = usage ? vmCPUTotal(usage) : undefined;
  const reporting = (usage ?? []).filter((u) => u.reporting > 0);
  const memTotal = reporting.reduce((a, u) => a + u.memoryBytes, 0);
  const dataNote = staleNote(dataAt, msg, now);
  const usageNote = staleNote(usageAt, usageError, now);
  const runningSeries = useSeries(data ? running : undefined);
  const machineSeries = useSeries(data?.machines.total);
  const cpuSeries = useSeries(cpuTotal);

  if (msg && !data) return <p className="msg error">{msg}</p>;
  if (!data) return <p className="msg">Loading...</p>;

  const total = data.machines.total || 1;
  const phases = Object.entries(data.machines.byPhase).sort((a, b) => b[1] - a[1]);

  return (
    <div>
      <div className="rowactions" style={{ justifyContent: 'flex-end', marginBottom: 8 }}>
        <button
          className="sm"
          onClick={() => downloadFile(`/api/v1/usage.csv?namespace=${encodeURIComponent(currentNamespace())}`, 'kairon-usage.csv').catch((e) => alert(apiErrorText(e)))}
        >
          Download usage CSV
        </button>
      </div>
      {dataNote && <p role="status" className="msg error">{dataNote}</p>}
      <InsightsStrip />
      <KpiStrip>
        <Kpi label="Machines" value={data.machines.total} sub={`${running} running`} series={machineSeries} />
        <Kpi label="Running" value={running} sub={data.machines.total ? `${Math.round((running / data.machines.total) * 100)}% of fleet` : 'none yet'} series={runningSeries} />
        <Kpi
          label="Nodes"
          value={data.nodes ?? 'unknown'}
          sub={data.nodes === null ? 'not visible to your account' : reporting.length ? `${formatBytes(memTotal)} host memory for VMs` : 'host memory unknown'}
        />
        <Kpi
          label="Active migrations"
          value={data.migrations.active}
          sub={`${data.migrations.total} total`}
          bad={data.migrations.needsRecovery > 0}
        />
        <Kpi label="VM CPU" value={cpuTotal === undefined ? 'unknown' : `${cpuTotal.toFixed(0)}%`} sub={usageNote || 'summed over VMs, not node load'} series={cpuSeries} />
      </KpiStrip>

      {data.migrations.needsRecovery > 0 && (
        <div className="tile warning-tile" style={{ marginBottom: 16 }}>
          <b>{data.migrations.needsRecovery}</b>
          <span>
            migration{data.migrations.needsRecovery === 1 ? '' : 's'} NeedsRecovery -- stopped by design, waiting on an operator. See Lifecycle &rsaquo; Migrations.
          </span>
        </div>
      )}

      <Reveal>
        <div className="grid">
          <div className="card span2" data-tone="violet">
            <span className="eyebrow">Machines by phase</span>
            <div className="fleet-hero" style={{ marginTop: 14 }}>
              <div className="phase-bars">
                {phases.length === 0 && <p><EmptyHint what="machines" hint="Create one from the Machines page." /></p>}
                {phases.map(([phase, count]) => (
                  <div className="phase-bar" key={phase}>
                    <span>{phase}</span>
                    <span className="track">
                      <i className={phaseTone(phase)} style={{ width: `${(count / total) * 100}%` }} />
                    </span>
                    <b>{count}</b>
                  </div>
                ))}
              </div>
            </div>
          </div>

          <div className="card span2" data-tone="sky">
            <span className="eyebrow">Node usage</span>
            <div className="phase-bars" style={{ marginTop: 14 }}>
              {usageNote && <p role="status" className="msg error">{usageNote}</p>}
              {usage === null && !usageNote && <p className="usageHint">Loading...</p>}
              {usage?.length === 0 && !usageNote && <p><EmptyHint what="node usage reported" namespaced={false} hint="Usage is rolled up from running Machines." /></p>}
              {usage?.map((u) => (
                <div className="phase-bar" key={u.node} style={{ gridTemplateColumns: '1fr 90px 90px' }}>
                  <span>
                    <b>{usageLabel(u.node)}</b> <span className="usageHint">{u.machines} machine{u.machines === 1 ? '' : 's'}</span>
                  </span>
                  <span className="usageHint">VM CPU {u.reporting > 0 ? `${u.cpuPercent.toFixed(0)}%` : 'unknown'}</span>
                  <span className="usageHint" title={HOST_MEMORY_NOTE}>host {u.reporting > 0 ? formatBytes(u.memoryBytes) : 'unknown'}</span>
                </div>
              ))}
            </div>
          </div>
        </div>
      </Reveal>
    </div>
  );
}

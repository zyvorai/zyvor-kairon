// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api } from '../api';
import { useLoadError } from '../lib/loadErrors';
import { badgeClass } from '../lib/phase';
import { relativeTime } from '../lib/timeline';
import ResourceTable from '../components/ResourceTable';
import EmptyHint from '../components/EmptyHint';
import CopyButton from '../components/CopyButton';

export interface PodRow {
  namespace: string;
  name: string;
  phase: string;
  node?: string;
  ip?: string;
  ready: boolean;
  restarts: number;
  startTime?: string;
  component?: string;
}

interface ComponentHealth {
  component: string;
  pods: number;
  ready: number;
  restarts: number;
  healthy: boolean;
}

export function podCommands(p: PodRow): { logs: string; restart: string } {
  const restart =
    p.component?.endsWith('-node') ? `daemonset/${p.component}` : p.component ? `deployment/${p.component}` : '';
  return {
    logs: `kubectl logs -n ${p.namespace} ${p.name} --tail=200`,
    restart: restart ? `kubectl rollout restart -n ${p.namespace} ${restart}` : `kubectl delete pod -n ${p.namespace} ${p.name}`,
  };
}

export function podStatus(p: PodRow): string {
  if (p.phase !== 'Running') return p.phase || 'Unknown';
  return p.ready ? 'Running' : 'NotReady';
}

// System is Kairon's own control-plane and node-agent pods, with an option
// to widen to every pod the caller may see: the dashboard form of
// `kaironctl doctor`'s workload checks.
export default function System() {
  const [health, setHealth] = useState<ComponentHealth[]>([]);
  const [pods, setPods] = useState<PodRow[]>([]);
  const [all, setAll] = useState(false);
  // Kept apart, so one list loading does not hide that the other failed.
  const poll = useLoadError();

  useEffect(() => {
    let live = true;
    const load = () => {
      api<ComponentHealth[]>('/api/v1/health').then((r) => live && (setHealth(r ?? []), poll.ok('health'))).catch((e) => live && poll.fail(e, 'health'));
      api<PodRow[]>(`/api/v1/pods${all ? '?scope=all' : ''}`)
        .then((r) => live && (setPods(r ?? []), poll.ok('pods')))
        .catch((e) => live && poll.fail(e, 'pods'));
    };
    load();
    const t = setInterval(load, 10000);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, [all]);

  return (
    <div className="grid">
      <div className="card span4">
        <span className="eyebrow">COMPONENTS</span>
        {poll.error && <p role="alert" className="msg error">{poll.error}</p>}
        {health.length === 0 && !poll.failed('health') && <EmptyHint what="Kairon components" namespaced={false} hint="No pods labelled app.kubernetes.io/name=kairon-* were found." />}
        <div className="healthgrid">
          {health.map((h) => (
            <div key={h.component} className={'healthcard ' + (h.healthy ? 'ok' : 'bad')}>
              <strong>{h.component}</strong>
              <span className="healthcount">{h.ready}/{h.pods} ready</span>
              {h.restarts > 0 && <span className="usageHint">{h.restarts} restarts</span>}
            </div>
          ))}
        </div>
      </div>
      <div className="card span4">
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
          <span className="eyebrow">PODS</span>
          <span className="help">Logs and restarts are not available here: the dashboard may only list pods. Copy the kubectl command instead.</span>
          <label className="usageHint">
            <input type="checkbox" checked={all} onChange={(e) => setAll(e.target.checked)} /> Show all pods
          </label>
        </div>
        <ResourceTable
          failed={poll.failed('pods')}
          items={pods}
          keyFn={(p) => `${p.namespace}/${p.name}`}
          emptyText={<EmptyHint what="pods" namespaced={false} hint="Pod listing needs the kairon-ui ClusterRole's pods get/list rule." />}
          columns={[
            { header: 'Name', render: (p) => p.name },
            { header: 'Namespace', render: (p) => p.namespace },
            { header: 'Component', render: (p) => p.component ?? '-' },
            { header: 'Status', render: (p) => <span className={badgeClass(podStatus(p))}>{podStatus(p)}</span> },
            { header: 'Restarts', render: (p) => p.restarts },
            { header: 'Node', render: (p) => p.node ?? '-' },
            { header: 'IP', render: (p) => p.ip ?? '-' },
            { header: 'Age', render: (p) => (p.startTime ? relativeTime(p.startTime).replace(' ago', '') : '-') },
            {
              header: 'Commands',
              render: (p) => (
                <span className="rowactions">
                  <span>Logs</span> <CopyButton value={podCommands(p).logs} label={`Copy log command for ${p.name}`} />
                  {p.component && (
                    <>
                      <span>Restart</span> <CopyButton value={podCommands(p).restart} label={`Copy restart command for ${p.name}`} />
                    </>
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

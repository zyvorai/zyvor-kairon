// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import NotInDashboard from '../components/NotInDashboard';
import { useEffect, useState } from 'react';
import { api } from '../api';
import { friendlyError } from '../lib/errors';
import { MigrationPolicy } from '../types';
import ResourceTable from '../components/ResourceTable';
import EmptyHint from '../components/EmptyHint';

function formatSelector(selector: Record<string, string>): string {
  const entries = Object.entries(selector || {});
  if (entries.length === 0) return '-';
  return entries.map(([k, v]) => `${k}=${v}`).join(', ');
}

function adaptiveRemedies(p: MigrationPolicy): string {
  if (p.spec.strategy !== 'adaptive') return '-';
  const parts: string[] = [];
  if (p.spec.autoConverge?.enabled) parts.push('auto-converge');
  if (p.spec.postCopy?.enabled) parts.push(p.spec.postCopy.triggerAfter ? `post-copy after ${p.spec.postCopy.triggerAfter}` : 'post-copy');
  if (p.spec.compression && p.spec.compression.algorithm !== 'none') parts.push(p.spec.compression.algorithm);
  return parts.length ? parts.join(', ') : 'relax downtime only';
}

export default function MigrationPolicies() {
  const [items, setItems] = useState<MigrationPolicy[]>([]);
  const [msg, setMsg] = useState('');
  const [loaded, setLoaded] = useState(false);

  const refresh = () =>
    api<MigrationPolicy[]>('/api/v1/migration-policies').then((r) => (setItems(r ?? []), setLoaded(true), setMsg(''))).catch((e) => (setMsg(friendlyError(e)), setLoaded(true)));

  useEffect(() => {
    refresh();
    const t = setInterval(refresh, 5000);
    return () => clearInterval(t);
  }, []);

  return (
    <div className="grid">
      <div className="card span4">
        <span className="eyebrow">MIGRATION POLICIES</span>
        {msg && <p className="msg error">{msg}</p>}
        <ResourceTable
          loading={!loaded}
          failed={!!msg}
          items={items}
          keyFn={(p) => p.metadata.name}
          emptyText={<EmptyHint what="migration policies" hint="Create a policy with kubectl or kaironctl, using the YAML shown below." />}
          columns={[
            { header: 'Name', render: (p) => p.metadata.name },
            { header: 'Selector', render: (p) => formatSelector(p.spec.selector) },
            { header: 'Strategy', render: (p) => (p.spec.strategy === 'adaptive' ? 'adaptive (experimental)' : 'static') },
            { header: 'Bandwidth (Mbps)', render: (p) => (p.spec.bandwidth?.maxMbps ?? p.spec.bandwidthMbps ?? '-') + (p.spec.bandwidth?.adaptive ? ' adaptive' : '') },
            { header: 'Max downtime (ms)', render: (p) => p.spec.maxDowntimeMs ?? '-' },
            { header: 'Remedies', render: (p) => adaptiveRemedies(p) },
            { header: 'Max concurrent', render: (p) => (p.spec.maxConcurrent ? p.spec.maxConcurrent : 'unlimited') },
            { header: 'Active migrations', render: (p) => p.status?.activeMigrations ?? 0 },
          ]}
        />
        <NotInDashboard open={loaded && !msg && items.length === 0} what="Migration policies" why="The dashboard may only read them." yaml={'apiVersion: kairon.zyvor.dev/v1\nkind: MigrationPolicy\nmetadata:\n  name: web-tier\n  namespace: default\nspec:\n  selector:\n    tier: web\n  bandwidthMbps: 500\n  maxConcurrent: 2'} />
      </div>
    </div>
  );
}

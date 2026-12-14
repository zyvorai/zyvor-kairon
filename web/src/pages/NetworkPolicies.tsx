// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import NotInDashboard from '../components/NotInDashboard';
import { useEffect, useState } from 'react';
import { api } from '../api';
import { friendlyError } from '../lib/errors';
import { MachineNetworkPolicy } from '../types';
import ResourceTable from '../components/ResourceTable';
import EmptyHint from '../components/EmptyHint';

function formatSelector(selector?: Record<string, string>): string {
  const entries = Object.entries(selector || {});
  if (entries.length === 0) return '-';
  return entries.map(([k, v]) => `${k}=${v}`).join(', ');
}

function formatTarget(p: MachineNetworkPolicy): string {
  if (p.spec.machineName) return p.spec.machineName;
  return formatSelector(p.spec.selector);
}

export default function NetworkPolicies() {
  const [items, setItems] = useState<MachineNetworkPolicy[]>([]);
  const [msg, setMsg] = useState('');
  const [loaded, setLoaded] = useState(false);

  const refresh = () =>
    api<MachineNetworkPolicy[]>('/api/v1/network-policies').then((r) => (setItems(r ?? []), setLoaded(true), setMsg(''))).catch((e) => (setMsg(friendlyError(e)), setLoaded(true)));

  useEffect(() => {
    refresh();
    const t = setInterval(refresh, 5000);
    return () => clearInterval(t);
  }, []);

  return (
    <div className="grid">
      <div className="card span4">
        <span className="eyebrow">NETWORK POLICIES</span>
        {msg && <p className="msg error">{msg}</p>}
        <ResourceTable
          loading={!loaded}
          failed={!!msg}
          items={items}
          keyFn={(p) => p.metadata.name}
          emptyText={<EmptyHint what="network policies" hint="A policy limits what traffic a Machine may send; create one with kubectl or kaironctl, using the YAML shown below." />}
          columns={[
            { header: 'Name', render: (p) => p.metadata.name },
            { header: 'Target', render: (p) => formatTarget(p) },
            { header: 'Default allow', render: (p) => (p.spec.policy.defaultAllow ? 'yes' : 'no') },
            { header: 'Phase', render: (p) => p.status?.phase ?? '-' },
            { header: 'Synced', render: (p) => (p.status?.effectiveSynced ? 'yes' : 'no') },
          ]}
        />
        <NotInDashboard open={loaded && !msg && items.length === 0} what="Network policies" why="They decide what traffic VMs may send, so the dashboard may only read them." yaml={'apiVersion: kairon.zyvor.dev/v1\nkind: MachineNetworkPolicy\nmetadata:\n  name: egress-443\n  namespace: default\nspec:\n  machineName: web\n  policy:\n    defaultAllow: false\n    allowPorts: [tcp/443]'} />
      </div>
    </div>
  );
}

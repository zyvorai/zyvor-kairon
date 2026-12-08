// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import NotInDashboard from '../components/NotInDashboard';
import { useEffect, useState } from 'react';
import { api } from '../api';
import { friendlyError } from '../lib/errors';
import { NetworkSecurityGroup } from '../types';
import ResourceTable from '../components/ResourceTable';
import EmptyHint from '../components/EmptyHint';

export default function SecurityGroups() {
  const [items, setItems] = useState<NetworkSecurityGroup[]>([]);
  const [msg, setMsg] = useState('');
  const [loaded, setLoaded] = useState(false);

  const refresh = () =>
    api<NetworkSecurityGroup[]>('/api/v1/security-groups').then((r) => (setItems(r ?? []), setLoaded(true), setMsg(''))).catch((e) => (setMsg(friendlyError(e)), setLoaded(true)));

  useEffect(() => {
    refresh();
    const t = setInterval(refresh, 5000);
    return () => clearInterval(t);
  }, []);

  return (
    <div className="grid">
      <div className="card span4">
        <span className="eyebrow">SECURITY GROUPS</span>
        {msg && <p className="msg error">{msg}</p>}
        <ResourceTable
          loading={!loaded}
          failed={!!msg}
          items={items}
          keyFn={(g) => g.metadata.name}
          emptyText={<EmptyHint what="security groups" />}
          columns={[
            { header: 'Name', render: (g) => g.metadata.name },
            { header: 'Group name', render: (g) => g.spec.groupName || g.metadata.name },
            { header: 'Priority', render: (g) => g.spec.priority ?? '-' },
            { header: 'Default allow', render: (g) => (g.spec.policy.defaultAllow ? 'yes' : 'no') },
            { header: 'Phase', render: (g) => g.status?.phase ?? '-' },
            { header: 'Applied on', render: (g) => g.status?.appliedOn ?? '-' },
          ]}
        />
        <NotInDashboard open={loaded && !msg && items.length === 0} what="Security groups" why="They decide what traffic VMs may send, so the dashboard may only read them." yaml={'apiVersion: kairon.zyvor.dev/v1\nkind: NetworkSecurityGroup\nmetadata:\n  name: frontend\n  namespace: default\nspec:\n  groupName: frontend\n  labels: [tier=frontend]\n  policy:\n    defaultAllow: false\n    allowPorts: [tcp/443, udp/53]'} />
      </div>
    </div>
  );
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import NotInDashboard from '../components/NotInDashboard';
import { useEffect, useState } from 'react';
import { api } from '../api';
import { friendlyError } from '../lib/errors';
import { badgeClass } from '../lib/phase';
import { quotaInvalid } from '../lib/quota';
import { MachineQuota } from '../types';
import ResourceTable from '../components/ResourceTable';
import EmptyHint from '../components/EmptyHint';

export default function Quotas() {
  const [items, setItems] = useState<MachineQuota[]>([]);
  const [msg, setMsg] = useState('');
  const [loaded, setLoaded] = useState(false);

  const refresh = () => api<MachineQuota[]>('/api/v1/quotas').then((r) => (setItems(r ?? []), setLoaded(true), setMsg(''))).catch((e) => (setMsg(friendlyError(e)), setLoaded(true)));

  useEffect(() => {
    refresh();
    const t = setInterval(refresh, 5000);
    return () => clearInterval(t);
  }, []);

  return (
    <div className="grid">
      <div className="card span4">
        <span className="eyebrow">MACHINE QUOTAS</span>
        {msg && <p className="msg error">{msg}</p>}
        <ResourceTable
          loading={!loaded}
          failed={!!msg}
          items={items}
          keyFn={(q) => q.metadata.name}
          emptyText={<EmptyHint what="MachineQuotas" hint="Quotas cap CPU, memory and Machine count per namespace; create one with kubectl or kaironctl, using the YAML shown below." />}
          columns={[
            {
              header: 'Name',
              render: (q) => {
                // The controller ignores a quota it cannot read.
                const invalid = quotaInvalid(q);
                if (!invalid) return q.metadata.name;
                return (
                  <>
                    {q.metadata.name} <span className={badgeClass('Failed')}>Not enforced</span>
                    <div className="snapshot-note warn">{invalid}</div>
                  </>
                );
              },
            },
            { header: 'Max machines', render: (q) => q.spec.maxMachines ?? '-' },
            { header: 'Max total CPU', render: (q) => q.spec.maxTotalCpu || '-' },
            { header: 'Max total memory', render: (q) => q.spec.maxTotalMemory || '-' },
            { header: 'Used machines', render: (q) => q.status?.usedMachines ?? 0 },
            { header: 'Used CPU cores', render: (q) => q.status?.usedTotalCpuCores ?? 0 },
            { header: 'Used memory (MiB)', render: (q) => q.status?.usedTotalMemoryMiB ?? 0 },
          ]}
        />
        <NotInDashboard open={loaded && !msg && items.length === 0} what="Quotas" why="A quota limits what users of a namespace may run, so the dashboard is deliberately not allowed to write it: otherwise an operator could raise their own limit." yaml={'apiVersion: kairon.zyvor.dev/v1\nkind: MachineQuota\nmetadata:\n  name: team-limit\n  namespace: default\nspec:\n  maxMachines: 10\n  maxTotalCpu: "32"\n  maxTotalMemory: 64Gi'} />
      </div>
    </div>
  );
}

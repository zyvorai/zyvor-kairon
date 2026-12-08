// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import NotInDashboard from '../components/NotInDashboard';
import { useEffect, useState } from 'react';
import { api } from '../api';
import { badgeClass } from '../lib/phase';
import ResourceTable from '../components/ResourceTable';
import EmptyHint from '../components/EmptyHint';
import { useLoadError } from '../lib/loadErrors';

interface Meta {
  name: string;
  namespace?: string;
}
interface Pool {
  metadata: Meta;
  spec: { replicas: number; warmPowerState?: string };
  status?: { replicas?: number; readyReplicas?: number; claimed?: number; message?: string };
}
interface Claim {
  metadata: Meta;
  spec: { poolName: string; reclaimPolicy?: string; ttlSeconds?: number };
  status?: {
    phase?: string;
    machineName?: string;
    bindMillis?: number;
    message?: string;
    usage?: { activeSeconds?: number; suspendedSeconds?: number; vcpuSeconds?: number };
  };
}

function seconds(s?: number): string {
  if (!s) return '-';
  if (s < 120) return `${s}s`;
  if (s < 7200) return `${Math.round(s / 60)}m`;
  return `${(s / 3600).toFixed(1)}h`;
}

// Pools shows MachinePools (warm VM capacity) and the MachineClaims bound to
// them. Read-only: kairon-ui may not write either.
export default function Pools() {
  const [pools, setPools] = useState<Pool[]>([]);
  const [claims, setClaims] = useState<Claim[]>([]);
  const load = useLoadError();

  useEffect(() => {
    const poll = () => {
      api<Pool[]>('/api/v1/machinepools').then((r) => (setPools(r ?? []), load.ok('pools'))).catch((e) => load.fail(e, 'pools'));
      api<Claim[]>('/api/v1/machineclaims').then((r) => (setClaims(r ?? []), load.ok('claims'))).catch((e) => load.fail(e, 'claims'));
    };
    poll();
    const t = setInterval(poll, 5000);
    return () => clearInterval(t);
  }, []);

  return (
    <div className="grid">
      <div className="card span4">
        <span className="eyebrow">MACHINE POOLS</span>
        {load.error && <p role="alert" className="msg error">{load.error}</p>}
        <ResourceTable
          items={pools}
          keyFn={(p) => p.metadata.name}
          failed={load.failed('pools')}
          emptyText={<EmptyHint what="MachinePools" />}
          columns={[
            { header: 'Name', render: (p) => p.metadata.name },
            { header: 'Warm target', render: (p) => p.spec.replicas },
            { header: 'Warm state', render: (p) => p.spec.warmPowerState || 'Running' },
            { header: 'Ready', render: (p) => `${p.status?.readyReplicas ?? 0}/${p.status?.replicas ?? 0}` },
            { header: 'Claimed', render: (p) => p.status?.claimed ?? 0 },
            { header: 'Message', render: (p) => p.status?.message || '' },
          ]}
        />
        <NotInDashboard what="Pools and claims" why="The dashboard may only read them." yaml={'apiVersion: kairon.zyvor.dev/v1\nkind: MachinePool\nmetadata:\n  name: agents\n  namespace: default\nspec:\n  replicas: 2\n  template:\n    spec:\n      image:\n        path: /var/lib/fluxvm/images/ubuntu-24.04.qcow2\n      resources:\n        cpu: "2"\n        memory: 2Gi'} />
      </div>
      <div className="card span4">
        <span className="eyebrow">MACHINE CLAIMS</span>
        <ResourceTable
          items={claims}
          keyFn={(c) => c.metadata.name}
          failed={load.failed('claims')}
          emptyText={<EmptyHint what="MachineClaims" />}
          columns={[
            { header: 'Name', render: (c) => c.metadata.name },
            { header: 'Pool', render: (c) => c.spec.poolName },
            { header: 'Phase', render: (c) => <span className={badgeClass(c.status?.phase || 'Pending')}>{c.status?.phase || 'Pending'}</span> },
            { header: 'Machine', render: (c) => c.status?.machineName || '-' },
            { header: 'Bind time', render: (c) => (c.status?.bindMillis ? `${c.status.bindMillis} ms` : '-') },
            { header: 'Active', render: (c) => seconds(c.status?.usage?.activeSeconds) },
            { header: 'Suspended', render: (c) => seconds(c.status?.usage?.suspendedSeconds) },
            { header: 'Reclaim', render: (c) => c.spec.reclaimPolicy || 'Delete' },
          ]}
        />
      </div>
    </div>
  );
}

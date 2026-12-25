// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { machineCount } from '../lib/usage';
import { api } from '../api';
import { friendlyError } from '../lib/errors';
import { KaironNode, NodeUsage } from '../types';
import { badgeClass, formatBytes, formatCPUPercent, nodeReadyStatus, nodeTaintsSummary } from '../lib/phase';
import ResourceTable from '../components/ResourceTable';
import Inspector, { KV } from '../components/Inspector';
import NodeTools from '../components/NodeTools';
import NodeTopologyPanel from '../components/NodeTopologyPanel';
import EmptyHint from '../components/EmptyHint';
import { macDetails, platformSummary } from '../lib/mac';
import { barTone, chargedCpuMilli, formatCores, formatMiB, memoryLimitMiB, NodeCapacity, pct } from '../lib/capacity';

function Bar({ used, total, label }: { used: number; total: number; label: string }) {
  const p = pct(used, total);
  if (p === null) return <span>-</span>;
  return (
    <div className="packbar" title={label}>
      <div className={'packfill tone-' + barTone(p)} style={{ width: Math.min(100, p) + '%' }} />
      <span>{p}%</span>
    </div>
  );
}

function formatAddresses(node: KaironNode): string {
  const addrs = node.status?.addresses || [];
  if (addrs.length === 0) return '-';
  return addrs.map((a) => `${a.type}=${a.address}`).join(', ');
}

// Nodes is a read-only list page for the real Kubernetes Node object --
// not a kairon.zyvor.dev CRD, so it deliberately lives outside the
// "MachineQuota/.../SecurityGroups" family of five/seven list-only policy
// pages above it in Nav, even though it shares their ResourceTable/list
// shape exactly. GET /api/v1/nodes already existed (internal/uiapi/
// overview.go's handleListNodes, added for the Overview tile's node
// count) but until now had no dashboard page consuming it directly --
// an operator using only the dashboard, not kubectl or kaironctl, had no
// way to see which nodes exist, whether each is Ready, or what it's
// tainted with, even though `kaironctl get nodes` has answered exactly
// that since Node taints started actually gating scheduling (see
// docs/guides/machine-placement.md's "Taints and tolerations" section).
// Deliberately no create/edit/delete here, matching kaironctl's own node
// support: Node is a real cluster resource kubectl already owns the
// lifecycle of, not something Kairon ever creates or removes.
export default function Nodes() {
  const [items, setItems] = useState<KaironNode[]>([]);
  const [usage, setUsage] = useState<Record<string, NodeUsage>>({});
  const [msg, setMsg] = useState('');
  const [loaded, setLoaded] = useState(false);
  // Usage and capacity fail independently of the Node list: the cells fall back to "-" and a note says why.
  const [sideErr, setSideErr] = useState({ usage: '', cap: '' });
  const [selected, setSelected] = useState<string | null>(null);
  const [cap, setCap] = useState<Record<string, NodeCapacity>>({});
  const [probe, setProbe] = useState({ cpu: '', memory: '' });

  const refresh = () => {
    api<KaironNode[]>('/api/v1/nodes').then((r) => (setItems(r ?? []), setLoaded(true), setMsg(''))).catch((e) => (setMsg(friendlyError(e)), setLoaded(true)));
    // A dedicated GET request, not derived from `items` above: usage is
    // rolled up cluster-wide from every Machine's own Status.ResourceUsage
    // (internal/uiapi's handleNodeUsage), an entirely different resource
    // than the Node list itself, so it can 404/500 independently -- a
    // usage fetch failure here is reported in a note (falling back to "-"
    // cells below) rather than clobbering `msg` and hiding an otherwise-healthy
    // Node list behind an error banner.
    api<NodeUsage[]>('/api/v1/nodes/usage')
      .then((rows) => (setUsage(Object.fromEntries(rows.map((r) => [r.node, r]))), setSideErr((m) => ({ ...m, usage: '' }))))
      .catch((e) => (setUsage({}), setSideErr((m) => ({ ...m, usage: friendlyError(e) }))));
    const q = probe.cpu && probe.memory ? `?cpu=${encodeURIComponent(probe.cpu)}&memory=${encodeURIComponent(probe.memory)}` : '';
    const showCap = (rows: NodeCapacity[]) => setCap(Object.fromEntries(rows.map((r) => [r.node, r])));
    api<NodeCapacity[]>('/api/v1/nodes/capacity' + q)
      .then((rows) => (showCap(rows), setSideErr((m) => ({ ...m, cap: '' }))))
      .catch((e) => {
        // A size the server cannot read ("8 gigs") is about the question, not the nodes:
        // keep showing what is reserved and say what is wrong with the question.
        if (!q) return (setCap({}), setSideErr((m) => ({ ...m, cap: friendlyError(e) })));
        api<NodeCapacity[]>('/api/v1/nodes/capacity')
          .then((rows) => (showCap(rows), setSideErr((m) => ({ ...m, cap: 'Will it fit?: ' + friendlyError(e) }))))
          .catch((e2) => (setCap({}), setSideErr((m) => ({ ...m, cap: friendlyError(e2) }))));
      });
  };

  useEffect(() => {
    refresh();
    const t = setInterval(refresh, 5000);
    return () => clearInterval(t);
  }, [probe.cpu, probe.memory]);

  return (
    <div className="grid">
      <div className="card span4">
        <span className="eyebrow">NODES</span>
        {msg && <p className="msg error">{msg}</p>}
        {(sideErr.usage || sideErr.cap) && <p className="msg">Showing "-" where data is missing: {[sideErr.usage && `usage: ${sideErr.usage}`, sideErr.cap && `capacity: ${sideErr.cap}`].filter(Boolean).join("; ")}</p>}
        <div className="whatif">
          <span className="usageHint">Will it fit?</span>
          <input aria-label="vCPUs" placeholder="vCPUs, e.g. 4" value={probe.cpu} onChange={(e) => setProbe({ ...probe, cpu: e.target.value })} />
          <input aria-label="Memory" placeholder="memory, e.g. 8Gi" value={probe.memory} onChange={(e) => setProbe({ ...probe, memory: e.target.value })} />
        </div>
        <ResourceTable
          loading={!loaded}
          failed={!!msg}
          items={items}
          keyFn={(n) => n.metadata.name}
          onRowClick={(n) => setSelected(n.metadata.name)}
          selectedKey={selected ?? undefined}
          emptyText={<EmptyHint what="nodes visible to this cluster" namespaced={false} hint="Label a node to make it eligible: kubectl label node NAME kairon.zyvor.dev/capable=true. kaironctl doctor lists what is missing." />}
          columns={[
            { header: 'Name', render: (n) => n.metadata.name },
            { header: 'Platform', render: (n) => platformSummary(n) },
            { header: 'Ready', render: (n) => <span className={badgeClass(nodeReadyStatus(n))}>{nodeReadyStatus(n)}</span> },
            { header: 'Unschedulable', render: (n) => (n.spec?.unschedulable ? 'Yes' : 'No') },
            { header: 'Taints', render: (n) => nodeTaintsSummary(n) },
            { header: 'Addresses', render: (n) => formatAddresses(n) },
            { header: 'Machines', render: (n) => machineCount(usage[n.metadata.name], !!sideErr.usage) },
            {
              header: 'CPU reserved',
              render: (n) => {
                const c = cap[n.metadata.name];
                if (!c) return '-';
                const over = (c.cpuOvercommitRatio ?? 1) > 1 ? ` (overcommit ${c.cpuOvercommitRatio}x; ${formatCores(c.requestedCpuMilli)} requested)` : '';
                return <Bar used={chargedCpuMilli(c)} total={c.allocatableCpuMilli} label={`${formatCores(chargedCpuMilli(c))} of ${formatCores(c.allocatableCpuMilli)} cores ${over ? 'charged' : 'requested'}${over}`} />;
              },
            },
            {
              header: 'Memory reserved',
              render: (n) => {
                const c = cap[n.metadata.name];
                if (!c) return '-';
                const limit = memoryLimitMiB(c);
                const over = limit > c.allocatableMemoryMiB ? ` (overcommit ${c.memoryOvercommitRatio}x of ${formatMiB(c.allocatableMemoryMiB)}; ${formatMiB(c.guaranteedMemoryMiB ?? 0)} guaranteed)` : '';
                return <Bar used={c.requestedMemoryMiB} total={limit} label={`${formatMiB(c.requestedMemoryMiB)} of ${formatMiB(limit)} requested${over}`} />;
              },
            },
            {
              header: 'Memory pressure',
              render: (n) =>
                cap[n.metadata.name]?.memoryPressure ? (
                  <span className="badge badge-error" title="KaironMemoryPressure: host memory is short and every elastic-memory Machine is at its minimum; the scheduler skips this node">
                    Pressure
                  </span>
                ) : (
                  '-'
                ),
            },
            ...(probe.cpu && probe.memory
              ? [
                  {
                    header: 'Fits?',
                    render: (n: KaironNode) => {
                      const w = cap[n.metadata.name]?.whatIf;
                      if (!w) return '-';
                      return w.fits ? <span className="badge badge-ok">Fits</span> : <span className="badge badge-error" title={w.reason}>No</span>;
                    },
                  },
                ]
              : []),
            { header: 'VM CPU', render: (n) => (usage[n.metadata.name]?.reporting ? formatCPUPercent(usage[n.metadata.name].cpuPercent) : '-') },
            { header: 'VM host memory', render: (n) => (usage[n.metadata.name]?.reporting ? formatBytes(usage[n.metadata.name].memoryBytes) : '-') },
          ]}
        />
      </div>
      {selected && (
        <Inspector
          title={selected}
          subtitle="FluxVM node tools"
          status={(() => {
            const n = items.find((x) => x.metadata.name === selected);
            return n ? <span className={badgeClass(nodeReadyStatus(n))}>{nodeReadyStatus(n)}</span> : undefined;
          })()}
          onClose={() => setSelected(null)}
        >
          <KV
            rows={[
              ['Machines', machineCount(usage[selected], !!sideErr.usage)],
              ['VM CPU', usage[selected]?.reporting ? formatCPUPercent(usage[selected].cpuPercent) : undefined],
              ['VM host memory', usage[selected]?.reporting ? formatBytes(usage[selected].memoryBytes) : undefined],
              ['Memory overcommit', cap[selected]?.memoryOvercommitRatio && cap[selected].memoryOvercommitRatio! > 1 ? `${cap[selected].memoryOvercommitRatio}x` : undefined],
              ['Guaranteed memory', cap[selected]?.guaranteedMemoryMiB !== undefined ? formatMiB(cap[selected].guaranteedMemoryMiB!) : undefined],
              ...macDetails(items.find((x) => x.metadata.name === selected)),
            ]}
          />
          <NodeTopologyPanel key={`topology ${selected}`} node={selected} />
          <NodeTools key={`tools ${selected}`} node={selected} />
        </Inspector>
      )}
    </div>
  );
}

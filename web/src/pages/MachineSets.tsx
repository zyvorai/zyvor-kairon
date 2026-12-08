// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import NotInDashboard from '../components/NotInDashboard';
import { useConfirm } from '../components/Confirm';
import ActionError from '../components/ActionError';
import { useEffect, useState } from 'react';
import { api, apiJSON, isViewer } from '../api';
import { friendlyError } from '../lib/errors';
import { MachineSet } from '../types';
import ResourceTable from '../components/ResourceTable';
import { badgeClass } from '../lib/phase';
import { currentNamespace } from '../lib/namespace';
import EmptyHint from '../components/EmptyHint';
import { useLoadError } from '../lib/loadErrors';
import { parseReplicas, scaleDownBody } from '../lib/dataLoss';

export default function MachineSets() {
  const ask = useConfirm();
  const [items, setItems] = useState<MachineSet[]>([]);
  const [msg, setMsg] = useState('');
  const [loaded, setLoaded] = useState(false);
  const load = useLoadError();
  // Per-row draft replica count for the scale input, keyed by name -- kept
  // separate from `items` so typing a new value doesn't get clobbered by
  // the next 5s poll landing mid-edit, mirroring how Machines.tsx keeps
  // its own exec-form drafts out of the polled resource list.
  const [drafts, setDrafts] = useState<Record<string, string>>({});

  const refresh = () => api<MachineSet[]>('/api/v1/machinesets').then((r) => (setItems(r ?? []), setLoaded(true), load.ok())).catch((e) => (load.fail(e), setLoaded(true)));

  useEffect(() => {
    refresh();
    const t = setInterval(refresh, 5000);
    return () => clearInterval(t);
  }, []);

  const remove = async (name: string) => {
    if (!(await ask({ title: `Delete MachineSet "${name}"?`, body: 'This also deletes every Machine it created. It cannot be undone.', confirmLabel: 'Delete MachineSet', typeName: name }))) return;
    setMsg('');
    try {
      await api(`/api/v1/machinesets/${currentNamespace()}/${encodeURIComponent(name)}`, { method: 'DELETE' });
      refresh();
    } catch (e) {
      setMsg(friendlyError(e));
    }
  };

  const pause = async (s: MachineSet) => {
    setMsg('');
    try {
      await apiJSON(`/api/v1/machinesets/${currentNamespace()}/${encodeURIComponent(s.metadata.name)}/pause`, 'PATCH', { paused: !s.spec.paused });
      refresh();
    } catch (e) {
      setMsg(friendlyError(e));
    }
  };

  const draftFor = (s: MachineSet) => drafts[s.metadata.name] ?? String(s.spec.replicas);

  const scale = async (s: MachineSet) => {
    const raw = draftFor(s);
    const replicas = parseReplicas(raw);
    if (replicas === undefined) {
      setMsg(`Invalid replica count "${raw}": must be a non-negative integer.`);
      return;
    }
    const name = s.metadata.name;
    if (
      replicas < s.spec.replicas &&
      !(await ask({
        title: `Scale "${name}" from ${s.spec.replicas} to ${replicas}?`,
        body: scaleDownBody(s.spec.replicas, replicas),
        confirmLabel: 'Scale down',
        typeName: replicas === 0 ? name : undefined,
      }))
    )
      return;
    setMsg('');
    try {
      await apiJSON(`/api/v1/machinesets/${currentNamespace()}/${encodeURIComponent(s.metadata.name)}/scale`, 'PATCH', { replicas });
      setDrafts((d) => {
        const next = { ...d };
        delete next[s.metadata.name];
        return next;
      });
      refresh();
    } catch (e) {
      setMsg(friendlyError(e));
    }
  };

  return (
    <div className="grid">
      <div className="card span4">
        <span className="eyebrow">MACHINE SETS</span>
        {load.error && <p role="alert" className="msg error">{load.error}</p>}
        <ActionError error={msg} />
        <ResourceTable
          loading={!loaded}
          failed={!!load.error}
          items={items}
          keyFn={(s) => s.metadata.name}
          emptyText={<EmptyHint what="MachineSets" hint="Scale, pause and delete them here once they exist." />}
          columns={[
            { header: 'Name', render: (s) => s.metadata.name },
            { header: 'Replicas', render: (s) => s.spec.replicas },
            {
              header: 'Ready',
              render: (s) => {
                const ready = s.status?.readyReplicas ?? 0;
                const desired = s.status?.replicas ?? s.spec.replicas;
                return (
                  <span className={badgeClass(ready >= desired && desired > 0 ? 'Running' : 'Pending')}>
                    {ready}/{desired}
                  </span>
                );
              },
            },
            { header: 'Updated', render: (s) => s.status?.updatedReplicas ?? 0 },
            { header: 'Strategy', render: (s) => s.spec.strategy || 'RollingUpdate' },
            { header: 'Message', render: (s) => [s.spec.paused && 'Paused', s.status?.message].filter(Boolean).join(': ') || '-' },
            {
              header: 'Scale',
              render: (s) => (
                <span style={{ display: 'inline-flex', gap: '0.4em', alignItems: 'center' }}>
                  <input
                    type="number"
                    aria-label={`Replicas for ${s.metadata.name}`}
                    min={0}
                    step={1}
                    value={draftFor(s)}
                    onChange={(e) =>
                      setDrafts((d) => ({ ...d, [s.metadata.name]: e.target.value }))
                    }
                    style={{ width: '4.5em' }}
                  />
                  <button onClick={() => scale(s)} disabled={[undefined, s.spec.replicas].includes(parseReplicas(draftFor(s)))}>
                    Scale
                  </button>
                </span>
              ),
            },
            {
              header: '',
              render: (s) => (
                <span className="rowactions">
                  <button disabled={isViewer()} onClick={() => pause(s)} title="A paused MachineSet creates and deletes no replicas">
                    {s.spec.paused ? 'Resume' : 'Pause'}
                  </button>
                  <button className="danger" disabled={isViewer()} onClick={() => remove(s.metadata.name)}>
                    Delete
                  </button>
                </span>
              ),
            },
          ]}
        />
        <NotInDashboard what="MachineSets" verbs="created or have their template changed" why="The dashboard may scale, pause and delete them but not create them or change their template." yaml={'apiVersion: kairon.zyvor.dev/v1\nkind: MachineSet\nmetadata:\n  name: web\n  namespace: default\nspec:\n  replicas: 3\n  template:\n    labels:\n      app: web\n    spec:\n      image:\n        path: /var/lib/fluxvm/images/ubuntu-24.04.qcow2\n      resources:\n        cpu: "2"\n        memory: 4Gi'} />
      </div>
    </div>
  );
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { formatCadence } from '../lib/schedule';
import NotInDashboard from '../components/NotInDashboard';
import Time from '../components/Time';
import ActionError from '../components/ActionError';
import { useEffect, useState } from 'react';
import { api, apiJSON, isViewer } from '../api';
import { friendlyError } from '../lib/errors';
import { MachineSnapshotSchedule } from '../types';
import ResourceTable from '../components/ResourceTable';
import { badgeClass } from '../lib/phase';
import { currentNamespace } from '../lib/namespace';
import EmptyHint from '../components/EmptyHint';
import { useLoadError } from '../lib/loadErrors';
import { useToast } from '../components/Toast';

function formatSelector(selector: Record<string, string>): string {
  const entries = Object.entries(selector || {});
  if (entries.length === 0) return '-';
  return entries.map(([k, v]) => `${k}=${v}`).join(', ');
}

// formatNextRun mirrors kaironctl's own formatNextRun (internal/kaironctl/kaironctl.go):
// status.nextRunTime is only ever updated when a schedule actually fires, so
// a schedule suspended sometime after its last run would otherwise show an
// already-passed timestamp as if a run were still pending. Checking the
// live spec.suspend flag here at render time means that can't happen.
function formatNextRun(s: MachineSnapshotSchedule): string {
  if (s.spec.suspend) return 'suspended';
  if (!s.status?.nextRunTime) return 'pending';
  return new Date(s.status.nextRunTime).toLocaleString();
}

export default function SnapshotSchedules() {
  const [items, setItems] = useState<MachineSnapshotSchedule[]>([]);
  const [msg, setMsg] = useState('');
  const [loaded, setLoaded] = useState(false);
  const load = useLoadError();
  const toast = useToast();

  const refresh = () =>
    api<MachineSnapshotSchedule[]>('/api/v1/snapshot-schedules').then((r) => (setItems(r ?? []), setLoaded(true), load.ok())).catch((e) => (load.fail(e), setLoaded(true)));

  useEffect(() => {
    refresh();
    const t = setInterval(refresh, 5000);
    return () => clearInterval(t);
  }, []);

  const toggleSuspend = async (s: MachineSnapshotSchedule) => {
    setMsg('');
    try {
      await apiJSON(`/api/v1/snapshot-schedules/${currentNamespace()}/${encodeURIComponent(s.metadata.name)}/suspend`, 'PATCH', {
        suspend: !s.spec.suspend,
      });
      refresh();
    } catch (e) {
      setMsg(friendlyError(e));
    }
  };

  const runNow = async (s: MachineSnapshotSchedule) => {
    setMsg('');
    try {
      await apiJSON(`/api/v1/snapshot-schedules/${currentNamespace()}/${encodeURIComponent(s.metadata.name)}/trigger`, 'POST', {});
      toast(`Run of ${s.metadata.name} requested`);
      refresh();
    } catch (e) {
      setMsg(friendlyError(e));
    }
  };

  return (
    <div className="grid">
      <div className="card span4">
        <span className="eyebrow">SNAPSHOT SCHEDULES</span>
        {load.error && <p role="alert" className="msg error">{load.error}</p>}
        <ActionError error={msg} />
        <ResourceTable
          loading={!loaded}
          failed={!!load.error}
          items={items}
          keyFn={(s) => s.metadata.name}
          emptyText={<EmptyHint what="snapshot schedules" hint="Run now and Suspend are here once one exists." />}
          columns={[
            { header: 'Name', render: (s) => s.metadata.name },
            { header: 'Selector', render: (s) => formatSelector(s.spec.selector) },
            { header: 'Interval', render: (s) => formatCadence(s) },
            { header: 'Keep last', render: (s) => (s.spec.keepLast ? s.spec.keepLast : 'unbounded') },
            {
              header: 'Status',
              render: (s) => (
                <span className={badgeClass(s.spec.suspend ? 'Paused' : 'Running')}>
                  {s.spec.suspend ? 'Suspended' : 'Active'}
                </span>
              ),
            },
            { header: 'Last run', render: (s) => <Time ts={s.status?.lastRunTime} empty="never" /> },
            { header: 'Last count', render: (s) => s.status?.lastRunSnapshotCount ?? 0 },
            { header: 'Next run', render: (s) => formatNextRun(s) },
            {
              header: 'Last error',
              render: (s) => {
                const skipped = s.status?.conditions?.find((c) => c.type === 'MachinesSkipped' && c.status === 'True');
                if (!s.status?.lastRunError && !skipped) return '-';
                return (
                  <>
                    {s.status?.lastRunError}
                    {skipped && <div className="snapshot-note warn">{skipped.message} Only Machines with PersistentVolumeClaim volumes can be snapshotted.</div>}
                    {s.status?.lastRunError && <div className="snapshot-note">Fix what it names, then press Run now.</div>}
                  </>
                );
              },
            },
            {
              header: '',
              render: (s) => !isViewer() && (
                <span className="rowactions">
                  <button onClick={() => runNow(s)} title="Snapshot every matching Machine now, regardless of suspend or interval">Run now</button>
                  <button onClick={() => toggleSuspend(s)}>{s.spec.suspend ? 'Resume' : 'Suspend'}</button>
                </span>
              ),
            },
          ]}
        />
        <NotInDashboard open={loaded && !load.error && items.length === 0} what="Snapshot schedules" verbs="created or deleted" why="The dashboard may run and suspend them but not create or delete them." yaml={'apiVersion: kairon.zyvor.dev/v1\nkind: MachineSnapshotSchedule\nmetadata:\n  name: web-daily\n  namespace: default\nspec:\n  selector:\n    tier: web\n  dailyAt: "02:30"\n  keepLast: 14'} />
      </div>
    </div>
  );
}

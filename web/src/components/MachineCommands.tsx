// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useState } from 'react';
import { cliFor, CliRequest } from '../lib/commands';
import type { Machine } from '../types';
import { CommandText } from './CommandHint';

type Row = [label: string, verb: string, body?: unknown, note?: string, method?: string];

// The command behind each of a Machine's buttons. Words in capitals are for
// the reader to replace.
export function machineCommandRows(m: Machine): Row[] {
  const net = m.spec.network;
  const rows: Row[] = [
    ['Start', 'start'],
    ['Stop', 'stop'],
    ['Pause', 'pause'],
    ['Resume', 'resume'],
    ['Force off', 'halt'],
    ['Hibernate', 'hibernate'],
    ['Power-cycle', 'restart'],
    ['Soft reboot', 'soft-reboot'],
  ];
  if (m.status?.hibernation) rows.push(['Discard saved state', 'discard-hibernation']);
  rows.push(['Re-arm health restarts', 'rearm-health-restarts']);
  if (m.spec.lifecycle?.maxLifetimeSeconds) {
    rows.push(['Extend lifetime by 8 hours', 'lifetime', { extendSeconds: 28800 }], ['Keep forever', 'lifetime', { keepForever: true }]);
  }
  rows.push(
    [`Set priority (now ${m.spec.priority ?? 0})`, 'priority', { priority: m.spec.priority ?? 0 }, 'Change the number to the priority you want.'],
    ['Fork', 'fork', { count: 1 }],
    ['Snapshot', 'snapshot'],
    ['Back up now', 'backups', { quiesce: 'auto' }],
    ['Migrate', 'migrate'],
    ['Freeze guest filesystems', 'fsfreeze'],
    ['Thaw guest filesystems', 'fsthaw'],
    ['Suspend the VM process', 'freeze'],
    ['Resume the VM process', 'thaw'],
    ['Save a checkpoint', 'vm-snapshot', { tag: 'TAG' }],
    ['Restore a checkpoint', 'vm-restore-snapshot', { tag: 'TAG' }],
    ['Delete a checkpoint', 'vm-snapshots/TAG', undefined, undefined, 'DELETE'],
    ['Attach a disk', 'disks', { action: 'attach', name: 'NAME', claim: 'CLAIM' }],
  );
  for (const d of m.spec.disks ?? []) rows.push([`Detach disk ${d.name}`, 'disks', { action: 'detach', name: d.name }]);
  rows.push(['Add a network interface', 'nics', { action: 'add', name: 'NAME', bridge: 'BRIDGE' }]);
  for (const n of net?.extraInterfaces ?? []) rows.push([`Remove interface ${n.name}`, 'nics', { action: 'remove', name: n.name }]);
  for (const f of net?.forwards ?? []) {
    rows.push([`Remove the forward of node port ${f.hostPort}`, 'forwards', { action: 'remove', ...f }]);
  }
  rows.push(['Delete the Machine', '', undefined, undefined, 'DELETE']);
  return rows;
}

export function machineCommand(m: Machine, [, verb, body, extra, method = 'POST']: Row) {
  const ns = m.metadata.namespace || 'default';
  const base = `/api/v1/machines/${encodeURIComponent(ns)}/${encodeURIComponent(m.metadata.name)}`;
  let req: CliRequest = { method, path: verb ? `${base}/${verb}` : base, body, ns, machine: m };
  if (verb === 'snapshot') req = { method, path: '/api/v1/snapshots', body: { machine: m.metadata.name }, ns };
  if (verb === 'migrate') req = { method, path: '/api/v1/migrations', body: { machine: m.metadata.name, strategy: 'auto' }, ns };
  const cli = cliFor(req);
  return extra ? { ...cli, note: cli.note ? `${extra} ${cli.note}` : extra } : cli;
}

export default function MachineCommands({ machine }: { machine: Machine }) {
  // The list is built only while it is open: it changes with every poll.
  const [open, setOpen] = useState(false);
  return (
    <details onToggle={(e) => setOpen((e.target as HTMLDetailsElement).open)}>
      <summary>Show the command for each action</summary>
      {open && (
        <>
          <p className="help">What each button does, for a terminal. Words in capitals are yours to fill in. The commands use your own kubeconfig and permissions, and do not ask what the dashboard asks first unless noted.</p>
          <dl>
            {machineCommandRows(machine).map((row) => (
              <div key={row[0]}>
                <dt>{row[0]}</dt>
                <dd>
                  <CommandText cli={machineCommand(machine, row)} label={row[0]} />
                </dd>
              </div>
            ))}
          </dl>
        </>
      )}
    </details>
  );
}

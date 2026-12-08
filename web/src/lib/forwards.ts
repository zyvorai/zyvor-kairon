// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Node port forwards of a user-mode Machine: what spec asks for against what
// the node reports it has open (status.appliedForwards).

import type { Machine } from '../types';
import { isUserMode } from './network';

export interface PortForwardEntry {
  hostPort: number;
  guestPort: number;
  protocol: string;
}

export interface ForwardRow extends PortForwardEntry {
  // Still in spec, so it can be removed.
  requested: boolean;
  state: string;
}

const norm = (f: { hostPort: number; guestPort: number; protocol?: string }): PortForwardEntry => ({ hostPort: f.hostPort, guestPort: f.guestPort, protocol: (f.protocol || 'tcp').toLowerCase() });
const id = (f: PortForwardEntry) => `${f.hostPort}:${f.guestPort}/${f.protocol}`;

export function forwardRows(m: Machine): ForwardRow[] {
  const spec = (m.spec.network?.forwards ?? []).map(norm);
  const recorded = !!m.status?.appliedForwardsRecorded;
  const applied = recorded ? (m.status?.appliedForwards ?? []).map(norm) : [];
  const open = new Set(applied.map(id));
  const wanted = new Set(spec.map(id));
  const running = m.status?.phase === 'Running';
  const state = (f: PortForwardEntry) => {
    if (!running) return 'not running';
    if (!recorded) return 'not reported by the node';
    return open.has(id(f)) ? 'open on the node' : 'requested, not open yet';
  };
  return [
    ...spec.map((f) => ({ ...f, requested: true, state: state(f) })),
    ...applied.filter((f) => !wanted.has(id(f))).map((f) => ({ ...f, requested: false, state: running ? 'removal requested, still open' : 'removal requested' })),
  ];
}

// forwardsBlock mirrors the add refusals of POST .../forwards, or ''.
export function forwardsBlock(m: Machine): string {
  if (!isUserMode(m)) return 'Port forwards are a user-mode networking feature; this Machine is on a bridged or tap network.';
  if (m.spec.network?.netns) return 'Node port forwards are not offered for a Machine in its own network namespace.';
  return '';
}

export function portForwardQuestion(action: 'add' | 'remove', name: string, f: PortForwardEntry) {
  const port = `${f.hostPort}/${f.protocol}`;
  return action === 'add'
    ? {
        title: `Open node port ${port}?`,
        body: `This opens port ${port} on the node itself, on all of its network interfaces, and forwards it to port ${f.guestPort} of "${name}". Anyone who can reach the node may reach that guest service, subject to the guest's egress policy and any firewall in front of the node.`,
        confirmLabel: 'Open port',
        danger: true,
      }
    : { title: `Remove the forward of node port ${port}?`, body: `New connections to node port ${f.hostPort} will no longer reach "${name}".`, confirmLabel: 'Remove', danger: true };
}

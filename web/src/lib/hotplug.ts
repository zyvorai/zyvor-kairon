// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Where each hot-plugged disk and NIC stands. spec says what was asked for,
// status what kairon-node has plugged in, and the RuntimeConfigReady condition
// why something is not (internal/agent/devices.go writes one line per device).

import { Machine } from '../types';
import { isDeleting } from './machineState';

export type DeviceState = 'attached' | 'attaching' | 'failed' | 'detaching' | 'detach failed' | 'not running';

export interface DeviceRow {
  name: string;
  detail: string;
  state: DeviceState;
  reason?: string;
  // Still in spec, so it can be asked to detach.
  requested: boolean;
}

// runtimeConfigError is why kairon-node cannot apply something to this running
// VM, or ''. The condition is only kept current while the VM runs.
export function runtimeConfigError(m: Machine): string {
  if (isDeleting(m) || m.status?.phase !== 'Running') return '';
  const c = m.status.conditions?.find((x) => x.type === 'RuntimeConfigReady');
  return c?.status === 'False' ? c.message || c.reason || 'Not applied' : '';
}

// The Kubernetes request line inside an error says nothing to an operator.
const tidy = (s: string) => s.replace(/kubernetes [A-Z]+ \S+: HTTP \d+: /g, '');

function lineFor(error: string, prefix: string): string {
  const line = error.split('\n').find((l) => l.startsWith(prefix));
  return line ? tidy(line.slice(prefix.length)) : '';
}

interface Wanted {
  name: string;
  detail: string;
}

interface Words {
  attach: string;
  detach: string;
  // Errors that stop every device of this kind, not one named device.
  all: string[];
}

function rows(m: Machine, wanted: Wanted[], plugged: Wanted[], words: Words): DeviceRow[] {
  const running = m.status?.phase === 'Running';
  const error = runtimeConfigError(m);
  const have = new Set(plugged.map((d) => d.name));
  const want = new Set(wanted.map((d) => d.name));
  const out = wanted.map((d): DeviceRow => {
    const row = { ...d, requested: true };
    if (!running) return { ...row, state: 'not running', reason: 'Attached once the Machine is Running.' };
    if (have.has(d.name)) return { ...row, state: 'attached' };
    const own = lineFor(error, `${words.attach} "${d.name}": `);
    // A claim that is still binding is a wait, not a failure.
    if (own.includes('is not Bound yet')) return { ...row, state: 'attaching', reason: own };
    const shared = error.split('\n').find((l) => words.all.some((p) => l.startsWith(p)));
    const reason = own || (shared ? tidy(shared) : '');
    return reason ? { ...row, state: 'failed', reason } : { ...row, state: 'attaching' };
  });
  if (!running) return out;
  for (const d of plugged) {
    if (want.has(d.name)) continue;
    const reason = lineFor(error, `${words.detach} "${d.name}": `);
    out.push({ ...d, requested: false, state: reason ? 'detach failed' : 'detaching', reason: reason || undefined });
  }
  return out;
}

export function diskRows(m: Machine): DeviceRow[] {
  const wanted = (m.spec.disks ?? []).map((d) => ({ name: d.name, detail: `PVC ${d.claimName}` }));
  const claims = new Map(wanted.map((d) => [d.name, d.detail]));
  const plugged = (m.status?.attachedDisks ?? []).map((name) => ({ name, detail: claims.get(name) ?? '' }));
  return rows(m, wanted, plugged, { attach: 'attach disk', detach: 'detach disk', all: ['list disks: ', 'spec.disks'] });
}

export function nicRows(m: Machine): DeviceRow[] {
  const detail = (n: { bridge: string }) => `bridge ${n.bridge}`;
  const wanted = (m.spec.network?.extraInterfaces ?? []).map((n) => ({ name: n.name, detail: detail(n) }));
  const plugged = (m.status?.attachedInterfaces ?? []).map((n) => ({ name: n.name, detail: detail(n) }));
  return rows(m, wanted, plugged, { attach: 'hotplug interface', detach: 'unplug interface', all: ['spec.network.extraInterfaces'] });
}

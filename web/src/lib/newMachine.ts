// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// What the New machine form can say before the request is sent. It only warns
// early: the server, webhook, scheduler and node still decide.

import type { KaironNode } from '../types';
import { formatCores, formatMiB, memoryLimitMiB, NodeCapacity } from './capacity';

export const SIZES = [
  { id: 'small', label: 'Small', cpu: '1', memory: '1Gi' },
  { id: 'medium', label: 'Medium', cpu: '2', memory: '2Gi' },
  { id: 'large', label: 'Large', cpu: '4', memory: '8Gi' },
  { id: 'xlarge', label: 'X-large', cpu: '8', memory: '16Gi' },
];
export const CUSTOM_SIZE = 'custom';

export const sizeOf = (cpu: string, memory: string): string => SIZES.find((s) => s.cpu === cpu && s.memory === memory)?.id ?? CUSTOM_SIZE;

// backendBlock says why no node could run the backend, from what nodes publish.
// That is only the Mac label (internal/scheduler/apple.go): which hypervisors a
// Linux node has installed is not reported, so nothing is said about it.
export function backendBlock(backend: string, nodes: KaironNode[]): string {
  if (backend === 'auto' || nodes.length === 0) return '';
  return nodes.every((n) => n.metadata.labels?.['kairon.zyvor.dev/backend.vz'] === 'true') ? 'every node is a Mac, which runs only vz' : '';
}

// fitSummary puts the scheduler's what-if (CPU and memory only) in words.
export function fitSummary(rows: NodeCapacity[]): { fits: boolean; text: string } | null {
  if (rows.length === 0) return null;
  const free = (n: NodeCapacity) => `${n.node} has ${formatCores(Math.max(0, n.allocatableCpuMilli - n.requestedCpuMilli))} CPU and ${formatMiB(Math.max(0, memoryLimitMiB(n) - n.requestedMemoryMiB))} unrequested`;
  const known = rows.filter((n) => n.knownAllocatable);
  const room = known.length ? ` ${known.slice(0, 3).map(free).join('; ')}${known.length > 3 ? '; …' : ''}.` : '';
  const fitting = rows.filter((n) => n.whatIf?.fits).length;
  if (fitting > 0) return { fits: true, text: `Fits on ${fitting} of ${rows.length} node${rows.length === 1 ? '' : 's'} by CPU and memory.${room}` };
  const reasons = [...new Set(rows.map((n) => n.whatIf?.reason).filter(Boolean))].slice(0, 3).join('; ');
  return { fits: false, text: `No node can take this size now${reasons ? ` (${reasons})` : ''}. The Machine would stay Pending.${room}` };
}

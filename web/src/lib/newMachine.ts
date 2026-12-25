// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// What the New machine form can say before the request is sent. It only warns
// early: the server, webhook, scheduler and node still decide.

import type { KaironNode } from '../types';
import { chargedCpuMilli, formatCores, formatMiB, memoryLimitMiB, NodeCapacity } from './capacity';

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
  const free = (n: NodeCapacity) => `${n.node} has ${formatCores(Math.max(0, n.allocatableCpuMilli - chargedCpuMilli(n)))} CPU and ${formatMiB(Math.max(0, memoryLimitMiB(n) - n.requestedMemoryMiB))} unrequested`;
  const known = rows.filter((n) => n.knownAllocatable);
  const room = known.length ? ` ${known.slice(0, 3).map(free).join('; ')}${known.length > 3 ? '; …' : ''}.` : '';
  const fitting = rows.filter((n) => n.whatIf?.fits).length;
  if (fitting > 0) return { fits: true, text: `Fits on ${fitting} of ${rows.length} node${rows.length === 1 ? '' : 's'} by CPU and memory.${room}` };
  const reasons = [...new Set(rows.map((n) => n.whatIf?.reason).filter(Boolean))].slice(0, 3).join('; ');
  return { fits: false, text: `No node can take this size now${reasons ? ` (${reasons})` : ''}. The Machine would stay Pending.${room}` };
}

// cpuError and memoryError read a quantity the way the API does (Kubernetes
// style: 2, 0.5, 500m; 512Mi, 2Gi, 1G).
export function cpuError(v: string): string {
  const s = v.trim();
  if (!s) return 'CPU is required.';
  return /^(\d+(\.\d+)?|\.\d+)m?$/.test(s) && parseFloat(s) > 0 ? '' : `CPU "${s}" is not a quantity: use cores such as 2 or 0.5, or millicores such as 500m.`;
}

export function memoryError(v: string): string {
  const s = v.trim();
  if (!s) return 'Memory is required.';
  return /^(\d+(\.\d+)?|\.\d+)(Ki|Mi|Gi|Ti|Pi|Ei|k|M|G|T|P|E)?$/.test(s) && parseFloat(s) > 0 ? '' : `Memory "${s}" is not a quantity: use a number with a unit such as 512Mi or 2Gi.`;
}

// uniqueMessages drops empty and repeated messages, keeping the order.
export const uniqueMessages = (msgs: string[]): string[] => [...new Set(msgs.map((m) => m.trim()).filter(Boolean))];

// sizeErrors lists every problem with the size at once, each said once.
export const sizeErrors = (cpu: string, memory: string): string[] => uniqueMessages([cpuError(cpu), memoryError(memory)]);

// dedupeSentences removes a clause the server said twice, as in
// "invalid cpu: invalid cpu" or the same reason repeated.
export function dedupeSentences(text: string): string {
  const clauses = uniqueMessages(text.split(/\s*;\s+|(?<=\.)\s+/).map((p) => p.replace(/\.$/, '')));
  return uniqueMessages(clauses.map((p) => /^(.+?):\s*\1$/.exec(p)?.[1] ?? p)).join('; ') + (text.trim().endsWith('.') ? '.' : '');
}

const OCI_REF = /^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]+)?(\/[a-z0-9._-]+)+(:[A-Za-z0-9_][A-Za-z0-9._-]{0,127})?(@sha256:[0-9a-f]{64})?$/;
const DIGEST = /^sha256:[0-9a-f]{64}$/;

// imagePathError: the node reads an absolute path in its own file system.
export function imagePathError(path: string): string {
  const p = path.trim();
  if (!p) return '';
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(p)) return 'This is a URL, not a path on the node. Give an absolute path such as /var/lib/fluxvm/images/db.qcow2.';
  if (!p.startsWith('/')) return 'The path must be absolute (start with /), for example /var/lib/fluxvm/images/db.qcow2.';
  if (/\s/.test(p)) return 'The path must not contain spaces.';
  if (p.split('/').includes('..')) return 'The path must not contain "..".';
  if (p.endsWith('/')) return 'The path must name a file, not a directory.';
  return '';
}

// ociError and digestError check a registry reference and its digest.
export function ociError(ref: string): string {
  const r = ref.trim();
  if (!r) return '';
  return OCI_REF.test(r) ? '' : 'Not a registry reference. Use host/repository:tag, for example quay.io/containerdisks/ubuntu:24.04.';
}

export function digestError(digest: string): string {
  const d = digest.trim();
  return !d || DIGEST.test(d) ? '' : 'The digest must be sha256: followed by 64 hex digits.';
}

// imageError is the message for the image fields as filled in, or ''.
export function imageError(choice: string, path: string, oci = '', digest = ''): { path: string; oci: string; digest: string } {
  const none = { path: '', oci: '', digest: '' };
  if (choice === 'path') return { ...none, path: imagePathError(path) };
  if (choice === 'oci') return { ...none, oci: ociError(oci), digest: digestError(digest) };
  return none;
}

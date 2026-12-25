// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// spec.lifecycle.maxLifetimeSeconds, mirroring model.Machine.ExpiresAt: it
// counts from creation, or from the claim binding for a claimed pool member,
// and does not run for a warm pool member.

import type { Machine } from '../types';
import { durationText } from './freshness';

export const LIFETIME_CHOICES = [
  { label: '2 hours', seconds: 2 * 3600 },
  { label: '8 hours', seconds: 8 * 3600 },
  { label: '24 hours', seconds: 24 * 3600 },
];

export const EXPIRY_LOSES =
  'At expiry the Machine is deleted with its VM and the disk made for it. PVCs it uses are kept. A Service made with "kaironctl expose <machine>" is deleted with it; a selector Service stays and loses this backend.';

const lifetime = (m: Machine): number => m.spec.lifecycle?.maxLifetimeSeconds ?? 0;
const isWarm = (m: Machine): boolean => m.metadata.labels?.['kairon.zyvor.dev/pool-state'] === 'warm';

/** When the Machine is deleted for its age, in ms; undefined when nothing is counting down. */
export function expiresAt(m: Machine): number | undefined {
  if (lifetime(m) <= 0 || isWarm(m)) return undefined;
  const bound = Date.parse(m.metadata.annotations?.['kairon.zyvor.dev/lifecycle-start'] ?? '');
  const start = Number.isFinite(bound) ? bound : Date.parse(m.metadata.creationTimestamp ?? '');
  return Number.isFinite(start) ? start + lifetime(m) * 1000 : undefined;
}

/** The one-line reading; '' when the Machine has no lifetime at all. */
export function expiryText(m: Machine, now = Date.now()): string {
  if (lifetime(m) <= 0) return '';
  if (isWarm(m)) return `${durationText(lifetime(m) * 1000)} lifetime, starts when claimed`;
  const at = expiresAt(m);
  if (at === undefined) return 'unknown';
  return at > now ? `expires in ${durationText(at - now)}` : 'expired, deletion pending';
}

/** What happens after expiry when it is not simply gone, or ''. */
export function expiryAftermath(m: Machine): string {
  if (expiresAt(m) === undefined) return '';
  const labels = m.metadata.labels ?? {};
  const set = labels['kairon.zyvor.dev/machineset'];
  if (set) return `MachineSet ${set} owns this Machine and creates a replacement when it expires, unless the MachineSet is paused.`;
  const claim = labels['kairon.zyvor.dev/machineclaim'];
  if (claim) return `MachineClaim ${claim} is bound to this Machine and becomes Lost when it expires; no replacement is bound.`;
  return '';
}

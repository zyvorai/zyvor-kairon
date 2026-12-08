// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// The guest filesystem freeze (qemu-guest-agent fsfreeze), read from the
// annotations kairon-node acts on and confirms with. It is not the host-level
// suspend of the VM process (components/ProcessSuspend).

import type { Machine } from '../types';

// Mirror internal/model's names.
export const FS_FREEZE_UNTIL = 'kairon.zyvor.dev/fs-frozen-until';
export const FS_FROZEN = 'kairon.zyvor.dev/fs-frozen';
const QUIESCE = ['kairon.zyvor.dev/quiesce-request', 'kairon.zyvor.dev/quiesce-status'];

export interface FreezeState {
  state: 'thawed' | 'snapshot' | 'requested' | 'frozen' | 'thawing';
  note: string;
}

export function freezeState(m: Machine, now: number): FreezeState {
  const a = m.metadata.annotations ?? {};
  if (QUIESCE.some((k) => a[k])) return { state: 'snapshot', note: 'A snapshot is freezing this guest right now.' };
  const until = a[FS_FREEZE_UNTIL];
  const frozen = a[FS_FROZEN];
  const active = !!until && now < Date.parse(until);
  if (active && frozen) return { state: 'frozen', note: `Guest filesystems are frozen. The node thaws them by itself at ${until}.` };
  if (active) return { state: 'requested', note: 'Freeze requested. The node has not confirmed it, so do not treat the guest as frozen.' };
  if (frozen) return { state: 'thawing', note: 'Thaw requested. Waiting for the node to confirm it.' };
  if (until) return { state: 'thawing', note: 'The freeze time ran out without a confirmed freeze. Thaw clears the request.' };
  return { state: 'thawed', note: '' };
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { Machine } from '../types';

const FORKABLE = ['', 'auto', 'flux-vm', 'fluxvm', 'flux_vm'];

/** Why the server would refuse to fork m (internal/uiapi/actions.go), or ''. */
export function forkBlock(m: Machine): string {
  if (m.status?.phase !== 'Running') return 'Only a Running Machine can be forked.';
  const backend = m.status.backend || m.spec.runtime?.backend || '';
  if (!FORKABLE.includes(backend.toLowerCase())) return `Fork needs the flux-vm backend; this Machine runs on ${backend}.`;
  if (m.spec.volumes?.length || m.spec.disks?.length || m.spec.deviceClaims?.length)
    return 'Fork copies only the boot disk, so a Machine with volumes, disks or device claims cannot be forked.';
  return '';
}

export const forkCountValid = (raw: string): boolean => /^\d+$/.test(raw) && Number(raw) >= 1 && Number(raw) <= 32;

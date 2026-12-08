// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { formatHash, parseHash } from './route';

// A Machine has its own page: #/machines/<namespace>/<name>, with the tab as an
// optional third part (#/machines/default/db/capture). The older one-part form
// #/machines/<name> still works and means the current namespace.

export const MACHINE_TABS = [
  { id: 'overview', label: 'Overview' },
  { id: 'console', label: 'Console' },
  { id: 'disks', label: 'Disks' },
  { id: 'network', label: 'Network' },
  { id: 'capture', label: 'Packet capture' },
  { id: 'backup', label: 'Backups' },
  { id: 'danger', label: 'Danger zone', tone: 'danger' as const },
];

export interface MachineRoute {
  /** "namespace/name" */
  ref: string;
  tab: string;
}

// machineRoute is null for the list and for every other page.
export function machineRoute(hash: string, currentNs: string): MachineRoute | null {
  const { page, target } = parseHash(hash);
  if (page !== 'machines' || !target) return null;
  const [first, second, tab] = target.split('/');
  return {
    ref: second ? `${first}/${second}` : `${currentNs}/${first}`,
    tab: MACHINE_TABS.some((t) => t.id === tab) ? tab : 'overview',
  };
}

export function machineHash(ref: string, tab = 'overview'): string {
  return formatHash({ page: 'machines', target: tab === 'overview' ? ref : `${ref}/${tab}` });
}

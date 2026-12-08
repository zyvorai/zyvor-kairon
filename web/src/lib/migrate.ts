// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { KaironNode, Machine } from '../types';
import { nodeReadyStatus } from './phase';
import { unplacedReason } from './placement';

// migrateBlock says why a Machine cannot be migrated, or '' when it might: it
// has no node to leave, or nowhere to go. For targets it only rules out what the
// scheduler always rejects (the source node, not Ready, cordoned); labels,
// taints and capacity stay the controller's call. An unknown node list blocks
// no placed Machine.
export function migrateBlock(m: Machine, nodes: KaironNode[]): string {
  const source = m.spec.nodeName;
  if (!source) return unplacedReason(m);
  if (nodes.length === 0) return '';
  const target = nodes.some((n) => n.metadata.name !== source && canReceive(n));
  return target ? '' : NEEDS_SECOND_NODE;
}

const NEEDS_SECOND_NODE = 'Migration needs a second Ready, schedulable node.';
const canReceive = (n: KaironNode) => !n.spec?.unschedulable && nodeReadyStatus(n) === 'True';

// migrationUnavailable is set when no migration could succeed at all: there is
// only one node, or no node can receive a VM. With exactly one receiver among
// several nodes (say the source is cordoned) a migration can still work, so that
// stays a note beside the form. An unknown node list says nothing.
export function migrationUnavailable(nodes: KaironNode[]): string {
  if (nodes.length === 0) return '';
  return nodes.length === 1 || !nodes.some(canReceive) ? singleNodeNote(nodes) : '';
}

// singleNodeNote warns before any Machine is chosen: with fewer than two usable
// nodes no migration has anywhere to go. An unknown node list says nothing.
export function singleNodeNote(nodes: KaironNode[]): string {
  if (nodes.length === 0) return '';
  if (nodes.length === 1) return `${NEEDS_SECOND_NODE} This cluster has one node.`;
  return nodes.filter(canReceive).length < 2 ? NEEDS_SECOND_NODE : '';
}

// liveBlock says why a live or adaptive migration of m would end up Blocked: the
// controller only runs one on the qemu backend (liveBackendEligible).
export function liveBlock(strategy: string, m: Machine): string {
  const backend = m.spec.runtime?.backend ?? '';
  if ((strategy !== 'live' && strategy !== 'adaptive') || ['', 'auto', 'qemu'].includes(backend)) return '';
  return `Live migration needs the qemu backend; this Machine uses ${backend}. Choose cold.`;
}

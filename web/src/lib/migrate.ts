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
  const target = nodes.some((n) => n.metadata.name !== source && !n.spec?.unschedulable && nodeReadyStatus(n) === 'True');
  return target ? '' : 'Migration needs a second Ready, schedulable node.';
}

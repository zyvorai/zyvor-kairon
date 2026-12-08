// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api } from '../api';
import { migrateBlock } from '../lib/migrate';
import { unplacedReason } from '../lib/placement';
import { controlBlock } from '../lib/problems';
import ActionNote from './ActionNote';
import { KaironNode, Machine } from '../types';

// The drawer's Migrate action, disabled with the reason when there is nowhere
// to migrate to.
export default function MigrateButton({ machine, onMigrate }: { machine: Machine; onMigrate: (name: string) => void }) {
  const [nodes, setNodes] = useState<KaironNode[]>([]);
  useEffect(() => {
    api<KaironNode[]>('/api/v1/nodes').then((r) => setNodes(r ?? [])).catch(() => {});
  }, []);
  const control = controlBlock(machine);
  const block = control || migrateBlock(machine, nodes);
  return (
    <>
      <button disabled={!!block} title={block || undefined} onClick={() => onMigrate(machine.metadata.name)}>Migrate</button>
      {block && <ActionNote short={control ? 'Migrate: needs a power-cycle first.' : unplacedReason(machine) ? 'Migrate and Snapshot: not placed on a node yet.' : 'Migrate: needs a second Ready node.'} detail={block} />}
    </>
  );
}

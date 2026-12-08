// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api } from '../api';
import { migrateBlock } from '../lib/migrate';
import { KaironNode, Machine } from '../types';

// The drawer's Migrate action, disabled with the reason when there is nowhere
// to migrate to.
export default function MigrateButton({ machine, onMigrate }: { machine: Machine; onMigrate: (name: string) => void }) {
  const [nodes, setNodes] = useState<KaironNode[]>([]);
  useEffect(() => {
    api<KaironNode[]>('/api/v1/nodes').then((r) => setNodes(r ?? [])).catch(() => {});
  }, []);
  const block = migrateBlock(machine, nodes);
  return (
    <>
      <button disabled={!!block} title={block || undefined} onClick={() => onMigrate(machine.metadata.name)}>Migrate</button>
      {block && <span className="help actionnote">{block}</span>}
    </>
  );
}

// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { snapshotBlock } from '../lib/machineState';
import { unplacedReason } from '../lib/placement';
import type { Machine } from '../types';
import ActionNote from './ActionNote';

// The Snapshot action of the drawer and the Machine page, disabled with the
// reason when a MachineSnapshot could only fail.
export default function SnapshotButton({ machine, onSnapshot }: { machine: Machine; onSnapshot: (name: string) => void }) {
  const block = snapshotBlock(machine);
  return (
    <>
      <button disabled={!!block} title={block || undefined} onClick={() => onSnapshot(machine.metadata.name)}>Snapshot</button>
      {/* The unplaced reason is already shown under Migrate. */}
      {block && !unplacedReason(machine) && (
        <ActionNote short="Snapshot: needs PVC-backed disks." detail={`${block} A VM-state checkpoint (under Backups on the Machine's page) works without one.`} />
      )}
    </>
  );
}

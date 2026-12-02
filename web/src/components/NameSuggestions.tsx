// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api } from '../api';
import { namesOf } from '../lib/names';
import { currentNamespace } from '../lib/namespace';

export const MACHINE_LIST = 'kairon-machine-names';
export const NODE_LIST = 'kairon-node-names';
export const SNAPSHOT_LIST = 'kairon-snapshot-names';

interface Named {
  metadata: { name: string; namespace?: string };
}

// NameSuggestions backs <input list={MACHINE_LIST|NODE_LIST|SNAPSHOT_LIST}> with
// the names that exist, so a form does not rely on typing them from memory. The
// inputs stay free text: a lookup that fails only loses the suggestions. Ask
// only for the lists the form uses; each one is a request.
export default function NameSuggestions({ machines = false, nodes = false, snapshots = false }: { machines?: boolean; nodes?: boolean; snapshots?: boolean }) {
  const [machineNames, setMachines] = useState<string[]>([]);
  const [nodeNames, setNodes] = useState<string[]>([]);
  const [snapshotNames, setSnapshots] = useState<string[]>([]);
  useEffect(() => {
    // namespace is set explicitly: forms create in the concrete namespace even in the all-namespaces view.
    const ns = encodeURIComponent(currentNamespace());
    if (machines) api<Named[]>(`/api/v1/machines?namespace=${ns}`).then((r) => setMachines(namesOf(r))).catch(() => undefined);
    if (nodes) api<Named[]>('/api/v1/nodes').then((r) => setNodes(namesOf(r))).catch(() => undefined);
    if (snapshots) api<Named[]>(`/api/v1/snapshots?namespace=${ns}`).then((r) => setSnapshots(namesOf(r))).catch(() => undefined);
  }, [machines, nodes, snapshots]);
  return (
    <>
      {machines && (
        <datalist aria-hidden id={MACHINE_LIST}>
          {machineNames.map((n) => (
            <option key={n} value={n} />
          ))}
        </datalist>
      )}
      {nodes && (
        <datalist aria-hidden id={NODE_LIST}>
          {nodeNames.map((n) => (
            <option key={n} value={n} />
          ))}
        </datalist>
      )}
      {snapshots && (
        <datalist aria-hidden id={SNAPSHOT_LIST}>
          {snapshotNames.map((n) => (
            <option key={n} value={n} />
          ))}
        </datalist>
      )}
    </>
  );
}

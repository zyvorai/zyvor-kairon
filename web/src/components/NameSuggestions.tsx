// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api } from '../api';
import { currentNamespace } from '../lib/namespace';

export const MACHINE_LIST = 'kairon-machine-names';
export const NODE_LIST = 'kairon-node-names';

interface Named {
  metadata: { name: string; namespace?: string };
}

// NameSuggestions backs <input list={MACHINE_LIST|NODE_LIST}> with the names
// that exist, so a form does not rely on typing them from memory. The inputs
// stay free text: a lookup that fails only loses the suggestions.
export default function NameSuggestions() {
  const [machines, setMachines] = useState<string[]>([]);
  const [nodes, setNodes] = useState<string[]>([]);
  useEffect(() => {
    const ns = currentNamespace();
    // namespace is set explicitly: forms create in the concrete namespace even in the all-namespaces view.
    api<Named[]>(`/api/v1/machines?namespace=${encodeURIComponent(ns)}`)
      .then((r) => setMachines((r ?? []).map((m) => m.metadata.name)))
      .catch(() => undefined);
    api<Named[]>('/api/v1/nodes')
      .then((r) => setNodes((r ?? []).map((n) => n.metadata.name)))
      .catch(() => undefined);
  }, []);
  return (
    <>
      <datalist id={MACHINE_LIST}>
        {machines.map((n) => (
          <option key={n} value={n} />
        ))}
      </datalist>
      <datalist id={NODE_LIST}>
        {nodes.map((n) => (
          <option key={n} value={n} />
        ))}
      </datalist>
    </>
  );
}

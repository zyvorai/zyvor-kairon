// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { KaironNode } from '../types';

// kairon-node sets this label to "true" on a node whose FluxVM serves agent
// sessions (internal/model/agentsession.go, LabelAgentSessionsCapable).
const CAPABLE = 'kairon.zyvor.dev/agent-sessions';

// sessionBlock says why a new AgentSession cannot be placed, or is '' when it
// can or when that is not known (the node list is not loaded).
export function sessionBlock(nodes: KaironNode[] | undefined): string {
  if (!nodes) return '';
  if (nodes.some((n) => n.metadata.labels?.[CAPABLE] === 'true')) return '';
  return nodes.length === 0
    ? 'No node is registered, so a session cannot be placed.'
    : 'No node serves agent sessions (it needs a Mac node on FluxVM 0.4.8+), so a session cannot be placed.';
}

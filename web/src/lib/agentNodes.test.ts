// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import type { KaironNode } from '../types';
import { sessionBlock } from './agentNodes';

const node = (labels?: Record<string, string>): KaironNode => ({ metadata: { name: 'n', labels } });

describe('sessionBlock', () => {
  it('is empty while the nodes are unknown or one serves sessions', () => {
    expect(sessionBlock(undefined)).toBe('');
    expect(sessionBlock([node(), node({ 'kairon.zyvor.dev/agent-sessions': 'true' })])).toBe('');
  });
  it('names the reason when no node can host a session', () => {
    expect(sessionBlock([node(), node({ 'kairon.zyvor.dev/agent-sessions': 'false' })])).toContain('Mac node on FluxVM 0.4.8+');
    expect(sessionBlock([])).toContain('No node is registered');
  });
});

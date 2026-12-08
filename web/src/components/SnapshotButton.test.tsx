// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import type { Machine } from '../types';
import SnapshotButton from './SnapshotButton';

const render = (volumes?: { name: string }[]) => {
  const m: Machine = { metadata: { name: 'web' }, spec: { image: { path: '' }, resources: { cpu: '1', memory: '1Gi' }, nodeName: 'n1', volumes }, status: { phase: 'Running' } };
  return renderToStaticMarkup(<SnapshotButton machine={m} onSnapshot={() => {}} />);
};

describe('SnapshotButton', () => {
  it('is disabled with the reason without PVC-backed volumes', () => {
    expect(render()).toMatch(/<button disabled=""/);
    // One short line, the whole reason behind it.
    expect(render()).toMatch(/<summary>Snapshot: needs PVC-backed disks\.<\/summary><p>web has no PVC-backed volumes/);
  });
  it('is enabled with volumes', () => {
    expect(render([{ name: 'd' }])).toBe('<button>Snapshot</button>');
  });
});

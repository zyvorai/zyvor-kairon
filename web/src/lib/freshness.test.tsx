// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { InsightsView } from '../components/InsightsStrip';
import { staleNote } from './freshness';

describe('staleNote', () => {
  it('is quiet while data is current', () => {
    expect(staleNote(1000, '', 2000)).toBe('');
    expect(staleNote(undefined, '', 2000)).toBe('');
  });
  it('reads never-loaded data as unknown', () => {
    expect(staleNote(undefined, 'boom', 0)).toBe('Unknown: boom');
  });
  it('gives the age of old data', () => {
    expect(staleNote(0, 'boom', 90_000)).toBe('Showing data from 1m ago. Refresh failed: boom');
    expect(staleNote(0, '', 30_000)).toBe('Showing data from 30s ago. No newer answer yet.');
  });
});

describe('InsightsView', () => {
  it('stays quiet for a checked, healthy fleet', () => {
    expect(renderToStaticMarkup(<InsightsView items={[]} note="" />)).toBe('');
  });
  it('does not look healthy when the check failed', () => {
    const html = renderToStaticMarkup(<InsightsView items={[]} note="Unknown: boom" />);
    expect(html).toContain('Fleet health unknown');
    expect(html).toContain('Unknown: boom');
  });
});

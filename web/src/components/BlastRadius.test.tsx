// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { machineBlastURL } from '../lib/blastRadius';
import { BlastReportView } from './BlastRadius';

describe('BlastReportView', () => {
  it('lists what is affected and what could not be checked', () => {
    const html = renderToStaticMarkup(
      <BlastReportView
        error=""
        report={{
          items: [{ kind: 'PersistentVolumeClaim', name: 'data', effect: 'kept', detail: 'the claim stays' }],
          checked: ['port forwards'],
          unchecked: [{ what: 'Services', reason: 'forbidden' }],
        }}
      />,
    );
    expect(html).toContain('PersistentVolumeClaim data: the claim stays');
    expect(html).toMatch(/Could not check<\/b> Services: forbidden/);
  });

  it('never says nothing is affected when nothing could be read', () => {
    const html = renderToStaticMarkup(<BlastReportView error="" report={{ items: [], checked: [], unchecked: [{ what: 'Services', reason: 'forbidden' }] }} />);
    expect(html).not.toMatch(/Nothing/);
    expect(renderToStaticMarkup(<BlastReportView report={null} error="HTTP 502" />)).toContain('Could not check what this affects');
  });

  it('escapes names in the address', () => {
    expect(machineBlastURL('a', 'b c', 'stop')).toBe('/api/v1/machines/a/b%20c/blast-radius?action=stop');
  });
});

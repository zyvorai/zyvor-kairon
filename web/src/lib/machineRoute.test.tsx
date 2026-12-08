// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { FullPageLink, MachineMissing, MachinePage } from '../components/MachineViews';
import { machineHash, machineRoute, MACHINE_TABS } from './machineRoute';

describe('machine routes', () => {
  it('opens a Machine page from the existing deep links', () => {
    expect(machineRoute('#/machines/prod/db', 'default')).toEqual({ ref: 'prod/db', tab: 'overview' });
    expect(machineRoute('#/machines/db', 'team-a')).toEqual({ ref: 'team-a/db', tab: 'overview' });
  });
  it('is null for the list and other pages', () => {
    expect(machineRoute('#/machines', 'default')).toBeNull();
    expect(machineRoute('#/snapshots/a/b', 'default')).toBeNull();
    expect(machineRoute('', 'default')).toBeNull();
  });
  it('round-trips a tab, and falls back to Overview on an unknown one', () => {
    expect(machineHash('default/db')).toBe('#/machines/default/db');
    expect(machineHash('default/db', 'capture')).toBe('#/machines/default/db/capture');
    for (const t of MACHINE_TABS) expect(machineRoute(machineHash('default/db', t.id), 'x')).toEqual({ ref: 'default/db', tab: t.id });
    expect(machineRoute('#/machines/default/db/nope', 'x')?.tab).toBe('overview');
  });
  it('gives packet capture its own tab', () => {
    expect(MACHINE_TABS.map((t) => t.label)).toContain('Packet capture');
  });
});

describe('machine views', () => {
  it('links the drawer to the full page', () => {
    expect(renderToStaticMarkup(<FullPageLink machineRef="default/db" />)).toContain('href="#/machines/default/db"');
  });
  it('heads the page with the name and a way back to the list', () => {
    const html = renderToStaticMarkup(
      <MachinePage name="db" subtitle="default · node-a" status="Running" actions={<button>Stop</button>}>
        body
      </MachinePage>,
    );
    expect(html).toContain('href="#/machines"');
    expect(html).toMatch(/<h1>db /);
    expect(html).toContain('<button>Stop</button>');
  });
  it('says why a Machine cannot be shown', () => {
    expect(renderToStaticMarkup(<MachineMissing machineRef="default/gone" />)).toContain('Loading default/gone');
    const html = renderToStaticMarkup(<MachineMissing machineRef="default/gone" error="It was not found." />);
    expect(html).toContain('role="alert"');
    expect(html).toContain('It was not found.');
  });
});

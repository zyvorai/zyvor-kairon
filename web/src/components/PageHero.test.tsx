// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { PageHero } from './ui';

describe('PageHero', () => {
  it('is compact on every page but the Overview', () => {
    const list = renderToStaticMarkup(<PageHero kicker="Compute" title="Machines" lede="Create, power and inspect VMs" />);
    expect(list).toContain('class="page-hero compact"');
    expect(list).toContain('<h1>Machines</h1>');
    expect(list).toContain('Create, power and inspect VMs');
  });
  it('keeps the large hero where it glows', () => {
    const overview = renderToStaticMarkup(<PageHero title="Kairon" glow />);
    expect(overview).toContain('class="page-hero glow"');
    expect(overview).not.toContain('compact');
  });
});

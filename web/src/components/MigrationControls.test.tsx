// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { MigrateFormActions, MigrationToolbar } from './MigrationControls';

const toolbar = (unavailable: string) =>
  renderToStaticMarkup(<MigrationToolbar count={2} unavailable={unavailable} evacuating={false} onMigrate={() => {}} onEvacuate={() => {}} />);

describe('MigrationToolbar', () => {
  it('opens the form from a button', () => {
    expect(toolbar('')).toContain('Migrate a machine');
    expect(toolbar('')).toContain('2 migrations');
    expect(toolbar('')).not.toContain('unavailable');
  });
  it('says migration is unavailable instead of offering it, and keeps Evacuate', () => {
    const html = toolbar('This cluster has one node.');
    expect(html).toContain('Migration is unavailable.');
    expect(html).toContain('This cluster has one node.');
    expect(html).not.toContain('Migrate a machine');
    expect(html).toContain('Evacuate a node');
  });
});

describe('MigrateFormActions', () => {
  it('shows a submit error in the same row as the button', () => {
    const html = renderToStaticMarkup(<MigrateFormActions busy={false} block="" error="denied by webhook" onCancel={() => {}} />);
    expect(html).toMatch(/^<div class="formactions">.*Start migration.*role="alert"[^>]*>denied by webhook<\/span><\/div>$/);
  });
  it('disables submit and gives the reason when blocked', () => {
    const html = renderToStaticMarkup(<MigrateFormActions busy={false} block="web cannot be migrated now." error="" onCancel={() => {}} />);
    expect(html).toContain('disabled=""');
    expect(html).toContain('web cannot be migrated now.');
  });
});

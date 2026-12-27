// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { migrationRef } from './route';

describe('migration links', () => {
  it('names the migration to open', () => {
    expect(migrationRef('#/migrations/prod/move-1', 'default')).toBe('prod/move-1');
    expect(migrationRef('#/migrations/move-1', 'default')).toBe('default/move-1');
  });
  it('is nothing on the list or another page', () => {
    expect(migrationRef('#/migrations', 'default')).toBeNull();
    expect(migrationRef('#/machines/prod/web', 'default')).toBeNull();
  });
});

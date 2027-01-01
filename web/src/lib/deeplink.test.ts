// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { machineRoute } from './machineRoute';
import { leavesMigration, migrationRef, parseHash } from './route';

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

describe('malformed links', () => {
  it('are reported as no page instead of reaching the API', () => {
    for (const hash of ['#/migrations/default/', '#/migrations/a/b/c', '#/migrations/..%2F..%2Fnodes/x', '#/migrations/%2e%2e/%2e%2e', '#/machines/..%2F..%2Fnodes/x']) {
      expect(parseHash(hash).unknown, hash).toBeDefined();
      expect(migrationRef(hash, 'default')).toBeNull();
      expect(machineRoute(hash, 'default')).toBeNull();
    }
    expect(parseHash('#/migrations/').unknown).toBeUndefined();
    expect(parseHash('#/migrations/prod/move-1/').unknown).toBeUndefined();
  });
});

describe('switching namespace', () => {
  it('leaves a migration of the old namespace', () => {
    expect(leavesMigration('#/migrations/prod/move-1', 'prod', 'dev')).toBe(true);
    expect(leavesMigration('#/migrations/move-1', 'prod', 'dev')).toBe(true);
    expect(leavesMigration('#/migrations/prod/move-1', 'prod', '_all')).toBe(false);
    expect(leavesMigration('#/migrations/prod/move-1', 'default', 'prod')).toBe(false);
    expect(leavesMigration('#/machines/prod/web', 'prod', 'dev')).toBe(false);
  });
});

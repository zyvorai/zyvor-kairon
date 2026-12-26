// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import type { MachineSnapshotSchedule } from '../types';
import { formatCadence } from './schedule';

const schedule = (spec: Partial<MachineSnapshotSchedule['spec']>): MachineSnapshotSchedule => ({ metadata: { name: 's' }, spec: { selector: {}, ...spec } });

describe('formatCadence', () => {
  it('names the interval or the daily time', () => {
    expect(formatCadence(schedule({ intervalSeconds: 3600 }))).toBe('3600s');
    expect(formatCadence(schedule({ dailyAt: '02:00' }))).toBe('daily at 02:00 UTC');
    expect(formatCadence(schedule({}))).toBe('-');
  });
});

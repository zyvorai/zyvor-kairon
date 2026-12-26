// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { MachineSnapshotSchedule } from '../types';

// How often a schedule fires: it has either an interval or a time of day.
export function formatCadence(s: MachineSnapshotSchedule): string {
  if (s.spec.dailyAt) return `daily at ${s.spec.dailyAt} UTC`;
  return s.spec.intervalSeconds ? `${s.spec.intervalSeconds}s` : '-';
}

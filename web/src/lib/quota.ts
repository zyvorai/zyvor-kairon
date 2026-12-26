// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { MachineQuota } from '../types';

// Why the controller ignores a quota it cannot read, or undefined.
export function quotaInvalid(q: MachineQuota): string | undefined {
  const c = q.status?.conditions?.find((c) => c.type === 'Valid' && c.status === 'False');
  return c && (c.message || 'Its spec cannot be read.');
}

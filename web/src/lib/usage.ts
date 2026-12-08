// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { NodeUsage } from '../types';

// /api/v1/nodes/usage adds up what each node's VMs report: it is not the node's
// own load, and Machines without a node are rolled up under "-".

export const usageLabel = (node: string): string => (node === '-' ? 'Not placed on a node' : node);

/** All VMs' CPU percentages added up, or undefined without data. */
export function vmCPUTotal(usage: NodeUsage[]): number | undefined {
  const placed = usage.filter((u) => u.node !== '-');
  return placed.length ? placed.reduce((a, u) => a + u.cpuPercent, 0) : undefined;
}

/** A node's Machine count: unknown (not zero) when usage could not be loaded. */
export const machineCount = (row: NodeUsage | undefined, failed: boolean): number | string => (failed ? '-' : (row?.machines ?? 0));

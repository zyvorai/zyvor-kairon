// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { Machine, NodeUsage } from '../types';

/** Same bound as model.UsageMaxAge: older samples are not current. */
export const USAGE_MAX_AGE_MS = 3 * 60 * 1000;

export function isCurrentSample(time: string | undefined, now = Date.now()): boolean {
  return Math.abs(now - Date.parse(time ?? '')) <= USAGE_MAX_AGE_MS; // false for a missing time (NaN)
}

/** status.resourceUsage only while it describes the Machine now (model.Machine.CurrentUsage). */
export function currentUsage(m: Machine, now = Date.now()) {
  const u = m.status?.resourceUsage;
  if (['Pending', 'Starting', 'Halted', 'Stopped', 'Hibernated'].includes(m.status?.phase ?? '')) return undefined;
  return u && isCurrentSample(u.sampleTime, now) ? u : undefined;
}

export const sampledAt = (time: string): string => `Sampled ${new Date(time).toLocaleTimeString()}.`;

// /api/v1/nodes/usage adds up what each node's VMs report: it is not the node's
// own load, and Machines without a node are rolled up under "-".

export const usageLabel = (node: string): string => (node === '-' ? 'Not placed on a node' : node);

/** All VMs' CPU percentages added up, or undefined without data. */
export function vmCPUTotal(usage: NodeUsage[]): number | undefined {
  const placed = usage.filter((u) => u.node !== '-' && u.reporting > 0);
  return placed.length ? placed.reduce((a, u) => a + u.cpuPercent, 0) : undefined;
}

/** A node's Machine count: unknown (not zero) when usage could not be loaded. */
export const machineCount = (row: NodeUsage | undefined, failed: boolean): number | string => (failed ? '-' : (row?.machines ?? 0));

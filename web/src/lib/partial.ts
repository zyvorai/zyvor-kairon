// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Batch requests (fork, evacuate) can fail after creating part of the batch.
// The server then lists what exists, and the operator needs to know.

import { ApiError, friendlyError } from './errors';

function createdBefore(e: unknown): string[] {
  if (!(e instanceof ApiError)) return [];
  try {
    const created = (JSON.parse(e.body) as { created?: unknown }).created;
    return Array.isArray(created) ? created.map(String) : [];
  } catch {
    return [];
  }
}

export function partialError(message: string, created: string[]): string {
  if (!created.length) return message;
  return `${message} Already created before the failure, and still there: ${created.join(', ')}.`;
}

export const batchError = (e: unknown): string => partialError(friendlyError(e), createdBefore(e));

/** The answer to an evacuation the server accepted, wholly or in part. */
export function evacuationResult(node: string, out: { created?: string[]; error?: string }): { queued: string; error: string } {
  const created = out.created ?? [];
  if (out.error) return { queued: '', error: partialError(`Evacuation of ${node} stopped: ${out.error}.`, created) };
  if (!created.length) return { queued: `No Machine is assigned to ${node}, so nothing was queued.`, error: '' };
  return { queued: `Queued ${created.length} migration(s) from ${node}.`, error: '' };
}

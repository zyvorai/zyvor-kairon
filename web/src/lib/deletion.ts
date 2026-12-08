// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// A delete only sets metadata.deletionTimestamp; the object stays until its
// node has cleaned up, which can take minutes. These track the objects this
// tab is waiting on, so they read as Deleting from the moment the API accepts
// the request and their disappearance can be reported.

interface Meta {
  metadata: { creationTimestamp?: string; deletionTimestamp?: string };
}

export interface Doomed {
  /** Tells the deleted object from a later one with the same name. */
  created?: string;
  since: string;
}

export type DoomedMap = Record<string, Doomed>;

// A delete still unfinished after this long is no longer polled for quickly.
const FAST_WATCH_MS = 5 * 60_000;
export const recentlyDeleted = (o: Meta, now = Date.now()): boolean => !!o.metadata.deletionTimestamp && now - Date.parse(o.metadata.deletionTimestamp) < FAST_WATCH_MS;

export const sameObject = (d: Doomed, o: Meta): boolean => !d.created || !o.metadata.creationTimestamp || d.created === o.metadata.creationTimestamp;

// markDoomed stamps objects whose delete was accepted but that a list fetched
// earlier still shows as untouched.
export function markDoomed<T extends Meta>(items: T[], doomed: DoomedMap, keyOf: (item: T) => string): T[] {
  return items.map((item) => {
    const d = doomed[keyOf(item)];
    if (!d || item.metadata.deletionTimestamp || !sameObject(d, item)) return item;
    return { ...item, metadata: { ...item.metadata, deletionTimestamp: d.since } };
  });
}

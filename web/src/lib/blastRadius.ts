// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// The "what this would affect" preview shown in confirmation dialogs. The
// server (internal/blastradius) only reports what it read.

export interface BlastItem {
  kind: string;
  name: string;
  effect: string;
  detail: string;
}

export interface BlastReport {
  items: BlastItem[];
  checked: string[];
  unchecked: { what: string; reason: string }[];
}

export type MachineAction = 'stop' | 'halt' | 'restart' | 'delete';

const part = encodeURIComponent;

export const machineBlastURL = (ns: string, name: string, action: MachineAction) => `/api/v1/machines/${part(ns)}/${part(name)}/blast-radius?action=${action}`;
export const snapshotBlastURL = (ns: string, name: string) => `/api/v1/snapshots/${part(ns)}/${part(name)}/blast-radius`;
export const evacuationBlastURL = (node: string) => `/api/v1/migrations/evacuate/blast-radius?node=${part(node)}`;

export const itemLabel = (i: BlastItem) => (i.name ? `${i.kind} ${i.name}` : i.kind);
